package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestFolderOffer(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Folder")
	for _, p := range []string{"Nested", "Empty"} {
		if e := os.MkdirAll(filepath.Join(root, p), 0700); e != nil {
			t.Fatal(e)
		}
	}
	data := bytes.Repeat([]byte{1, 2, 3}, 10000)
	if e := os.WriteFile(filepath.Join(root, "Nested", "data.bin"), data, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "zero.txt"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	c, e := collectEntries([]string{root})
	if e != nil {
		t.Fatal(e)
	}
	want := map[string]FileInfo{"Folder": {Name: "Folder", Directory: true}, `Folder\Nested`: {Name: `Folder\Nested`, Directory: true}, `Folder\Empty`: {Name: `Folder\Empty`, Directory: true}, `Folder\Nested\data.bin`: {Name: `Folder\Nested\data.bin`, Size: int64(len(data))}, `Folder\zero.txt`: {Name: `Folder\zero.txt`}}
	found := map[string]FileInfo{}
	fileIndex := -1
	for i, f := range c.Header.Files {
		found[f.Name] = f
		if f.Name == `Folder\Nested\data.bin` {
			fileIndex = i
		}
	}
	if !reflect.DeepEqual(found, want) || fileIndex < 0 || len(c.Data) != 0 {
		t.Fatal(found)
	}
	o, e := makeOffer(c)
	if e != nil {
		t.Fatal(e)
	}
	c.Header.Token = o.token
	var wire bytes.Buffer
	if e = sendPayload(&wire, c); e != nil {
		t.Fatal(e)
	}
	if wire.Len() > 1024 {
		t.Fatal("Content sent during copy")
	}
	r, e := receivePayload(&wire)
	if e != nil || !reflect.DeepEqual(r.Clip.Header, c.Header) || len(r.Clip.Paths) != 0 {
		t.Fatal(r, e)
	}
	l := &Link{offer: o}
	for _, idx := range []int{0, fileIndex} {
		var req [80]byte
		copy(req[:64], o.token)
		binary.BigEndian.PutUint32(req[64:], uint32(idx))
		binary.BigEndian.PutUint32(req[76:], uint32(len(data)))
		wire.Reset()
		l.serveRange(struct {
			io.Reader
			io.Writer
		}{bytes.NewReader(req[:]), &wire})
		if idx == 0 && !bytes.Equal(wire.Bytes(), []byte{0}) || idx == fileIndex && !bytes.Equal(wire.Bytes(), append([]byte{1}, data...)) {
			t.Fatal("Unexpected range response", idx)
		}
	}
}

func TestFolderPaths(t *testing.T) {
	root := FileInfo{Name: "Folder", Directory: true}
	for _, f := range []FileInfo{{Name: `Folder\..\x`}, {Name: `\Folder`}, {Name: `Folder\C:foo`}, {Name: `Folder\NUL.txt`}, {Name: `Folder\\x`}, {Name: `Folder\x.`}, {Name: `Folder\x/y`}, {Name: `Other\x`}, {Name: "folder", Directory: true}, {Name: `Folder\bad`, Directory: true, Size: 1}, {Name: `Folder\` + strings.Repeat("x", 240) + `\x`}} {
		if _, e := validateEntries([]FileInfo{root, f}); e == nil {
			t.Fatal("Accepted", f)
		}
	}
	if _, e := validateEntries([]FileInfo{{Name: "file"}, {Name: `file\x`}}); e == nil {
		t.Fatal("File used as parent")
	}
	if _, e := validateEntries([]FileInfo{root, {Name: `Folder\A`}, {Name: `folder\a`}}); e == nil {
		t.Fatal("Duplicate accepted")
	}
	if n, e := validateEntries([]FileInfo{root, {Name: `Folder\file`, Size: 1 << 40}}); e != nil || n != 1<<40 {
		t.Fatal(n, e)
	}
}

func TestFolderDescriptor(t *testing.T) {
	b := descriptor([]FileInfo{{Name: "Folder", Directory: true}, {Name: `Folder\Empty`, Directory: true}, {Name: `Folder\file.txt`, Size: 12}})
	if len(b) != 4+592*3 || binary.LittleEndian.Uint32(b) != 3 {
		t.Fatal("Descriptor size")
	}
	for i, want := range []string{"Folder", `Folder\Empty`, `Folder\file.txt`} {
		d := b[4+i*592:]
		flags := binary.LittleEndian.Uint32(d)
		attrs := binary.LittleEndian.Uint32(d[36:])
		size := binary.LittleEndian.Uint32(d[68:])
		if i < 2 && (attrs != 0x10 || flags&0x40 != 0 || size != 0) || i == 2 && (attrs != 0x80 || flags&0x40 == 0 || size != 12) {
			t.Fatal("Incorrect attributes", i)
		}
		var u []uint16
		for j := 0; j < 260; j++ {
			v := binary.LittleEndian.Uint16(d[72+j*2:])
			if v == 0 {
				break
			}
			u = append(u, v)
		}
		if string(utf16.Decode(u)) != want {
			t.Fatal("Path mismatch", i)
		}
	}
}

func TestFolderRejectLinks(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "Folder")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(parent, filepath.Join(root, "link")); e != nil {
		t.Skip(e)
	}
	if _, e := collectEntries([]string{root}); e == nil {
		t.Fatal("Symbolic link accepted")
	}
}

func TestFolderMixedSelection(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Empty")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	f := filepath.Join(root, "file.txt")
	if e := os.WriteFile(f, []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	c, e := collectEntries([]string{dir, f})
	if e != nil || len(c.Header.Files) != 2 || !c.Header.Files[0].Directory || c.Header.Files[1].Size != 1 {
		t.Fatal(c, e)
	}
	if _, e := collectEntries([]string{f, f}); e == nil {
		t.Fatal("Duplicate root accepted")
	}
}
