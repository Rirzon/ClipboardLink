package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const tcpPort = 43129
const udpPort = 43130
const maxText = 32 << 20
const maxImage = 128 << 20
const maxHeader = 1 << 20
const maxFiles = 4096

var codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

type FileInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Directory bool   `json:"directory,omitempty"`
}
type Header struct {
	Kind  string     `json:"kind"`
	Size  int64      `json:"size,omitempty"`
	Files []FileInfo `json:"files,omitempty"`
	Token string     `json:"token,omitempty"`
}
type Clip struct {
	Header Header
	Data   []byte
	Paths  []string
}
type Result struct {
	Clip   Clip
	Remote string
}

func newCode() (string, error) {
	k := make([]byte, 32)
	if _, e := rand.Read(k); e != nil {
		return "", e
	}
	return codeEncoding.EncodeToString(k), nil
}
func parseCode(s string) ([]byte, error) {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "\r", "", "\n", "", "\t", "").Replace(s))
	b, e := codeEncoding.DecodeString(s)
	if e != nil || len(b) != 32 || codeEncoding.EncodeToString(b) != s {
		return nil, errors.New("Enter a valid 52-character pairing code.")
	}
	return b, nil
}
func groupTLS(key []byte, server bool) (*tls.Config, error) {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("ClipboardLink TLS identity v1"))
	private := ed25519.NewKeyFromSeed(mac.Sum(nil))
	public := private.Public().(ed25519.PublicKey)
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if e != nil {
		return nil, e
	}
	serial.Add(serial, big.NewInt(1))
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "ClipboardLink"}, NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if e != nil {
		return nil, e
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}, InsecureSkipVerify: !server, SessionTicketsDisabled: true, NextProtos: []string{"clipboardlink/3"}}
	if server {
		cfg.ClientAuth = tls.RequireAnyClientCert
	}
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		if s.NegotiatedProtocol != "clipboardlink/3" || len(s.PeerCertificates) != 1 {
			return errors.New("Unrecognized peer")
		}
		p, ok := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		if !ok || subtle.ConstantTimeCompare(p, public) != 1 {
			return errors.New("Pairing code mismatch")
		}
		return nil
	}
	return cfg, nil
}
func discoveryPacket(key []byte, id [16]byte) []byte {
	b := make([]byte, 25)
	copy(b, []byte("CLIPLINK3"))
	copy(b[9:], id[:])
	h := hmac.New(sha256.New, key)
	h.Write(b)
	return append(b, h.Sum(nil)...)
}
func checkPacket(key, b []byte, id [16]byte) bool {
	if len(b) != 57 || string(b[:9]) != "CLIPLINK3" || bytes.Equal(b[9:25], id[:]) {
		return false
	}
	h := hmac.New(sha256.New, key)
	h.Write(b[:25])
	return hmac.Equal(b[25:], h.Sum(nil))
}
func safeName(s string) bool {
	if s == "" || s == "." || s == ".." || len([]rune(s)) > 240 || !utf8.ValidString(s) || strings.TrimRight(s, " .") != s || strings.ContainsAny(s, `<>:"/\|?*`) {
		return false
	}
	for _, r := range s {
		if r < 32 {
			return false
		}
	}
	base := strings.ToUpper(strings.TrimRight(strings.SplitN(s, ".", 2)[0], " "))
	if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" {
		return false
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		tail := strings.TrimPrefix(strings.TrimPrefix(base, "COM"), "LPT")
		if strings.Contains("123456789¹²³", tail) && tail != "" && len([]rune(tail)) == 1 {
			return false
		}
	}
	return true
}
func validateHeader(h Header) (int64, error) {
	switch h.Kind {
	case "text":
		if len(h.Files) == 0 && h.Size > 0 && h.Size <= maxText {
			return h.Size, nil
		}
	case "dib", "dibv5":
		if len(h.Files) == 0 && h.Size >= 40 && h.Size <= maxImage {
			return h.Size, nil
		}
	case "files":
		if h.Size != 0 || len(h.Files) == 0 || len(h.Files) > maxFiles {
			break
		}
		return validateEntries(h.Files)
	}
	return 0, errors.New("Unsupported clipboard payload")
}
func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, e := w.Write(b)
		if e != nil {
			return e
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}
func writeHeader(w io.Writer, h Header) error {
	if _, e := validateHeader(h); e != nil {
		return e
	}
	b, e := json.Marshal(h)
	if e != nil {
		return e
	}
	if len(b) > maxHeader {
		return errors.New("Metadata too large")
	}
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(b)))
	if e = writeAll(w, n[:]); e != nil {
		return e
	}
	return writeAll(w, b)
}
func readHeader(r io.Reader) (Header, error) {
	var h Header
	var n [4]byte
	if _, e := io.ReadFull(r, n[:]); e != nil {
		return h, e
	}
	size := binary.BigEndian.Uint32(n[:])
	if size == 0 || size > maxHeader {
		return h, errors.New("Invalid header size")
	}
	b := make([]byte, size)
	if _, e := io.ReadFull(r, b); e != nil {
		return h, e
	}
	if e := json.Unmarshal(b, &h); e != nil {
		return h, e
	}
	_, e := validateHeader(h)
	return h, e
}
func validDIB(b []byte, v5 bool) bool {
	if len(b) < 40 {
		return false
	}
	u := binary.LittleEndian
	hs := uint64(u.Uint32(b))
	if hs != 40 && hs != 108 && hs != 124 {
		return false
	}
	if v5 && hs != 124 {
		return false
	}
	if hs > uint64(len(b)) {
		return false
	}
	w := int64(int32(u.Uint32(b[4:])))
	h := int64(int32(u.Uint32(b[8:])))
	if w <= 0 || h == 0 || w > 100000 || h > 100000 || h < -100000 || u.Uint16(b[12:]) != 1 {
		return false
	}
	if h < 0 {
		h = -h
	}
	bits := uint64(u.Uint16(b[14:]))
	switch bits {
	case 1, 4, 8, 16, 24, 32:
	default:
		return false
	}
	compression := u.Uint32(b[16:])
	if compression != 0 && compression != 3 && compression != 6 {
		return false
	}
	if compression != 0 && bits != 16 && bits != 32 {
		return false
	}
	colors := uint64(u.Uint32(b[32:]))
	if colors == 0 && bits <= 8 {
		colors = 1 << bits
	}
	if colors > 1<<24 || bits <= 8 && colors > 1<<bits {
		return false
	}
	offset := hs + colors*4
	if hs == 40 && compression != 0 {
		offset += 12
		if compression == 6 {
			offset += 4
		}
	}
	pixels := ((uint64(w)*bits + 31) / 32) * 4 * uint64(h)
	if offset > uint64(len(b)) || pixels > uint64(len(b))-offset {
		return false
	}
	if hs == 124 {
		p := uint64(u.Uint32(b[112:]))
		n := uint64(u.Uint32(b[116:]))
		if n > 0 && (p < hs || p > uint64(len(b)) || n > uint64(len(b))-p) {
			return false
		}
	}
	return true
}
func validateData(h Header, b []byte) error {
	if int64(len(b)) != h.Size {
		return errors.New("Incomplete payload")
	}
	if h.Kind == "text" && (!utf8.Valid(b) || bytes.Contains(b, []byte{0})) {
		return errors.New("Invalid text")
	}
	if (h.Kind == "dib" || h.Kind == "dibv5") && !validDIB(b, h.Kind == "dibv5") {
		return errors.New("Unsupported bitmap")
	}
	return nil
}
func sendPayload(w io.Writer, c Clip) error {
	if c.Header.Kind == "files" {
		if !validToken(c.Header.Token) {
			return errors.New("Invalid file offer")
		}
	} else if e := validateData(c.Header, c.Data); e != nil {
		return e
	}
	if e := writeHeader(w, c.Header); e != nil {
		return e
	}
	if c.Header.Kind == "files" {
		return nil
	}
	return writeAll(w, c.Data)
}
func receivePayload(r io.Reader) (res Result, err error) {
	h, e := readHeader(r)
	if e != nil {
		return res, e
	}
	res.Clip.Header = h
	if h.Kind == "files" {
		if !validToken(h.Token) {
			return res, errors.New("Invalid file offer")
		}
		return res, nil
	}
	b := make([]byte, int(h.Size))
	if _, e = io.ReadFull(r, b); e != nil {
		return res, e
	}
	if e = validateData(h, b); e != nil {
		return res, e
	}
	res.Clip.Data = b
	return res, nil
}

