package main

import "unsafe"

type rect struct{ Left, Top, Right, Bottom int32 }
type drawItem struct {
	Type, ID, ItemID, Action, State uint32
	Window, DC                      uintptr
	Rect                            rect
	Data                            uintptr
}

func drawButton(ptr uintptr) bool {
	if ptr == 0 {
		return false
	}
	d := (*drawItem)(unsafe.Pointer(ptr))
	if d.Type != 4 {
		return false
	}
	bg := uintptr(0x323232)
	fg := uintptr(0xf2f2f2)
	if d.ID == idApply {
		bg = 0xe4e4e4
		fg = 0x141414
	}
	if d.State&1 != 0 {
		if d.ID == idApply {
			bg = 0xbdbdbd
		} else {
			bg = 0x464646
		}
	}
	if d.State&4 != 0 {
		fg = 0x808080
	}
	brush, _, _ := gdi32.NewProc("CreateSolidBrush").Call(bg)
	pen, _, _ := gdi32.NewProc("CreatePen").Call(0, 1, 0x494949)
	selectObj := gdi32.NewProc("SelectObject")
	oldBrush, _, _ := selectObj.Call(d.DC, brush)
	oldPen, _, _ := selectObj.Call(d.DC, pen)
	user32.NewProc("FillRect").Call(d.DC, uintptr(unsafe.Pointer(&d.Rect)), bgBrush)
	gdi32.NewProc("RoundRect").Call(d.DC, uintptr(d.Rect.Left), uintptr(d.Rect.Top), uintptr(d.Rect.Right), uintptr(d.Rect.Bottom), 8, 8)
	selectObj.Call(d.DC, oldBrush)
	selectObj.Call(d.DC, oldPen)
	gdi32.NewProc("DeleteObject").Call(brush)
	gdi32.NewProc("DeleteObject").Call(pen)
	oldFont, _, _ := selectObj.Call(d.DC, fontNormal)
	gdi32.NewProc("SetBkMode").Call(d.DC, 1)
	gdi32.NewProc("SetTextColor").Call(d.DC, fg)
	user32.NewProc("DrawTextW").Call(d.DC, p(getText(d.Window)), ^uintptr(0), uintptr(unsafe.Pointer(&d.Rect)), 0x1|0x4|0x20|0x800)
	selectObj.Call(d.DC, oldFont)
	if d.State&0x10 != 0 {
		r := d.Rect
		r.Left += 4
		r.Top += 4
		r.Right -= 4
		r.Bottom -= 4
		user32.NewProc("DrawFocusRect").Call(d.DC, uintptr(unsafe.Pointer(&r)))
	}
	return true
}
