package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const wmDestroy = 2
const wmClose = 0x10
const wmCommand = 0x111
const wmTimer = 0x113
const wmClipboard = 0x31d
const wmTray = 0x8001
const wmReceive = 0x8002
const wmStatus = 0x8003
const wmCtlColorStatic = 0x138
const wmCtlColorEdit = 0x133
const wmCtlColorButton = 0x135
const wmSetFont = 0x30
const wmSetText = 0xC
const wmGetText = 0xD
const wmGetTextLength = 0xE
const bmSetCheck = 0xF1
const bmGetCheck = 0xF0
const idGenerate = 101
const idCopy = 102
const idApply = 103
const idPause = 104
const idStartup = 106
const idShow = 107
const idExit = 108
const idReveal = 109

var sendMessage = user32.NewProc("SendMessageW")
var postMessage = user32.NewProc("PostMessageW")
var showWindow = user32.NewProc("ShowWindow")
var defWindowProc = user32.NewProc("DefWindowProcW")
var hwndMain uintptr
var codeEdit, manualEdit, statusText, peerText, pauseButton, startupBox, revealButton uintptr
var deviceText, versionText uintptr
var appConfig Config
var currentCode string
var active *Link
var lastSequence uint32
var retryClipboard bool
var trayOK bool
var revealed bool
var bgBrush, editBrush, fontNormal, fontTitle, appIcon uintptr
var notifyIcon = shell32.NewProc("Shell_NotifyIconW")
var taskbarCreated uint32
var statuses = make(chan string, 32)
var received = make(chan request, 4)

type request struct {
	ctx  context.Context
	res  Result
	done chan error
}
type point struct{ X, Y int32 }
type msg struct {
	Hwnd           uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Pt             point
	Private        uint32
}
type wndClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}
type nid struct {
	Size                uint32
	Hwnd                uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Timeout             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}

