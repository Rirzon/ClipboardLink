package main

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const presenceInterval = 5 * time.Second
const presenceTTL = 16 * time.Second

func cleanDeviceName(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 255 {
		return ""
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ""
		}
	}
	return s
}
func deviceName() string {
	s, _ := os.Hostname()
	if s = cleanDeviceName(s); s != "" {
		return s
	}
	return "Windows PC"
}
func writeName(w io.Writer, name string) error {
	name = cleanDeviceName(name)
	if name == "" {
		return errors.New("Invalid device name")
	}
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], uint16(len(name)))
	if e := writeAll(w, n[:]); e != nil {
		return e
	}
	return writeAll(w, []byte(name))
}
func readName(r io.Reader) (string, error) {
	var n [2]byte
	if _, e := io.ReadFull(r, n[:]); e != nil {
		return "", e
	}
	size := int(binary.BigEndian.Uint16(n[:]))
	if size == 0 || size > 255 {
		return "", errors.New("Invalid device name length")
	}
	b := make([]byte, size)
	if _, e := io.ReadFull(r, b); e != nil {
		return "", e
	}
	name := cleanDeviceName(string(b))
	if name == "" {
		return "", errors.New("Invalid device name")
	}
	return name, nil
}
func (l *Link) ping(ip string) (string, error) {
	if !localPeer(net.ParseIP(ip)) {
		return "", errors.New("Peer unavailable")
	}
	ctx, cancel := context.WithTimeout(l.ctx, 4*time.Second)
	defer cancel()
	d := net.Dialer{}
	raw, e := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip, fmt.Sprint(tcpPort)))
	if e != nil {
		return "", e
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	c := tls.Client(raw, l.client)
	if e = c.HandshakeContext(ctx); e != nil {
		return "", e
	}
	if e = writeAll(c, []byte{3}); e != nil {
		return "", e
	}
	if e = writeName(c, l.name); e != nil {
		return "", e
	}
	return readName(c)
}
func (l *Link) presence() {
	tick := time.NewTicker(presenceInterval)
	defer tick.Stop()
	for {
		l.mu.Lock()
		now := time.Now()
		for ip, p := range l.peers {
			if !p.manual && now.Sub(p.last) > presenceTTL && now.Sub(p.authenticated) > presenceTTL && !p.checking {
				delete(l.peers, ip)
				close(p.stop)
				continue
			}
			if p.checking {
				continue
			}
			p.checking = true
			go l.checkPresence(ip, p)
		}
		l.mu.Unlock()
		select {
		case <-l.ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (l *Link) checkPresence(ip string, p *peer) {
	name, e := l.ping(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.peers[ip] != p {
		return
	}
	p.checking = false
	if e == nil {
		p.name = name
		p.authenticated = time.Now()
	}
}
func (l *Link) markPresent(ip, name string) {
	l.addPeer(ip, false)
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.peers[ip]; p != nil {
		p.authenticated = time.Now()
		if name != "" {
			p.name = name
		}
	}
}
func (l *Link) connectedNames(now time.Time) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var names []string
	for ip, p := range l.peers {
		if now.Sub(p.authenticated) >= presenceTTL {
			continue
		}
		name := p.name
		if name == "" {
			name = ip
		} else {
			name += " (" + ip + ")"
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
func (l *Link) peerLabel(ip string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.peers[ip]; p != nil && p.name != "" {
		return p.name
	}
	return ip
}
func privateClipboard(c Clip, codes ...string) bool {
	if c.Header.Kind != "text" {
		return false
	}
	s := strings.TrimSpace(string(c.Data))
	if _, e := parseCode(s); e == nil {
		return true
	}
	s = strings.ToUpper(s)
	for _, code := range codes {
		if k, e := parseCode(code); e == nil && strings.Contains(s, codeEncoding.EncodeToString(k)) {
			return true
		}
	}
	return false
}

func transferStatus(name string, offset, total int64) string {
	if total <= 0 {
		return "File data requested: " + name
	}
	percent := float64(offset) * 100 / float64(total)
	if percent > 100 {
		percent = 100
	}
	if percent < 0 {
		percent = 0
	}
	return fmt.Sprintf("Serving file data: %.0f%% | %s", percent, name)
}
