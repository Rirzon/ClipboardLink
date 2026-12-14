package main

import (
	"syscall"
	"unsafe"
)

type highContrast struct {
	Size, Flags uint32
	Scheme      *uint16
}

type monitorInfo struct {
	Size          uint32
	Monitor, Work rect
	Flags         uint32
}

type paintStruct struct {
	DC              uintptr
	Erase           int32
	Paint           rect
	Restore, Update int32
	Reserved        [32]byte
}

var trayPopup uintptr
var trayRegistered bool
var trayOpening bool
var trayHover = -1
var trayPressed = -1
var trayPauseLabel string
var trayIDs = [...]int{idShow, idPause, idExit}

func nativeMenuRequired() bool {
	h := highContrast{Size: uint32(unsafe.Sizeof(highContrast{}))}
	r, _, _ := user32.NewProc("SystemParametersInfoW").Call(0x42, uintptr(h.Size), uintptr(unsafe.Pointer(&h)), 0)
	return r == 0 || h.Flags&1 != 0
}

func trayMenu() {
	if trayPopup != 0 {
		closeTrayPopup(0)
		return
	}
	trayPauseLabel = "Resume syncing"
	if active != nil {
		trayPauseLabel = "Pause syncing"
	}
	if !nativeMenuRequired() && openTrayPopup() {
		return
	}
	nativeTrayMenu()
}

func nativeTrayMenu() {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	appendMenu := user32.NewProc("AppendMenuW")
	appendMenu.Call(menu, 0, idShow, p("Open ClipboardLink"))
	appendMenu.Call(menu, 0, idPause, p(trayPauseLabel))
	appendMenu.Call(menu, 0x800, 0, 0)
	appendMenu.Call(menu, 0, idExit, p("Exit"))
	var pt point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	user32.NewProc("SetForegroundWindow").Call(hwndMain)
	r, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(pt.X), uintptr(pt.Y), 0, hwndMain, 0)
	postMessage.Call(hwndMain, 0, 0, 0)
	if r != 0 {
		command(int(r))
	}
}

func openTrayPopup() bool {
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	if !trayRegistered {
		cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
		c := wndClass{Size: uint32(unsafe.Sizeof(wndClass{})), Proc: syscall.NewCallback(trayPopupProc), Instance: instance, Cursor: cursor, ClassName: w("ClipboardLinkTrayPopup")}
		r, _, _ := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&c)))
		if r == 0 {
			return false
		}
		trayRegistered = true
	}
	var pt point
	r, _, _ := user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	if r == 0 {
		return false
	}
	mon, _, _ := user32.NewProc("MonitorFromPoint").Call(uintptr(uint64(uint32(pt.X))|uint64(uint32(pt.Y))<<32), 2)
	info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	r, _, _ = user32.NewProc("GetMonitorInfoW").Call(mon, uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return false
	}
	x, y := trayPosition(pt.X, pt.Y, info.Work.Left, info.Work.Top, info.Work.Right, info.Work.Bottom)
	trayHover, trayPressed = -1, -1
	trayOpening = true
	h, _, _ := user32.NewProc("CreateWindowExW").Call(0x80|8, p("ClipboardLinkTrayPopup"), p("ClipboardLink menu"), 0x80000000, uintptr(x), uintptr(y), trayWidth, trayHeight, hwndMain, 0, instance, 0)
	if h == 0 {
		trayOpening = false
		return false
	}
	trayPopup = h
	region, _, _ := gdi32.NewProc("CreateRoundRectRgn").Call(0, 0, trayWidth+1, trayHeight+1, 14, 14)
	if region != 0 {
		r, _, _ := user32.NewProc("SetWindowRgn").Call(h, region, 0)
		if r == 0 {
			gdi32.NewProc("DeleteObject").Call(region)
		}
	}
	r, _, _ = user32.NewProc("SetWindowPos").Call(h, ^uintptr(0), uintptr(x), uintptr(y), trayWidth, trayHeight, 0x40)
	if r == 0 {
		trayOpening = false
		closeTrayPopup(0)
		return false
	}
	user32.NewProc("SetForegroundWindow").Call(h)
	user32.NewProc("SetFocus").Call(h)
	user32.NewProc("SetCapture").Call(h)
	trayOpening = false
	fg, _, _ := user32.NewProc("GetForegroundWindow").Call()
	cap, _, _ := user32.NewProc("GetCapture").Call()
	if fg != h || cap != h {
		closeTrayPopup(0)
		return false
	}
	return true
}

func closeTrayPopup(id int) {
	h := trayPopup
	if h == 0 {
		return
	}
	trayPopup = 0
	trayHover, trayPressed = -1, -1
	cap, _, _ := user32.NewProc("GetCapture").Call()
	if cap == h {
		user32.NewProc("ReleaseCapture").Call()
	}
	user32.NewProc("DestroyWindow").Call(h)
	if id != 0 {
		command(id)
	}
}