func message(text string) {
	user32.NewProc("MessageBoxW").Call(hwndMain, p(text), p("ClipboardLink"), 0x30)
}
func setText(h uintptr, s string) {
	if h != 0 && getText(h) != s {
		sendMessage.Call(h, wmSetText, 0, p(s))
	}
}
func getText(h uintptr) string {
	n, _, _ := sendMessage.Call(h, wmGetTextLength, 0, 0)
	if n > 4096 {
		n = 4096
	}
	b := make([]uint16, n+1)
	sendMessage.Call(h, wmGetText, n+1, uintptr(unsafe.Pointer(&b[0])))
	return syscall.UTF16ToString(b)
}
func status(s string) { setText(statusText, s) }
func notify(s string) {
	select {
	case statuses <- s:
		postMessage.Call(hwndMain, wmStatus, 0, 0)
	default:
	}
}
func applyRemote(ctx context.Context, res Result) error {
	r := request{ctx: ctx, res: res, done: make(chan error, 1)}
	select {
	case received <- r:
		postMessage.Call(hwndMain, wmReceive, 0, 0)
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case e := <-r.done:
		return e
	case <-ctx.Done():
		return ctx.Err()
	}
}
func updateState() {
	if active == nil {
		setText(peerText, "Paused  |  Syncing disabled")
		setText(deviceText, "No active connection")
		setText(pauseButton, "Resume syncing")
		return
	}
	names := active.connectedNames(time.Now())
	if len(names) == 0 {
		setText(peerText, "Disconnected  |  Waiting for paired devices")
		setText(deviceText, "Searching your local network...")
	} else {
		noun := "devices"
		if len(names) == 1 {
			noun = "device"
		}
		setText(peerText, fmt.Sprintf("Connected  |  %d %s", len(names), noun))
		detail := names[0]
		if len(names) > 1 {
			detail += fmt.Sprintf("  +%d more", len(names)-1)
		}
		setText(deviceText, detail)
	}
	setText(pauseButton, "Pause syncing")
}
func closeLink() {
	discardVirtual(true)
	if active != nil {
		active.Close()
		active = nil
	}
	lastSequence = seq()
	retryClipboard = false
}
func manualIPs(s string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		ip := net.ParseIP(part)
		if ip == nil || ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLinkLocalUnicast()) {
			return nil, errors.New("Enter private IPv4 addresses separated by commas.")
		}
		v := ip.To4().String()
		if !seen[v] {
			out = append(out, v)
			seen[v] = true
		}
		if len(out) > 32 {
			return nil, errors.New("Too many manual peers")
		}
	}
	return out, nil
}
func startCurrent() error {
	if currentCode == "" || appConfig.Paused {
		return nil
	}
	key, e := parseCode(currentCode)
	if e != nil {
		return e
	}
	manual, e := manualIPs(appConfig.Manual)
	if e != nil {
		return e
	}
	lastSequence = seq()
	retryClipboard = false
	l, e := startLink(key, manual, applyRemote, notify)
	if e != nil {
		return e
	}
	active = l
	status("Waiting for paired devices. Copy a new item to sync.")
	return nil
}
func save() error { return saveConfig(appConfig, currentCode) }
func applySettings() {
	s := getText(codeEdit)
	key, e := parseCode(s)
	if e != nil {
		message(e.Error())
		return
	}
	manual := getText(manualEdit)
	if _, e = manualIPs(manual); e != nil {
		message(e.Error())
		return
	}
	s = codeEncoding.EncodeToString(key)
	if currentCode != "" && s != currentCode {
		r, _, _ := user32.NewProc("MessageBoxW").Call(hwndMain, p("Changing the pairing code disconnects all previous devices. Continue?"), p("ClipboardLink"), 0x34)
		if r != 6 {
			return
		}
	}
	closeLink()
	currentCode = s
	appConfig.Manual = manual
	appConfig.Paused = false
	setText(codeEdit, s)
	if e = save(); e != nil {
		status("Settings could not be saved: " + e.Error())
	}
	if e = startCurrent(); e != nil {
		status("Could not start: " + e.Error())
		message("Could not start syncing. Check whether another copy is running or the network ports are in use.\n\n" + e.Error())
		appConfig.Paused = true
		_ = save()
	}
	updateState()
}
func togglePause() {
	if active != nil {
		closeLink()
		appConfig.Paused = true
		status("Syncing paused. Clipboard remains local.")
	} else {
		if currentCode == "" {
			status("Create or enter a pairing code, then select Apply.")
			return
		}
		appConfig.Paused = false
		if e := startCurrent(); e != nil {
			appConfig.Paused = true
			status("Could not start: " + e.Error())
			message(e.Error())
		}
	}
	if e := save(); e != nil {
		status("Settings could not be saved: " + e.Error())
	}
	updateState()
}
func localClipboard() {
	s := seq()
	if isVirtualCurrent() {
		lastSequence = s
		retryClipboard = false
		return
	}
	discardVirtual(false)
	if s == lastSequence && !retryClipboard {
		return
	}
	if active == nil {
		lastSequence = s
		retryClipboard = false
		return
	}
	active.revokeOffer()
	if active.count() == 0 && len(active.manual) == 0 {
		lastSequence = s
		retryClipboard = false
		return
	}
	c, e := readClip(hwndMain)
	if e != nil {
		if e.Error() == "Clipboard busy" {
			retryClipboard = true
			return
		}
		lastSequence = s
		retryClipboard = false
		status(e.Error())
		return
	}
	lastSequence = seq()
	retryClipboard = false
	if privateClipboard(c, currentCode, getText(codeEdit)) {
		status("Pairing code kept on this device.")
		return
	}
	active.publish(c)
	switch c.Header.Kind {
	case "files":
		status(fmt.Sprintf("Sharing %d item(s). Paste on another device.", len(c.Paths)))
	case "text":
		status("Sending text...")
	default:
		status("Sending image...")
	}
}
func showMain() { showWindow.Call(hwndMain, 9); user32.NewProc("SetForegroundWindow").Call(hwndMain) }
func addTray() bool {
	n := nid{Hwnd: hwndMain, ID: 1, Flags: 7, Callback: wmTray, Icon: appIcon}
	n.Size = uint32(unsafe.Sizeof(n))
	copy(n.Tip[:], syscall.StringToUTF16("ClipboardLink"))
	r, _, _ := notifyIcon.Call(0, uintptr(unsafe.Pointer(&n)))
	return r != 0
}
func removeTray() {
	n := nid{Hwnd: hwndMain, ID: 1}
	n.Size = uint32(unsafe.Sizeof(n))
	notifyIcon.Call(2, uintptr(unsafe.Pointer(&n)))
}
func command(id int) {
	switch id {
	case idGenerate:
		s, e := newCode()
		if e != nil {
			message(e.Error())
			return
		}
		setText(codeEdit, s)
		status("New code created. Copy it to other devices, then select Apply.")
	case idCopy:
		s := getText(codeEdit)
		if _, e := parseCode(s); e != nil {
			message(e.Error())
			return
		}
		if active != nil {
			active.revokeOffer()
		}
		discardVirtual(false)
		if e := writeClip(hwndMain, Clip{Header: Header{Kind: "text", Size: int64(len(s))}, Data: []byte(s)}); e != nil {
			message(e.Error())
			return
		}
		lastSequence = seq()
		retryClipboard = false
		status("Pairing code copied locally. Share it only with trusted devices.")
	case idReveal:
		revealed = !revealed
		var ch uintptr = 0x2022
		if revealed {
			ch = 0
			setText(revealButton, "Hide")
		} else {
			setText(revealButton, "Show")
		}
		sendMessage.Call(codeEdit, 0xCC, ch, 0)
		user32.NewProc("InvalidateRect").Call(codeEdit, 0, 1)
	case idApply:
		applySettings()
	case idPause:
		togglePause()
	case idStartup:
		r, _, _ := sendMessage.Call(startupBox, bmGetCheck, 0, 0)
		v := r == 1
		if e := startup(v); e != nil {
			message(e.Error())
			if v {
				sendMessage.Call(startupBox, bmSetCheck, 0, 0)
			} else {
				sendMessage.Call(startupBox, bmSetCheck, 1, 0)
			}
			return
		}
		appConfig.Startup = v
		if e := save(); e != nil {
			status("Settings could not be saved: " + e.Error())
		}
	case idShow:
		showMain()
	case idExit:
		user32.NewProc("DestroyWindow").Call(hwndMain)
	}
}
func wndProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	if taskbarCreated != 0 && msg == taskbarCreated {
		trayOK = addTray()
		return 0
	}
	switch msg {
	case wmCommand:
		if lp != 0 || wp>>16 == 0 {
			command(int(wp & 0xffff))
		}
		return 0
	case wmClipboard:
		localClipboard()
		return 0
	case wmTimer:
		if retryClipboard {
			localClipboard()
		}
		updateState()
		return 0
	case wmReceive:
		for {
			select {
			case r := <-received:
				if r.ctx.Err() != nil || active == nil || r.ctx != active.ctx {
					r.done <- errors.New("Syncing paused")
					continue
				}
				var e error
				if r.res.Clip.Header.Kind == "files" {
					e = writeVirtual(active, r.res)
				} else {
					e = writeClip(hwndMain, r.res.Clip)
					if e == nil {
						discardVirtual(false)
					}
				}
				if e == nil {
					active.revokeOffer()
				}
				lastSequence = seq()
				retryClipboard = false
				r.done <- e
			default:
				return 0
			}
		}
	case wmStatus:
		for {
			select {
			case s := <-statuses:
				status(s)
			default:
				return 0
			}
		}
	case wmTray:
		switch lp & 0xffff {
		case 0x202, 0x203:
			showMain()
		case 0x205, 0x7b:
			trayMenu()
		}
		return 0
	case wmClose:
		if trayOK {
			showWindow.Call(hwnd, 0)
		} else {
			user32.NewProc("DestroyWindow").Call(hwnd)
		}
		return 0
	case wmDestroy:
		closeTrayPopup(0)
		closeLink()
		removeTray()
		user32.NewProc("RemoveClipboardFormatListener").Call(hwnd)
		user32.NewProc("KillTimer").Call(hwnd, 1)
		user32.NewProc("PostQuitMessage").Call(0)
		return 0
	case 0x2b:
		if drawButton(lp) {
			return 1
		}
	case wmCtlColorStatic, wmCtlColorButton:
		color := uintptr(0xeeeeee)
		if lp == peerText && active != nil && len(active.connectedNames(time.Now())) > 0 {
			color = 0x8bc955
		} else if lp == deviceText || lp == versionText {
			color = 0xa5a5a5
		}
		gdi32.NewProc("SetTextColor").Call(wp, color)
		gdi32.NewProc("SetBkColor").Call(wp, 0x181818)
		return bgBrush
	case wmCtlColorEdit:
		gdi32.NewProc("SetTextColor").Call(wp, 0xf0f0f0)
		gdi32.NewProc("SetBkColor").Call(wp, 0x292929)
		return editBrush
	}
	r, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wp, lp)
	return r
}
func control(cls, text string, style uint32, x, y, width, height, id int) uintptr {
	r, _, _ := user32.NewProc("CreateWindowExW").Call(0, p(cls), p(text), uintptr(style|0x50000000), uintptr(x), uintptr(y), uintptr(width), uintptr(height), hwndMain, uintptr(id), 0, 0)
	if r != 0 {
		sendMessage.Call(r, wmSetFont, fontNormal, 1)
	}
	return r
}
func label(text string, x, y, width, height int) uintptr {
	return control("STATIC", text, 0, x, y, width, height, 0)
}
func button(text string, x, y, width, height, id int) uintptr {
	return control("BUTTON", text, 0x10000|0xB, x, y, width, height, id)
}
func makeFont(size, weight int) uintptr {
	r, _, _ := gdi32.NewProc("CreateFontW").Call(uintptr(int32(-size)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, p("Segoe UI"))
	return r
}
func createUI() error {
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	bgBrush, _, _ = gdi32.NewProc("CreateSolidBrush").Call(0x181818)
	editBrush, _, _ = gdi32.NewProc("CreateSolidBrush").Call(0x292929)
	fontNormal = makeFont(15, 400)
	fontTitle = makeFont(30, 600)
	appIcon, _, _ = user32.NewProc("LoadIconW").Call(instance, 101)
	if appIcon == 0 {
		appIcon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512)
	}
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	cls := wndClass{Size: uint32(unsafe.Sizeof(wndClass{})), Proc: syscall.NewCallback(wndProc), Instance: instance, Icon: appIcon, Cursor: cursor, Background: bgBrush, ClassName: w("ClipboardLinkWindow"), SmallIcon: appIcon}
	r, _, e := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))
	if r == 0 {
		return e
	}
	hwndMain, _, e = user32.NewProc("CreateWindowExW").Call(0, p("ClipboardLinkWindow"), p("ClipboardLink"), 0x00CA0000, 0x80000000, 0x80000000, 588, 566, 0, 0, instance, 0)
	if hwndMain == 0 {
		return e
	}
	var dark int32 = 1
	dwm := syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	r, _, _ = dwm.Call(hwndMain, 20, uintptr(unsafe.Pointer(&dark)), 4)
	if r != 0 {
		dwm.Call(hwndMain, 19, uintptr(unsafe.Pointer(&dark)), 4)
	}
	title := label("ClipboardLink", 22, 15, 500, 38)
	sendMessage.Call(title, wmSetFont, fontTitle, 1)
	label("Copy here. Paste there. Stay on your local network.", 24, 59, 530, 24)
	peerText = label("Paused", 24, 94, 530, 24)
	deviceText = control("STATIC", "No active connection", 0x4000, 24, 118, 523, 23, 0)
	label("Pairing code", 24, 158, 530, 22)
	codeEdit = control("EDIT", currentCode, 0x10000|0x80|0x20|0x800000, 24, 182, 425, 31, 0)
	revealButton = button("Show", 459, 182, 88, 31, idReveal)
	sendMessage.Call(codeEdit, 0xCC, 0x2022, 0)
	sendMessage.Call(codeEdit, 0xC5, 120, 0)
	sendMessage.Call(codeEdit, 0xD3, 3, 6|(6<<16))
	button("New code", 24, 223, 106, 34, idGenerate)
	button("Copy code", 138, 223, 106, 34, idCopy)
	button("Apply", 441, 223, 106, 34, idApply)
	label("Manual peer IP addresses (optional)", 24, 272, 530, 22)
	manualEdit = control("EDIT", appConfig.Manual, 0x10000|0x80|0x800000, 24, 296, 523, 31, 0)
	sendMessage.Call(manualEdit, 0xC5, 1024, 0)
	label("Use the same code on each device. Only pair devices you trust.", 24, 335, 530, 22)
	startupBox = control("BUTTON", "Start with Windows", 0x10000|3, 24, 364, 220, 28, idStartup)
	if appConfig.Startup {
		sendMessage.Call(startupBox, bmSetCheck, 1, 0)
	}
	pauseButton = button("Resume syncing", 24, 402, 180, 36, idPause)
	button("Exit", 441, 402, 106, 36, idExit)
	statusText = control("STATIC", "Create or enter a pairing code, then select Apply.", 0x4000, 24, 449, 523, 23, 0)
	versionText = label("v1.0.0", 24, 482, 523, 22)
	task, _, _ := user32.NewProc("RegisterWindowMessageW").Call(p("TaskbarCreated"))
	taskbarCreated = uint32(task)
	trayOK = addTray()
	lastSequence = seq()
	r, _, e = user32.NewProc("AddClipboardFormatListener").Call(hwndMain)
	if r == 0 {
		return fmt.Errorf("Clipboard listener: %w", e)
	}
	user32.NewProc("SetTimer").Call(hwndMain, 1, 1000, 0)
	return nil
}
func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if e := initVirtual(); e != nil {
		message(e.Error())
		return
	}
	defer ole32.NewProc("OleUninitialize").Call()
	mutex, _, e := kernel32.NewProc("CreateMutexW").Call(0, 0, p(`Local\ClipboardLink.SingleInstance`))
	if mutex == 0 {
		message("Could not start ClipboardLink.")
		return
	}
	defer kernel32.NewProc("CloseHandle").Call(mutex)
	if e == syscall.Errno(183) {
		h, _, _ := user32.NewProc("FindWindowW").Call(p("ClipboardLinkWindow"), 0)
		if h != 0 {
			showWindow.Call(h, 9)
			user32.NewProc("SetForegroundWindow").Call(h)
		}
		return
	}
	var loadErr error
	appConfig, currentCode, loadErr = loadConfig()
	if loadErr != nil {
		appConfig = Config{Paused: true}
		currentCode = ""
	}
	if e := createUI(); e != nil {
		message("Could not create ClipboardLink: " + e.Error())
		return
	}
	if loadErr != nil {
		status("Settings could not be loaded. Enter a new pairing code.")
	} else if e := startCurrent(); e != nil {
		status("Could not start: " + e.Error())
	}
	updateState()
	if len(os.Args) < 2 || os.Args[1] != "tray" || !trayOK {
		showMain()
	}
	var m msg
	for {
		r, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		r = 0
		if trayPopup == 0 || m.Hwnd != trayPopup {
			r, _, _ = user32.NewProc("IsDialogMessageW").Call(hwndMain, uintptr(unsafe.Pointer(&m)))
		}
		if r == 0 {
			user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	time.Sleep(10 * time.Millisecond)
}
