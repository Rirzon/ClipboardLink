package main

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCode(t *testing.T) {
	s, e := newCode()
	if e != nil || len(s) != 52 {
		t.Fatal(s, e)
	}
	key, e := parseCode(s)
	if e != nil || len(key) != 32 {
		t.Fatal(e)
	}
	if _, e = parseCode("123456"); e == nil {
		t.Fatal("Weak code accepted")
	}
}
func TestDiscovery(t *testing.T) {
	k := bytes.Repeat([]byte{4}, 32)
	var id, other [16]byte
	id[0] = 1
	other[0] = 2
	b := discoveryPacket(k, id)
	if !checkPacket(k, b, other) || checkPacket(k, b, id) || checkPacket(bytes.Repeat([]byte{8}, 32), b, other) {
		t.Fatal("Discovery verification")
	}
	b[15] ^= 1
	if checkPacket(k, b, other) {
		t.Fatal("Modified packet accepted")
	}
}
func testTLS(t *testing.T, same bool) {
	t.Helper()
	key := bytes.Repeat([]byte{7}, 32)
	other := key
	if !same {
		other = bytes.Repeat([]byte{8}, 32)
	}
	sc, e := groupTLS(key, true)
	if e != nil {
		t.Fatal(e)
	}
	cc, e := groupTLS(other, false)
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		raw, e := ln.Accept()
		if e != nil {
			done <- e
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(5 * time.Second))
		s := tls.Server(raw, sc)
		e = s.Handshake()
		if e == nil {
			var b [1]byte
			_, e = io.ReadFull(s, b[:])
			if e == nil {
				_, e = s.Write(b[:])
			}
		}
		done <- e
	}()
	raw, e := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	c := tls.Client(raw, cc)
	e = c.Handshake()
	if e == nil {
		_, e = c.Write([]byte{42})
		if e == nil {
			var b [1]byte
			_, e = io.ReadFull(c, b[:])
			if e == nil && b[0] != 42 {
				t.Fatal("Corrupt TLS payload")
			}
		}
	}
	se := <-done
	if same && (e != nil || se != nil) {
		t.Fatalf("Paired TLS failed: %v / %v", e, se)
	}
	if !same && (e == nil || se == nil) {
		t.Fatalf("Unpaired connection accepted: %v / %v", e, se)
	}
}
func TestPairedTLS(t *testing.T)   { testTLS(t, true) }
func TestUnpairedTLS(t *testing.T) { testTLS(t, false) }
func roundTrip(t *testing.T, c Clip) Result {
	t.Helper()
	var b bytes.Buffer
	if e := sendPayload(&b, c); e != nil {
		t.Fatal(e)
	}
	r, e := receivePayload(&b)
	if e != nil {
		t.Fatal(e)
	}
	return r
}
func TestText(t *testing.T) {
	b := []byte("Hello\r\nمرحبا\nhttps://example.org/ 🎮")
	r := roundTrip(t, Clip{Header: Header{Kind: "text", Size: int64(len(b))}, Data: b})
	if !bytes.Equal(b, r.Clip.Data) {
		t.Fatal("Text changed")
	}
}
func TestImage(t *testing.T) {
	b := make([]byte, 44)
	binary.LittleEndian.PutUint32(b, 40)
	binary.LittleEndian.PutUint32(b[4:], 1)
	binary.LittleEndian.PutUint32(b[8:], 1)
	binary.LittleEndian.PutUint16(b[12:], 1)
	binary.LittleEndian.PutUint16(b[14:], 32)
	copy(b[40:], []byte{10, 20, 30, 255})
	r := roundTrip(t, Clip{Header: Header{Kind: "dib", Size: int64(len(b))}, Data: b})
	if !bytes.Equal(b, r.Clip.Data) || validDIB(b[:40], false) {
		t.Fatal("Bitmap validation")
	}
}
func TestFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.bin")
	data := bytes.Repeat([]byte{1, 2, 3, 4}, 1<<18)
	if e := os.WriteFile(p, data, 0600); e != nil {
		t.Fatal(e)
	}
	c := Clip{Header: Header{Kind: "files", Files: []FileInfo{{Name: "sample.bin", Size: int64(len(data))}}}, Paths: []string{p}}
	o, e := makeOffer(c)
	if e != nil {
		t.Fatal(e)
	}
	c.Header.Token = o.token
	var wire bytes.Buffer
	if e = sendPayload(&wire, c); e != nil {
		t.Fatal(e)
	}
	if wire.Len() > 512 {
		t.Fatal("File content sent on copy")
	}
	r, e := receivePayload(&wire)
	if e != nil || len(r.Clip.Paths) != 0 || r.Clip.Header.Token != o.token {
		t.Fatal(r, e)
	}
	l := &Link{offer: o}
	var req [80]byte
	copy(req[:64], o.token)
	binary.BigEndian.PutUint32(req[76:], uint32(len(data)))
	rw := struct {
		io.Reader
		io.Writer
	}{bytes.NewReader(req[:]), &wire}
	l.serveRange(rw)
	if !bytes.Equal(wire.Bytes(), append([]byte{1}, data...)) {
		t.Fatal("Range mismatch")
	}
	wire.Reset()
	l.revokeOffer()
	l.serveRange(struct {
		io.Reader
		io.Writer
	}{bytes.NewReader(req[:]), &wire})
	if !bytes.Equal(wire.Bytes(), []byte{0}) {
		t.Fatal("Expired offer accepted")
	}
}
func TestBadNames(t *testing.T) {
	for _, s := range []string{"../x", "C:x", "CON.txt", "COM1", "LPT².txt", "foo.", "foo ", "a/b", `a\b`, "NUL", "\x00"} {
		if safeName(s) {
			t.Fatalf("Unsafe name %q", s)
		}
	}
	if _, e := validateHeader(Header{Kind: "files", Files: []FileInfo{{Name: "A.txt", Size: 1}, {Name: "a.TXT", Size: 1}}}); e == nil {
		t.Fatal("Duplicate names accepted")
	}
}
func TestNoFixedFileLimit(t *testing.T) {
	n := int64(100) << 30
	if got, e := validateHeader(Header{Kind: "files", Files: []FileInfo{{Name: "large.bin", Size: n}}}); e != nil || got != n {
		t.Fatal(got, e)
	}
}
func TestInvalidOffer(t *testing.T) {
	var b bytes.Buffer
	h := Header{Kind: "files", Files: []FileInfo{{Name: "part.bin", Size: 100}}}
	if e := writeHeader(&b, h); e != nil {
		t.Fatal(e)
	}
	if _, e := receivePayload(&b); e == nil {
		t.Fatal("Missing token accepted")
	}
}
func TestTruncatedText(t *testing.T) {
	var b bytes.Buffer
	h := Header{Kind: "text", Size: 100}
	if e := writeHeader(&b, h); e != nil {
		t.Fatal(e)
	}
	b.WriteByte(1)
	if _, e := receivePayload(&b); e == nil {
		t.Fatal("Truncated text accepted")
	}
}
func TestChangedSource(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sample.txt")
	os.WriteFile(p, []byte("abc"), 0600)
	o, e := makeOffer(Clip{Header: Header{Kind: "files", Files: []FileInfo{{Name: "sample.txt", Size: 3}}}, Paths: []string{p}})
	if e != nil {
		t.Fatal(e)
	}
	os.WriteFile(p, []byte("changed"), 0600)
	if f, e := o.open(0); e == nil {
		f.Close()
		t.Fatal("Changed file accepted")
	}
}
func TestInvalidRange(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sample.txt")
	os.WriteFile(p, []byte("abc"), 0600)
	o, e := makeOffer(Clip{Header: Header{Kind: "files", Files: []FileInfo{{Name: "sample.txt", Size: 3}}}, Paths: []string{p}})
	if e != nil {
		t.Fatal(e)
	}
	l := &Link{offer: o}
	for _, tc := range []struct {
		token string
		index uint32
		off   uint64
		n     uint32
	}{{strings.Repeat("0", 64), 0, 0, 1}, {o.token, 1, 0, 1}, {o.token, 0, 3, 1}, {o.token, 0, 0, 4}, {o.token, 0, 0, 0}, {o.token, 0, 0, rangeLimit + 1}} {
		var b [80]byte
		copy(b[:64], tc.token)
		binary.BigEndian.PutUint32(b[64:], tc.index)
		binary.BigEndian.PutUint64(b[68:], tc.off)
		binary.BigEndian.PutUint32(b[76:], tc.n)
		var out bytes.Buffer
		l.serveRange(struct {
			io.Reader
			io.Writer
		}{bytes.NewReader(b[:]), &out})
		if !bytes.Equal(out.Bytes(), []byte{0}) {
			t.Fatal(tc)
		}
	}
}