func trayInvalidate(h uintptr) { user32.NewProc("InvalidateRect").Call(h, 0, 0) }
func setTrayHover(h uintptr, i int) {
	if trayHover != i {
		trayHover = i
		trayInvalidate(h)
	}
}

func trayPopupProc(h uintptr, message uint32, wp, lp uintptr) uintptr {
	x, y := int(int16(lp&0xffff)), int(int16((lp>>16)&0xffff))
	switch message {
	case 0xF:
		paintTrayPopup(h)
		return 0
	case 0x14:
		return 1
	case 0x200:
		setTrayHover(h, trayHit(x, y))
		return 0
	case 0x201:
		i := trayHit(x, y)
		if x < 0 || x >= trayWidth || y < 0 || y >= trayHeight {
			closeTrayPopup(0)
			return 0
		}
		trayPressed = i
		setTrayHover(h, i)
		return 0
	case 0x202:
		i := trayHit(x, y)
		if i >= 0 && i == trayPressed {
			closeTrayPopup(trayIDs[i])
		} else {
			trayPressed = -1
		}
		return 0
	case 0x204, 0x207, 0x20B, 0x20A, 0x20E, 0x10, 0x1F:
		closeTrayPopup(0)
		return 0
	case 0x100, 0x104:
		switch wp {
		case 0x1B, 0x12, 0x79:
			closeTrayPopup(0)
		case 0x26:
			if trayHover < 0 {
				setTrayHover(h, 2)
			} else {
				setTrayHover(h, (trayHover+2)%3)
			}
		case 0x28, 0x09:
			setTrayHover(h, (trayHover+1)%3)
		case 0x24:
			setTrayHover(h, 0)
		case 0x23:
			setTrayHover(h, 2)
		case 0x0D, 0x20:
			if trayHover >= 0 {
				closeTrayPopup(trayIDs[trayHover])
			}
		}
		return 0
	case 0x6:
		if wp&0xffff == 0 && !trayOpening {
			closeTrayPopup(0)
		}
		return 0
	case 0x8, 0x215:
		if !trayOpening {
			closeTrayPopup(0)
		}
		return 0
	case 0x87:
		return 0x4
	}
	r, _, _ := defWindowProc.Call(h, uintptr(message), wp, lp)
	return r
}

func trayRound(dc uintptr, r rect, bg, border uintptr, radius uintptr) {
	brush, _, _ := gdi32.NewProc("CreateSolidBrush").Call(bg)
	pen, _, _ := gdi32.NewProc("CreatePen").Call(0, 1, border)
	if brush == 0 || pen == 0 {
		if brush != 0 {
			gdi32.NewProc("DeleteObject").Call(brush)
		}
		if pen != 0 {
			gdi32.NewProc("DeleteObject").Call(pen)
		}
		return
	}
	selectObj := gdi32.NewProc("SelectObject")
	ob, _, _ := selectObj.Call(dc, brush)
	op, _, _ := selectObj.Call(dc, pen)
	gdi32.NewProc("RoundRect").Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), radius, radius)
	selectObj.Call(dc, ob)
	selectObj.Call(dc, op)
	gdi32.NewProc("DeleteObject").Call(brush)
	gdi32.NewProc("DeleteObject").Call(pen)
}

func paintTrayPopup(h uintptr) {
	var ps paintStruct
	dc, _, _ := user32.NewProc("BeginPaint").Call(h, uintptr(unsafe.Pointer(&ps)))
	if dc == 0 {
		return
	}
	defer user32.NewProc("EndPaint").Call(h, uintptr(unsafe.Pointer(&ps)))
	bounds := rect{0, 0, trayWidth, trayHeight}
	user32.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&bounds)), bgBrush)
	trayRound(dc, bounds, 0x202020, 0x383838, 14)
	selectObj := gdi32.NewProc("SelectObject")
	oldFont, _, _ := selectObj.Call(dc, fontNormal)
	mode, _, _ := gdi32.NewProc("SetBkMode").Call(dc, 1)
	color, _, _ := gdi32.NewProc("SetTextColor").Call(dc, 0xeeeeee)
	for i, text := range []string{"Open ClipboardLink", trayPauseLabel, "Exit"} {
		top := int32(trayRows[i])
		row := rect{6, top, trayWidth - 6, top + trayRowHeight}
		if trayHover == i {
			trayRound(dc, row, 0x353535, 0x353535, 7)
		}
		row.Left += 12
		row.Right -= 8
		user32.NewProc("DrawTextW").Call(dc, p(text), ^uintptr(0), uintptr(unsafe.Pointer(&row)), 0x4|0x20|0x800|0x8000)
	}
	separator := rect{16, 80, trayWidth - 16, 81}
	brush, _, _ := gdi32.NewProc("CreateSolidBrush").Call(0x383838)
	if brush != 0 {
		user32.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&separator)), brush)
		gdi32.NewProc("DeleteObject").Call(brush)
	}
	gdi32.NewProc("SetTextColor").Call(dc, color)
	gdi32.NewProc("SetBkMode").Call(dc, mode)
	if oldFont != 0 {
		selectObj.Call(dc, oldFont)
	}
}
