package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

const rangeLimit = 4 << 20
const cacheSize = 1 << 20

type fileOffer struct {
	token string
	paths []string
	info  []os.FileInfo
}

func validToken(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && len(s) == 64
}
func makeOffer(c Clip) (*fileOffer, error) {
	if _, e := validateHeader(c.Header); e != nil {
		return nil, e
	}
	if c.Header.Kind != "files" || len(c.Paths) != len(c.Header.Files) {
		return nil, errors.New("Invalid file list")
	}
	var token [32]byte
	if _, e := rand.Read(token[:]); e != nil {
		return nil, e
	}
	o := &fileOffer{token: hex.EncodeToString(token[:]), paths: append([]string(nil), c.Paths...)}
	for i, path := range o.paths {
		s, e := os.Lstat(path)
		if e != nil || unsupportedEntry(s) || s.IsDir() != c.Header.Files[i].Directory || (!s.IsDir() && (!s.Mode().IsRegular() || s.Size() != c.Header.Files[i].Size)) {
			return nil, errors.New("Source file changed")
		}
		if !os.SameFile(s, s) {
			return nil, errors.New("Could not identify source item")
		}
		o.info = append(o.info, s)
	}
	return o, nil
}
func (l *Link) revokeOffer() { l.mu.Lock(); l.offer = nil; l.mu.Unlock() }
func (o *fileOffer) open(i uint32) (*os.File, error) {
	if uint64(i) >= uint64(len(o.paths)) || o.info[i].IsDir() {
		return nil, errors.New("Invalid file index")
	}
	current, e := os.Lstat(o.paths[i])
	if e != nil || unsupportedEntry(current) || !os.SameFile(current, o.info[i]) {
		return nil, errors.New("Source file changed")
	}
	f, e := os.Open(o.paths[i])
	if e != nil {
		return nil, e
	}
	s, e := f.Stat()
	orig := o.info[i]
	if e != nil || !s.Mode().IsRegular() || !os.SameFile(s, orig) || s.Size() != orig.Size() || !s.ModTime().Equal(orig.ModTime()) {
		f.Close()
		return nil, errors.New("Source file changed")
	}
	return f, nil
}
func (l *Link) serveRange(c io.ReadWriter) {
	var b [80]byte
	if _, e := io.ReadFull(c, b[:]); e != nil {
		return
	}
	token := string(b[:64])
	index := binary.BigEndian.Uint32(b[64:68])
	off := binary.BigEndian.Uint64(b[68:76])
	n := binary.BigEndian.Uint32(b[76:80])
	l.mu.Lock()
	o := l.offer
	l.mu.Unlock()
	if o == nil || o.token != token || uint64(index) >= uint64(len(o.info)) || o.info[index].IsDir() || n == 0 || n > rangeLimit || off > uint64(o.info[index].Size()) || uint64(n) > uint64(o.info[index].Size())-off {
		writeAll(c, []byte{0})
		return
	}
	f, e := o.open(index)
	if e != nil {
		writeAll(c, []byte{0})
		return
	}
	defer f.Close()
	if _, e = f.Seek(int64(off), io.SeekStart); e != nil {
		writeAll(c, []byte{0})
		return
	}
	if e = writeAll(c, []byte{1}); e != nil {
		return
	}
	written, e := io.CopyN(c, f, int64(n))
	if e == nil && l.notify != nil {
		l.mu.Lock()
		now := time.Now()
		show := now.Sub(l.progressAt) >= time.Second || off+uint64(written) == uint64(o.info[index].Size())
		if show {
			l.progressAt = now
		}
		l.mu.Unlock()
		if show && (l.ctx == nil || l.ctx.Err() == nil) {
			l.notify(transferStatus(o.info[index].Name(), int64(off)+written, o.info[index].Size()))
		}
	}
}
func (l *Link) fetchRange(ip, token string, index uint32, off int64, b []byte) error {
	if l.ctx.Err() != nil || !localPeer(net.ParseIP(ip)) || !validToken(token) || off < 0 || len(b) == 0 || len(b) > rangeLimit {
		return errors.New("File source unavailable")
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	raw, e := d.DialContext(l.ctx, "tcp4", net.JoinHostPort(ip, fmt.Sprint(tcpPort)))
	if e != nil {
		return e
	}
	defer raw.Close()
	stop := context.AfterFunc(l.ctx, func() { raw.Close() })
	defer stop()
	c := tls.Client(idleConn{raw}, l.client)
	ctx, cancel := context.WithTimeout(l.ctx, 8*time.Second)
	e = c.HandshakeContext(ctx)
	cancel()
	if e != nil {
		return e
	}
	var request [81]byte
	request[0] = 2
	copy(request[1:65], token)
	binary.BigEndian.PutUint32(request[65:69], index)
	binary.BigEndian.PutUint64(request[69:77], uint64(off))
	binary.BigEndian.PutUint32(request[77:], uint32(len(b)))
	if e = writeAll(c, request[:]); e != nil {
		return e
	}
	var ack [1]byte
	if _, e = io.ReadFull(c, ack[:]); e != nil {
		return e
	}
	if ack[0] != 1 {
		return errors.New("Source file is no longer available")
	}
	_, e = io.ReadFull(c, b)
	return e
}