func TestEncryptedRange(t *testing.T) {
	p := filepath.Join(t.TempDir(), "range.bin")
	data := bytes.Repeat([]byte{10, 20, 30, 40, 50, 60, 70}, 10000)
	if e := os.WriteFile(p, data, 0600); e != nil {
		t.Fatal(e)
	}
	o, e := makeOffer(Clip{Header: Header{Kind: "files", Files: []FileInfo{{Name: "range.bin", Size: int64(len(data))}}}, Paths: []string{p}})
	if e != nil {
		t.Fatal(e)
	}
	key := bytes.Repeat([]byte{9}, 32)
	sc, e := groupTLS(key, true)
	if e != nil {
		t.Fatal(e)
	}
	cc, e := groupTLS(key, false)
	if e != nil {
		t.Fatal(e)
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	done := make(chan error, 1)
	l := &Link{offer: o}
	go func() {
		raw, e := ln.Accept()
		if e != nil {
			done <- e
			return
		}
		defer raw.Close()
		raw.SetDeadline(time.Now().Add(5 * time.Second))
		c := tls.Server(raw, sc)
		if e = c.Handshake(); e != nil {
			done <- e
			return
		}
		l.serveRange(c)
		done <- nil
	}()
	raw, e := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	c := tls.Client(raw, cc)
	if e = c.Handshake(); e != nil {
		t.Fatal(e)
	}
	var req [80]byte
	copy(req[:64], o.token)
	binary.BigEndian.PutUint64(req[68:76], 123)
	binary.BigEndian.PutUint32(req[76:80], 4567)
	if e = writeAll(c, req[:]); e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 4568)
	if _, e = io.ReadFull(c, b); e != nil || b[0] != 1 || !bytes.Equal(b[1:], data[123:123+4567]) {
		t.Fatal("Encrypted range failed", e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
