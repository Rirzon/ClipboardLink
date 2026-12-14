package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

func validateEntries(files []FileInfo) (int64, error) {
	if len(files) == 0 || len(files) > maxFiles {
		return 0, errors.New("Unsupported file selection")
	}
	var total int64
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		parts := strings.Split(f.Name, `\`)
		if len(utf16.Encode([]rune(f.Name))) > 259 {
			return 0, errors.New("Relative file path is too long")
		}
		for _, part := range parts {
			if !safeName(part) {
				return 0, errors.New("Invalid file path")
			}
		}
		n := strings.ToUpper(f.Name)
		if _, ok := seen[n]; ok {
			return 0, errors.New("Duplicate file or folder name")
		}
		if i := strings.LastIndex(n, `\`); i >= 0 {
			if !seen[n[:i]] {
				return 0, errors.New("Missing parent folder")
			}
		}
		if f.Size < 0 || f.Directory && f.Size != 0 || f.Size > math.MaxInt64-total {
			return 0, errors.New("Invalid file metadata")
		}
		seen[n] = f.Directory
		total += f.Size
	}
	return total, nil
}

func collectEntries(paths []string) (Clip, error) {
	c := Clip{Header: Header{Kind: "files"}}
	var visit func(string, string) error
	visit = func(path, name string) error {
		if len(c.Paths) >= maxFiles {
			return errors.New("Selection exceeds 4,096 files and folders")
		}
		if len(utf16.Encode([]rune(name))) > 259 {
			return errors.New("Relative file path is too long")
		}
		if !safeName(filepath.Base(path)) {
			return errors.New("Invalid file or folder name")
		}
		st, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if unsupportedEntry(st) || (!st.IsDir() && !st.Mode().IsRegular()) {
			return fmt.Errorf("Unsupported file or folder: %s", filepath.Base(path))
		}
		f := FileInfo{Name: name, Directory: st.IsDir()}
		if !f.Directory {
			f.Size = st.Size()
		}
		c.Paths = append(c.Paths, path)
		c.Header.Files = append(c.Header.Files, f)
		if !f.Directory {
			return nil
		}
		d, e := os.Open(path)
		if e != nil {
			return e
		}
		defer d.Close()
		actual, e := d.Stat()
		if e != nil || !os.SameFile(st, actual) || !actual.IsDir() {
			return errors.New("Source folder changed")
		}
		for {
			entries, err := d.ReadDir(128)
			for _, entry := range entries {
				if e := visit(filepath.Join(path, entry.Name()), name+`\`+entry.Name()); e != nil {
					return e
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	for _, path := range paths {
		path = filepath.Clean(path)
		if e := visit(path, filepath.Base(path)); e != nil {
			return Clip{}, e
		}
	}
	if _, e := validateHeader(c.Header); e != nil {
		return Clip{}, e
	}
	h := c.Header
	h.Token = strings.Repeat("0", 64)
	if b, e := json.Marshal(h); e != nil || len(b) > maxHeader {
		return Clip{}, errors.New("Selection metadata is too large")
	}
	return c, nil
}

func descriptor(files []FileInfo) []byte {
	b := make([]byte, 4+592*len(files))
	binary.LittleEndian.PutUint32(b, uint32(len(files)))
	for i, f := range files {
		d := b[4+592*i:]
		flags, attrs := uint32(0x80004044), uint32(0x80)
		if f.Directory {
			flags, attrs = 0x80004004, 0x10
		}
		binary.LittleEndian.PutUint32(d, flags)
		binary.LittleEndian.PutUint32(d[36:], attrs)
		binary.LittleEndian.PutUint32(d[64:], uint32(uint64(f.Size)>>32))
		binary.LittleEndian.PutUint32(d[68:], uint32(f.Size))
		for j, c := range utf16.Encode([]rune(f.Name)) {
			if j >= 259 {
				break
			}
			binary.LittleEndian.PutUint16(d[72+j*2:], c)
		}
	}
	return b
}
