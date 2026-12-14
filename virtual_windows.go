package main

import (
	"encoding/binary"
	"errors"
	"math"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var ole32 = syscall.NewLazyDLL("ole32.dll")
var oleSet = ole32.NewProc("OleSetClipboard")
var oleIs = ole32.NewProc("OleIsCurrentClipboard")
var comAlloc = ole32.NewProc("CoTaskMemAlloc")
var comFree = ole32.NewProc("CoTaskMemFree")
var currentVirtual uintptr
var formatDescriptor, formatContents, formatEffect uint16

const eNoInterface = 0x80004002
const eNotImpl = 0x80004001
const ePointer = 0x80004003
const eFail = 0x80004005
const eFormat = 0x80040064
const eMedium = 0x80040069
const eRead = 0x8003001E
const eDenied = 0x80030005
const eSeek = 0x80030019

type formatEtc struct {
	Format uint16
	Device uintptr
	Aspect uint32
	Index  int32
	Medium uint32
}
type medium struct {
	Type    uint32
	Data    uintptr
	Release uintptr
}
type virtualObject struct {
	refs   uint32
	link   *Link
	result Result
	index  int
	pos    int64
	cache  []byte
	base   int64
	mu     sync.Mutex
}

var objectMu sync.Mutex
var objects = map[uintptr]*virtualObject{}
var dataVT, streamVT []uintptr
var guidUnknown = [16]byte{0, 0, 0, 0, 0, 0, 0, 0, 0xc0, 0, 0, 0, 0, 0, 0, 0x46}
var guidData = [16]byte{0x0e, 1, 0, 0, 0, 0, 0, 0, 0xc0, 0, 0, 0, 0, 0, 0, 0x46}
var guidStream = [16]byte{0x0c, 0, 0, 0, 0, 0, 0, 0, 0xc0, 0, 0, 0, 0, 0, 0, 0x46}
var guidSequential = [16]byte{0x30, 0x3a, 0x73, 0x0c, 0x1c, 0x2a, 0xce, 0x11, 0xad, 0xe5, 0, 0xaa, 0, 0x44, 0x77, 0x3d}

func lookup(x uintptr) *virtualObject { objectMu.Lock(); defer objectMu.Unlock(); return objects[x] }
func createObject(o *virtualObject) uintptr {
	x, _, _ := comAlloc.Call(8)
	if x == 0 {
		return 0
	}
	vt := dataVT
	if o.index >= 0 {
		vt = streamVT
	}
	*(*uintptr)(unsafe.Pointer(x)) = uintptr(unsafe.Pointer(&vt[0]))
	o.refs = 1
	objectMu.Lock()
	objects[x] = o
	objectMu.Unlock()
	return x
}
func addRef(x uintptr) uintptr {
	objectMu.Lock()
	defer objectMu.Unlock()
	o := objects[x]
	if o == nil {
		return 0
	}
	o.refs++
	return uintptr(o.refs)
}
func release(x uintptr) uintptr {
	objectMu.Lock()
	o := objects[x]
	if o == nil {
		objectMu.Unlock()
		return 0
	}
	o.refs--
	n := o.refs
	if n == 0 {
		delete(objects, x)
	}
	objectMu.Unlock()
	if n == 0 {
		comFree.Call(x)
	}
	return uintptr(n)
}
func query(x, iid, out uintptr) uintptr {
	if iid == 0 || out == 0 {
		return ePointer
	}
	*(*uintptr)(unsafe.Pointer(out)) = 0
	o := lookup(x)
	if o == nil {
		return eFail
	}
	g := *(*[16]byte)(unsafe.Pointer(iid))
	if g == guidUnknown || (o.index < 0 && g == guidData) || (o.index >= 0 && (g == guidStream || g == guidSequential)) {
		addRef(x)
		*(*uintptr)(unsafe.Pointer(out)) = x
		return 0
	}
	return eNoInterface
}
func checkFormat(o *virtualObject, f *formatEtc) uintptr {
	if o == nil || f == nil {
		return ePointer
	}
	if f.Aspect != 1 {
		return eFormat
	}
	switch f.Format {
	case formatDescriptor, formatEffect:
		if f.Index != -1 {
			return eFormat
		}
		if f.Medium&1 == 0 {
			return eMedium
		}
	case formatContents:
		if f.Index < 0 || int(f.Index) >= len(o.result.Clip.Header.Files) {
			return eFormat
		}
		if f.Medium&4 == 0 {
			return eMedium
		}
	default:
		return eFormat
	}
	return 0
}
func globalData(b []byte) uintptr {
	h, _, _ := globalAlloc.Call(0x42, uintptr(len(b)))
	if h == 0 {
		return 0
	}
	a, _, _ := globalLock.Call(h)
	if a == 0 {
		globalFree.Call(h)
		return 0
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(a)), len(b)), b)
	globalUnlock.Call(h)
	return h
}
func getData(x, fp, mp uintptr) uintptr {
	if fp == 0 || mp == 0 {
		return ePointer
	}
	o := lookup(x)
	f := (*formatEtc)(unsafe.Pointer(fp))
	m := (*medium)(unsafe.Pointer(mp))
	*m = medium{}
	if f.Format == formatContents && f.Index == -1 && o != nil && len(o.result.Clip.Header.Files) == 1 {
		copyFormat := *f
		copyFormat.Index = 0
		f = &copyFormat
	}
	if e := checkFormat(o, f); e != 0 {
		return e
	}
	if f.Format == formatContents {
		v := createObject(&virtualObject{link: o.link, result: o.result, index: int(f.Index)})
		if v == 0 {
			return eFail
		}
		*m = medium{Type: 4, Data: v}
		return 0
	}
	b := []byte{1, 0, 0, 0}
	if f.Format == formatDescriptor {
		b = descriptor(o.result.Clip.Header.Files)
	}
	h := globalData(b)
	if h == 0 {
		return eFail
	}
	*m = medium{Type: 1, Data: h}
	return 0
}
func queryData(x, fp uintptr) uintptr {
	if fp == 0 {
		return ePointer
	}
	f := *(*formatEtc)(unsafe.Pointer(fp))
	if f.Format == formatContents && f.Index == -1 {
		o := lookup(x)
		if o != nil && len(o.result.Clip.Header.Files) == 1 {
			f.Index = 0
		}
	}
	return checkFormat(lookup(x), &f)
}
func enumData(x, direction, out uintptr) uintptr {
	if out == 0 {
		return ePointer
	}
	*(*uintptr)(unsafe.Pointer(out)) = 0
	if direction != 1 {
		return eNotImpl
	}
	f := []formatEtc{{Format: formatDescriptor, Aspect: 1, Index: -1, Medium: 1}, {Format: formatContents, Aspect: 1, Index: 0, Medium: 4}, {Format: formatEffect, Aspect: 1, Index: -1, Medium: 1}}
	r, _, _ := shell32.NewProc("SHCreateStdEnumFmtEtc").Call(uintptr(len(f)), uintptr(unsafe.Pointer(&f[0])), out)
	return r
}
func streamRead(x, buf, count, out uintptr) uintptr {
	if out != 0 {
		*(*uint32)(unsafe.Pointer(out)) = 0
	}
	if count == 0 {
		return 0
	}
	if buf == 0 {
		return ePointer
	}
	o := lookup(x)
	if o == nil {
		return eFail
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.link.ctx.Err() != nil {
		return eRead
	}
	size := o.result.Clip.Header.Files[o.index].Size
	requested := int64(uint32(count))
	n := requested
	if n > size-o.pos {
		n = size - o.pos
	}
	if n <= 0 {
		return 1
	}
	var done int64
	target := unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(n))
	for done < n {
		if o.pos < o.base || o.pos >= o.base+int64(len(o.cache)) {
			amount := int64(cacheSize)
			if n-done > amount {
				amount = n - done
			}
			if amount > rangeLimit {
				amount = rangeLimit
			}
			if amount > size-o.pos {
				amount = size - o.pos
			}
			b := make([]byte, int(amount))
			if e := o.link.fetchRange(o.result.Remote, o.result.Clip.Header.Token, uint32(o.index), o.pos, b); e != nil {
				if out != 0 {
					*(*uint32)(unsafe.Pointer(out)) = uint32(done)
				}
				return eRead
			}
			o.cache = b
			o.base = o.pos
		}
		k := copy(target[done:], o.cache[o.pos-o.base:])
		done += int64(k)
		o.pos += int64(k)
	}
	if out != 0 {
		*(*uint32)(unsafe.Pointer(out)) = uint32(done)
	}
	if done < requested {
		return 1
	}
	return 0
}
func streamSeek(x, offset, origin, out uintptr) uintptr {
	o := lookup(x)
	if o == nil {
		return eFail
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var base int64
	switch origin {
	case 0:
	case 1:
		base = o.pos
	case 2:
		base = o.result.Clip.Header.Files[o.index].Size
	default:
		return eSeek
	}
	d := int64(offset)
	if d > 0 && base > math.MaxInt64-d || d < 0 && d < -base {
		return eSeek
	}
	o.pos = base + d
	if out != 0 {
		*(*uint64)(unsafe.Pointer(out)) = uint64(o.pos)
	}
	return 0
}
func streamStat(x, out, flags uintptr) uintptr {
	if out == 0 {
		return ePointer
	}
	o := lookup(x)
	if o == nil {
		return eFail
	}
	b := unsafe.Slice((*byte)(unsafe.Pointer(out)), 80)
	clear(b)
	binary.LittleEndian.PutUint32(b[8:], 2)
	binary.LittleEndian.PutUint64(b[16:], uint64(o.result.Clip.Header.Files[o.index].Size))
	if flags&1 == 0 {
		u := append(utf16.Encode([]rune(o.result.Clip.Header.Files[o.index].Name)), 0)
		ptr, _, _ := comAlloc.Call(uintptr(len(u) * 2))
		if ptr == 0 {
			return eFail
		}
		copy(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(u)), u)
		binary.LittleEndian.PutUint64(b, uint64(ptr))
	}
	return 0
}
func streamClone(x, out uintptr) uintptr {
	if out == 0 {
		return ePointer
	}
	*(*uintptr)(unsafe.Pointer(out)) = 0
	o := lookup(x)
	if o == nil {
		return eFail
	}
	o.mu.Lock()
	v := createObject(&virtualObject{link: o.link, result: o.result, index: o.index, pos: o.pos})
	o.mu.Unlock()
	if v == 0 {
		return eFail
	}
	*(*uintptr)(unsafe.Pointer(out)) = v
	return 0
}
func streamCopy(x, dest, count, readOut, writtenOut uintptr) uintptr {
	if readOut != 0 {
		*(*uint64)(unsafe.Pointer(readOut)) = 0
	}
	if writtenOut != 0 {
		*(*uint64)(unsafe.Pointer(writtenOut)) = 0
	}
	if dest == 0 {
		return ePointer
	}
	vt := *(*uintptr)(unsafe.Pointer(dest))
	write := *(*uintptr)(unsafe.Pointer(vt + 4*8))
	buf := make([]byte, 256<<10)
	var total, wr uint64
	defer func() {
		if readOut != 0 {
			*(*uint64)(unsafe.Pointer(readOut)) = total
		}
		if writtenOut != 0 {
			*(*uint64)(unsafe.Pointer(writtenOut)) = wr
		}
	}()
	for total < uint64(count) {
		n := uint64(len(buf))
		if n > uint64(count)-total {
			n = uint64(count) - total
		}
		var got, put uint32
		r := streamRead(x, uintptr(unsafe.Pointer(&buf[0])), uintptr(n), uintptr(unsafe.Pointer(&got)))
		total += uint64(got)
		if got > 0 {
			hr, _, _ := syscall.SyscallN(write, dest, uintptr(unsafe.Pointer(&buf[0])), uintptr(got), uintptr(unsafe.Pointer(&put)))
			wr += uint64(put)
			if uint32(hr)&0x80000000 != 0 || put != got {
				return eFail
			}
		}
		if r != 0 {
			return r
		}
	}
	return 0
}
func initVirtual() error {
	r, _, _ := ole32.NewProc("OleInitialize").Call(0)
	if uint32(r)&0x80000000 != 0 {
		return errors.New("Could not initialize Windows clipboard")
	}
	reg := user32.NewProc("RegisterClipboardFormatW")
	a, _, _ := reg.Call(p("FileGroupDescriptorW"))
	b, _, _ := reg.Call(p("FileContents"))
	c, _, _ := reg.Call(p("Preferred DropEffect"))
	formatDescriptor, formatContents, formatEffect = uint16(a), uint16(b), uint16(c)
	if a == 0 || b == 0 || c == 0 {
		return errors.New("Could not register file clipboard formats")
	}
	cb := syscall.NewCallback
	dataVT = []uintptr{cb(query), cb(addRef), cb(release), cb(getData), cb(func(a, b, c uintptr) uintptr { return eNotImpl }), cb(queryData), cb(func(a, b, c uintptr) uintptr {
		if c != 0 {
			*(*formatEtc)(unsafe.Pointer(c)) = formatEtc{}
		}
		return eNotImpl
	}), cb(func(a, b, c, d uintptr) uintptr { return eNotImpl }), cb(enumData), cb(func(a, b, c, d, e uintptr) uintptr { return 0x80040003 }), cb(func(a, b uintptr) uintptr { return 0x80040003 }), cb(func(a, b uintptr) uintptr { return 0x80040003 })}
	streamVT = []uintptr{cb(query), cb(addRef), cb(release), cb(streamRead), cb(func(a, b, c, d uintptr) uintptr {
		if d != 0 {
			*(*uint32)(unsafe.Pointer(d)) = 0
		}
		return eDenied
	}), cb(streamSeek), cb(func(a, b uintptr) uintptr { return eDenied }), cb(streamCopy), cb(func(a, b uintptr) uintptr { return 0 }), cb(func(a uintptr) uintptr { return eNotImpl }), cb(func(a, b, c, d uintptr) uintptr { return eNotImpl }), cb(func(a, b, c, d uintptr) uintptr { return eNotImpl }), cb(streamStat), cb(streamClone)}
	return nil
}
func isVirtualCurrent() bool {
	if currentVirtual == 0 {
		return false
	}
	r, _, _ := oleIs.Call(currentVirtual)
	return uint32(r) == 0
}
func discardVirtual(clearClipboard bool) {
	if currentVirtual == 0 {
		return
	}
	if clearClipboard && isVirtualCurrent() {
		oleSet.Call(0)
	}
	release(currentVirtual)
	currentVirtual = 0
}
func writeVirtual(l *Link, r Result) error {
	for _, f := range r.Clip.Header.Files {
		if len(utf16.Encode([]rune(f.Name))) > 259 {
			return errors.New("File name too long")
		}
	}
	v := createObject(&virtualObject{link: l, result: r, index: -1})
	if v == 0 {
		return errors.New("Clipboard allocation failed")
	}
	hr, _, _ := oleSet.Call(v)
	if uint32(hr)&0x80000000 != 0 {
		release(v)
		return errors.New("Could not set virtual file clipboard")
	}
	discardVirtual(false)
	currentVirtual = v
	return nil
}
