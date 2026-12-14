package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var user32 = syscall.NewLazyDLL("user32.dll")
var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var shell32 = syscall.NewLazyDLL("shell32.dll")
var crypt32 = syscall.NewLazyDLL("crypt32.dll")
var advapi32 = syscall.NewLazyDLL("advapi32.dll")
var gdi32 = syscall.NewLazyDLL("gdi32.dll")
var openClipboard = user32.NewProc("OpenClipboard")
var closeClipboard = user32.NewProc("CloseClipboard")
var getClipboardData = user32.NewProc("GetClipboardData")
var emptyClipboard = user32.NewProc("EmptyClipboard")
var setClipboardData = user32.NewProc("SetClipboardData")
var isClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
var getClipboardSequenceNumber = user32.NewProc("GetClipboardSequenceNumber")
var globalAlloc = kernel32.NewProc("GlobalAlloc")
var globalFree = kernel32.NewProc("GlobalFree")
var globalLock = kernel32.NewProc("GlobalLock")
var globalUnlock = kernel32.NewProc("GlobalUnlock")
var globalSize = kernel32.NewProc("GlobalSize")
var dragQueryFile = shell32.NewProc("DragQueryFileW")

const cfText = 13
const cfDIB = 8
const cfDIBV5 = 17
const cfHDROP = 15

func w(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
func p(s string) uintptr { return uintptr(unsafe.Pointer(w(s))) }
func seq() uint32        { r, _, _ := getClipboardSequenceNumber.Call(); return uint32(r) }
func clipboardOpen(hwnd uintptr) bool {
	for i := 0; i < 8; i++ {
		r, _, _ := openClipboard.Call(hwnd)
		if r != 0 {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}
func available(format uintptr) bool {
	r, _, _ := isClipboardFormatAvailable.Call(format)
	return r != 0
}
func getBytes(format uintptr, limit int) ([]byte, error) {
	h, _, _ := getClipboardData.Call(format)
	if h == 0 {
		return nil, errors.New("Clipboard data unavailable")
	}
	n, _, _ := globalSize.Call(h)
	if n == 0 || n > uintptr(limit) {
		return nil, errors.New("Clipboard item exceeds memory limit")
	}
	a, _, _ := globalLock.Call(h)
	if a == 0 {
		return nil, errors.New("Could not read clipboard")
	}
	defer globalUnlock.Call(h)
	return append([]byte(nil), unsafe.Slice((*byte)(unsafe.Pointer(a)), int(n))...), nil
}
func readClip(hwnd uintptr) (Clip, error) {
	var c Clip
	if !clipboardOpen(hwnd) {
		return c, errors.New("Clipboard busy")
	}
	opened := true
	defer func() {
		if opened {
			closeClipboard.Call()
		}
	}()
	for _, f := range []struct {
		format uintptr
		kind   string
	}{{cfDIBV5, "dibv5"}, {cfDIB, "dib"}} {
		if !available(f.format) {
			continue
		}
		b, e := getBytes(f.format, maxImage)
		if e == nil && validDIB(b, f.format == cfDIBV5) {
			c.Header = Header{Kind: f.kind, Size: int64(len(b))}
			c.Data = b
			return c, nil
		}
	}
	if available(cfHDROP) {
		h, _, _ := getClipboardData.Call(cfHDROP)
		if h == 0 {
			return c, errors.New("Could not read files")
		}
		n, _, _ := dragQueryFile.Call(h, 0xffffffff, 0, 0)
		if n == 0 || n > maxFiles {
			return c, errors.New("Unsupported file selection")
		}
		var paths []string
		for i := uintptr(0); i < n; i++ {
			size, _, _ := dragQueryFile.Call(h, i, 0, 0)
			if size == 0 || size > 32767 {
				return Clip{}, errors.New("Invalid file path")
			}
			buf := make([]uint16, size+1)
			got, _, _ := dragQueryFile.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), size+1)
			if got != size {
				return Clip{}, errors.New("Could not read file path")
			}
			path := syscall.UTF16ToString(buf)
			if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
				return Clip{}, errors.New("Only local files are supported")
			}
			paths = append(paths, path)
		}
		closeClipboard.Call()
		opened = false
		before := seq()
		result, err := collectEntries(paths)
		if seq() != before {
			return Clip{}, errors.New("Clipboard busy")
		}
		return result, err
	}
	if available(cfText) {
		b, e := getBytes(cfText, maxText*2+2)
		if e != nil {
			return c, e
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		s := syscall.UTF16ToString(u)
		if s == "" {
			return c, errors.New("Clipboard is empty")
		}
		c.Data = []byte(s)
		c.Header = Header{Kind: "text", Size: int64(len(c.Data))}
		_, e = validateHeader(c.Header)
		return c, e
	}
	return c, errors.New("Clipboard format not supported")
}
func encodeText(s string) []byte {
	u := append(utf16.Encode([]rune(s)), 0)
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return b
}
func writeClip(hwnd uintptr, c Clip) error {
	var format uintptr
	var b []byte
	switch c.Header.Kind {
	case "text":
		format = cfText
		b = encodeText(string(c.Data))
	case "dib":
		format = cfDIB
		b = c.Data
	case "dibv5":
		format = cfDIBV5
		b = c.Data
	default:
		return errors.New("Unsupported clipboard format")
	}
	if len(b) == 0 {
		return errors.New("Empty clipboard data")
	}
	h, _, _ := globalAlloc.Call(2, uintptr(len(b)))
	if h == 0 {
		return errors.New("Clipboard allocation failed")
	}
	a, _, _ := globalLock.Call(h)
	if a == 0 {
		globalFree.Call(h)
		return errors.New("Clipboard allocation failed")
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(a)), len(b)), b)
	globalUnlock.Call(h)
	if !clipboardOpen(hwnd) {
		globalFree.Call(h)
		return errors.New("Clipboard busy")
	}
	defer closeClipboard.Call()
	r, _, _ := emptyClipboard.Call()
	if r == 0 {
		globalFree.Call(h)
		return errors.New("Could not clear clipboard")
	}
	r, _, _ = setClipboardData.Call(format, h)
	if r == 0 {
		globalFree.Call(h)
		return errors.New("Could not set clipboard")
	}

	return nil
}
func enableBroadcast(c *net.UDPConn) error {
	raw, e := c.SyscallConn()
	if e != nil {
		return e
	}
	var se error
	e = raw.Control(func(fd uintptr) {
		se = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
	})
	if e != nil {
		return e
	}
	return se
}

