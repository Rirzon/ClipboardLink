package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestDeviceNameFrame(t *testing.T) {
	var b bytes.Buffer
	if e := writeName(&b, "Gaming-PC"); e != nil {
		t.Fatal(e)
	}
	if s, e := readName(&b); e != nil || s != "Gaming-PC" {
		t.Fatal(s, e)
	}
	for _, s := range []string{"", "bad\nname", "bad\u202ename", strings.Repeat("a", 256)} {
		if writeName(&b, s) == nil {
			t.Fatal("Invalid name accepted", s)
		}
	}
	if _, e := readName(bytes.NewReader([]byte{0, 5, 'x'})); e == nil {
		t.Fatal("Truncated name accepted")
	}
}
func TestAuthenticatedPresence(t *testing.T) {
	now := time.Now()
	l := &Link{peers: map[string]*peer{"192.168.1.2": {name: "Gaming", last: now}, "192.168.1.3": {name: "Streaming", authenticated: now}, "192.168.1.4": {name: "Old", authenticated: now.Add(-presenceTTL)}}}
	got := l.connectedNames(now)
	if len(got) != 1 || got[0] != "Streaming (192.168.1.3)" {
		t.Fatal(got)
	}
	if got = l.connectedNames(now.Add(presenceTTL)); len(got) != 0 {
		t.Fatal(got)
	}
}
func TestPrivateClipboard(t *testing.T) {
	code, e := newCode()
	if e != nil {
		t.Fatal(e)
	}
	text := func(s string) Clip { return Clip{Header: Header{Kind: "text", Size: int64(len(s))}, Data: []byte(s)} }
	for _, s := range []string{code, strings.ToLower(code), code[:26] + " " + code[26:], "Code: " + code} {
		if !privateClipboard(text(s), code) {
			t.Fatal("Code escaped filter")
		}
	}
	if privateClipboard(text("A regular message"), code) {
		t.Fatal("Ordinary text blocked")
	}
	if privateClipboard(Clip{Header: Header{Kind: "dib"}, Data: []byte(code)}, code) {
		t.Fatal("Non-text filtered")
	}
}
func TestTransferStatus(t *testing.T) {
	if s := transferStatus("file.bin", 50, 100); !strings.Contains(s, "50%") {
		t.Fatal(s)
	}
}