type idleConn struct{ net.Conn }

func (c idleConn) Read(b []byte) (int, error) {
	c.SetReadDeadline(time.Now().Add(45 * time.Second))
	return c.Conn.Read(b)
}
func (c idleConn) Write(b []byte) (int, error) {
	c.SetWriteDeadline(time.Now().Add(45 * time.Second))
	return c.Conn.Write(b)
}

type peer struct {
	last          time.Time
	queue         chan Clip
	manual        bool
	name          string
	authenticated time.Time
	checking      bool
	stop          chan struct{}
}
type Link struct {
	ctx            context.Context
	cancel         context.CancelFunc
	key            []byte
	name           string
	id             [16]byte
	server, client *tls.Config
	tcp            net.Listener
	udp            *net.UDPConn
	offer          *fileOffer
	progressAt     time.Time
	apply          func(context.Context, Result) error
	notify         func(string)
	mu             sync.Mutex
	peers          map[string]*peer
	recv           chan struct{}
	manual         []string
}

func startLink(key []byte, manual []string, apply func(context.Context, Result) error, notify func(string)) (*Link, error) {
	s, e := groupTLS(key, true)
	if e != nil {
		return nil, e
	}
	c, e := groupTLS(key, false)
	if e != nil {
		return nil, e
	}
	tcp, e := net.Listen("tcp4", fmt.Sprintf(":%d", tcpPort))
	if e != nil {
		return nil, e
	}
	udp, e := net.ListenUDP("udp4", &net.UDPAddr{Port: udpPort})
	if e != nil {
		tcp.Close()
		return nil, e
	}
	if e = enableBroadcast(udp); e != nil {
		tcp.Close()
		udp.Close()
		return nil, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &Link{ctx: ctx, cancel: cancel, key: key, name: deviceName(), server: s, client: c, tcp: tcp, udp: udp, apply: apply, notify: notify, peers: map[string]*peer{}, recv: make(chan struct{}, 8), manual: manual}
	if _, e = rand.Read(l.id[:]); e != nil {
		l.Close()
		return nil, e
	}
	go l.accept()
	go l.discover()
	go l.announce()
	go l.presence()
	return l, nil
}
func (l *Link) Close() { l.cancel(); l.tcp.Close(); l.udp.Close() }
func lanNetworks() ([]*net.IPNet, []net.IP) {
	var nets []*net.IPNet
	var ips []net.IP
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		a, _ := i.Addrs()
		for _, addr := range a {
			ip, n, e := net.ParseCIDR(addr.String())
			if e != nil || ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLinkLocalUnicast()) {
				continue
			}
			nets = append(nets, n)
			ips = append(ips, ip.To4())
		}
	}
	return nets, ips
}
func localPeer(ip net.IP) bool {
	if ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLinkLocalUnicast()) {
		return false
	}
	nets, ips := lanNetworks()
	for _, own := range ips {
		if own.Equal(ip) {
			return false
		}
	}
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
func (l *Link) addPeer(ip string, manual bool) {
	if !localPeer(net.ParseIP(ip)) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.peers[ip]; p != nil {
		if !manual {
			p.last = time.Now()
		}
		p.manual = p.manual || manual
		return
	}
	if len(l.peers) >= 32 {
		return
	}
	p := &peer{queue: make(chan Clip, 1), manual: manual, stop: make(chan struct{}), last: time.Now()}
	if !manual {
		p.last = time.Now()
	}
	l.peers[ip] = p
	go l.worker(ip, p)
}
func (l *Link) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, p := range l.peers {
		if time.Since(p.last) < presenceTTL || time.Since(p.authenticated) < presenceTTL {
			n++
		}
	}
	return n
}
func (l *Link) discover() {
	b := make([]byte, 256)
	for {
		n, a, e := l.udp.ReadFromUDP(b)
		if e != nil {
			return
		}
		if checkPacket(l.key, b[:n], l.id) && localPeer(a.IP) {
			l.addPeer(a.IP.String(), false)
		}
	}
}
func (l *Link) announce() {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		packet := discoveryPacket(l.key, l.id)
		nets, _ := lanNetworks()
		for _, n := range nets {
			ip := n.IP.To4()
			if ip == nil {
				continue
			}
			b := make(net.IP, 4)
			for i := range b {
				b[i] = ip[i] | ^n.Mask[i]
			}
			l.udp.WriteToUDP(packet, &net.UDPAddr{IP: b, Port: udpPort})
		}
		for _, s := range l.manual {
			ip := net.ParseIP(s)
			if localPeer(ip) {
				l.udp.WriteToUDP(packet, &net.UDPAddr{IP: ip, Port: udpPort})
				l.addPeer(s, true)
			}
		}
		select {
		case <-l.ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (l *Link) publish(c Clip) {
	if privateClipboard(c, codeEncoding.EncodeToString(l.key)) {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.offer = nil
	if c.Header.Kind == "files" {
		offer, e := makeOffer(c)
		if e != nil {
			l.notify(e.Error())
			return
		}
		l.offer = offer
		c.Header.Token = offer.token
	}
	for _, p := range l.peers {
		if !p.manual && time.Since(p.last) > presenceTTL && time.Since(p.authenticated) > presenceTTL {
			continue
		}
		select {
		case p.queue <- c:
		default:
			select {
			case <-p.queue:
			default:
			}
			select {
			case p.queue <- c:
			default:
			}
		}
	}
}
func (l *Link) worker(ip string, p *peer) {
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-p.stop:
			return
		case c := <-p.queue:
			if l.ctx.Err() != nil {
				return
			}
			e := l.send(ip, c)
			if l.ctx.Err() == nil {
				if e != nil {
					l.notify("Send failed: " + e.Error())
				} else {
					l.markPresent(ip, "")
					l.notify("Sent to " + l.peerLabel(ip))
				}
			}
		}
	}
}
func (l *Link) send(ip string, c Clip) error {
	if !localPeer(net.ParseIP(ip)) {
		return errors.New("Peer is no longer on the local network")
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	raw, e := d.DialContext(l.ctx, "tcp4", net.JoinHostPort(ip, fmt.Sprint(tcpPort)))
	if e != nil {
		return e
	}
	defer raw.Close()
	stop := context.AfterFunc(l.ctx, func() { raw.Close() })
	defer stop()
	conn := tls.Client(idleConn{raw}, l.client)
	handshake, cancel := context.WithTimeout(l.ctx, 8*time.Second)
	e = conn.HandshakeContext(handshake)
	cancel()
	if e != nil {
		return e
	}
	if e = writeAll(conn, []byte{1}); e != nil {
		return e
	}
	if e = sendPayload(conn, c); e != nil {
		return e
	}
	var ack [1]byte
	if _, e = io.ReadFull(conn, ack[:]); e != nil {
		return e
	}
	if ack[0] != 1 {
		return errors.New("Peer could not apply clipboard")
	}
	return nil
}
func (l *Link) accept() {
	for {
		raw, e := l.tcp.Accept()
		if e != nil {
			return
		}
		if !localPeer(raw.RemoteAddr().(*net.TCPAddr).IP) {
			raw.Close()
			continue
		}
		select {
		case l.recv <- struct{}{}:
			go l.receive(raw)
		default:
			raw.Close()
		}
	}
}
func (l *Link) receive(raw net.Conn) {
	defer func() { <-l.recv; raw.Close() }()
	stop := context.AfterFunc(l.ctx, func() { raw.Close() })
	defer stop()
	conn := tls.Server(idleConn{raw}, l.server)
	handshake, cancel := context.WithTimeout(l.ctx, 8*time.Second)
	e := conn.HandshakeContext(handshake)
	cancel()
	if e != nil {
		return
	}
	var op [1]byte
	if _, e = io.ReadFull(conn, op[:]); e != nil {
		return
	}
	ip := raw.RemoteAddr().(*net.TCPAddr).IP.String()
	if op[0] == 3 {
		name, e := readName(conn)
		if e == nil {
			l.markPresent(ip, name)
			_ = writeName(conn, l.name)
		}
		return
	}
	if op[0] == 2 {
		l.serveRange(conn)
		return
	}
	if op[0] != 1 {
		return
	}
	res, e := receivePayload(conn)
	res.Remote = raw.RemoteAddr().(*net.TCPAddr).IP.String()
	if e == nil && privateClipboard(res.Clip, codeEncoding.EncodeToString(l.key)) {
		e = errors.New("Pairing code is not synchronized")
	}
	if e == nil {
		l.markPresent(ip, "")
		e = l.apply(l.ctx, res)
	}
	if e != nil {

		if l.ctx.Err() == nil {
			l.notify("Receive failed: " + e.Error())
		}
		writeAll(conn, []byte{0})
		return
	}
	writeAll(conn, []byte{1})
	if l.ctx.Err() == nil {
		l.notify("Received from " + l.peerLabel(ip))
	}
}