type blob struct {
	size uint32
	data *byte
}

func protect(b []byte, decrypt bool) ([]byte, error) {
	if len(b) == 0 {
		return nil, nil
	}
	in := blob{uint32(len(b)), &b[0]}
	var out blob
	var r uintptr
	var e error
	if decrypt {
		r, _, e = crypt32.NewProc("CryptUnprotectData").Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	} else {
		r, _, e = crypt32.NewProc("CryptProtectData").Call(uintptr(unsafe.Pointer(&in)), p("ClipboardLink"), 0, 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	}
	if r == 0 {
		return nil, e
	}
	defer kernel32.NewProc("LocalFree").Call(uintptr(unsafe.Pointer(out.data)))
	return append([]byte(nil), unsafe.Slice(out.data, int(out.size))...), nil
}
func startup(enabled bool) error {
	const hkcu = 0x80000001
	var key uintptr
	r, _, _ := advapi32.NewProc("RegOpenKeyExW").Call(hkcu, p(`Software\Microsoft\Windows\CurrentVersion\Run`), 0, 2, uintptr(unsafe.Pointer(&key)))
	if r != 0 {
		return fmt.Errorf("Startup registry: %d", r)
	}
	defer advapi32.NewProc("RegCloseKey").Call(key)
	if !enabled {
		r, _, _ = advapi32.NewProc("RegDeleteValueW").Call(key, p("ClipboardLink"))
		if r == 0 || r == 2 {
			return nil
		}
		return fmt.Errorf("Startup registry: %d", r)
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	b := encodeText(`"` + exe + `" tray`)
	r, _, _ = advapi32.NewProc("RegSetValueExW").Call(key, p("ClipboardLink"), 0, 1, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if r != 0 {
		return fmt.Errorf("Startup registry: %d", r)
	}
	return nil
}

func unsupportedEntry(st os.FileInfo) bool {
	if st.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if a, ok := st.Sys().(*syscall.Win32FileAttributeData); ok {
		return a.FileAttributes&(0x400|0x1000|0x40000|0x400000) != 0
	}
	return false
}
