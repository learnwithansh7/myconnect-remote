package main

import (
	"encoding/binary"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procSetProcessDPIAware = user32.NewProc("SetProcessDPIAware")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procSendInput          = user32.NewProc("SendInput")
	procLockWorkStation    = user32.NewProc("LockWorkStation")
	procOpenClipboard      = user32.NewProc("OpenClipboard")
	procCloseClipboard     = user32.NewProc("CloseClipboard")
	procEmptyClipboard     = user32.NewProc("EmptyClipboard")
	procGetClipboardData   = user32.NewProc("GetClipboardData")
	procSetClipboardData   = user32.NewProc("SetClipboardData")
	procGetCursorInfo      = user32.NewProc("GetCursorInfo")
	procLoadCursorW        = user32.NewProc("LoadCursorW")
	procGetForegroundWin   = user32.NewProc("GetForegroundWindow")
	procGetWindowThreadPID = user32.NewProc("GetWindowThreadProcessId")
	procGetGUIThreadInfo   = user32.NewProc("GetGUIThreadInfo")
	procEnumDisplayMons    = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW    = user32.NewProc("GetMonitorInfoW")
	procOpenInputDesktop   = user32.NewProc("OpenInputDesktop")
	procGetThreadDesktop   = user32.NewProc("GetThreadDesktop")
	procSetThreadDesktop   = user32.NewProc("SetThreadDesktop")
	procCloseDesktop       = user32.NewProc("CloseDesktop")
	procGetUserObjInfoW    = user32.NewProc("GetUserObjectInformationW")
	procPostMessageW       = user32.NewProc("PostMessageW")
	procGetCurrentThreadID = kernel32.NewProc("GetCurrentThreadId")

	procGlobalAlloc         = kernel32.NewProc("GlobalAlloc")
	procGlobalLock          = kernel32.NewProc("GlobalLock")
	procGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	procGlobalMemoryStatus  = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStat  = kernel32.NewProc("GetSystemPowerStatus")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseMove       = 0x0001
	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000
	mouseAbsolute   = 0x8000
	wheelDelta      = 120

	keyEventKeyUp   = 0x0002
	keyEventUnicode = 0x0004

	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	uibcMove    = 0x01
	uibcDown    = 0x02
	uibcUp      = 0x03
	uibcClick   = 0x04
	uibcScrollV = 0x05
	uibcScrollH = 0x06
)

type mouseInput struct {
	dx          int32
	dy          int32
	mouseData   uint32
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

type keybdInput struct {
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

type winInputMouse struct {
	typ uint32
	_   uint32 // 64-bit alignment padding
	mi  mouseInput
}

type winInputKey struct {
	typ uint32
	_   uint32
	ki  keybdInput
	_   [8]byte // pad union to match sizeof(mouseInput)=32 on amd64
}

type memoryStatusEx struct {
	dwLength                uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

var vkMap = map[string]uint16{
	"backspace":  0x08,
	"tab":        0x09,
	"enter":      0x0D,
	"return":     0x0D,
	"shift":      0x10,
	"ctrl":       0x11,
	"alt":        0x12,
	"esc":        0x1B,
	"escape":     0x1B,
	"space":      0x20,
	"pageup":     0x21,
	"pagedown":   0x22,
	"end":        0x23,
	"home":       0x24,
	"left":       0x25,
	"up":         0x26,
	"right":      0x27,
	"down":       0x28,
	"delete":     0x2E,
	"win":        0x5B,
	"cmd":        0x5B,
	"f1":         0x70,
	"f2":         0x71,
	"f3":         0x72,
	"f4":         0x73,
	"f5":         0x74,
	"f11":        0x7A,
	"f12":        0x7B,
	"vol_mute":   0xAD,
	"vol_down":   0xAE,
	"vol_up":     0xAF,
	"media_next": 0xB0,
	"media_prev": 0xB1,
	"media_play": 0xB3,
}

type InputController struct {
	mu      sync.Mutex
	enabled bool
}

func NewInputController() *InputController {
	_, _, _ = procSetProcessDPIAware.Call()
	return &InputController{enabled: true}
}

func (c *InputController) IsEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

func (c *InputController) SetEnabled(v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enabled = v
}

func getPhysicalScreenSize() (int, int) {
	_, _, _ = procSetProcessDPIAware.Call()
	w, _, _ := procGetSystemMetrics.Call(0)
	h, _, _ := procGetSystemMetrics.Call(1)
	if w > 0 && h > 0 {
		return int(w), int(h)
	}
	return 1920, 1080
}

func sendMouseRaw(flags uint32, xU16, yU16 uint16, data int32) {
	runOnInputDesktop(func() {
		inp := winInputMouse{
			typ: inputMouse,
			mi: mouseInput{
				dx:        int32(xU16),
				dy:        int32(yU16),
				mouseData: uint32(data),
				dwFlags:   flags,
			},
		}
		_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&inp)), unsafe.Sizeof(inp))
	})
}

func sendVK(vk uint16, up bool) {
	runOnInputDesktop(func() {
		var flags uint32
		if up {
			flags = keyEventKeyUp
		}
		inp := winInputKey{
			typ: inputKeyboard,
			ki: keybdInput{
				wVk:     vk,
				dwFlags: flags,
			},
		}
		_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&inp)), unsafe.Sizeof(inp))
	})
}

type winPoint struct {
	x int32
	y int32
}

type winRect struct {
	left   int32
	top    int32
	right  int32
	bottom int32
}

type cursorInfo struct {
	cbSize      uint32
	flags       uint32
	hCursor     uintptr
	ptScreenPos winPoint
}

type guiThreadInfo struct {
	cbSize        uint32
	flags         uint32
	hwndActive    uintptr
	hwndFocus     uintptr
	hwndCapture   uintptr
	hwndMenuOwner uintptr
	hwndMoveSize  uintptr
	hwndCaret     uintptr
	rcCaret       winRect
}

const idcIBeam = 32513

var cachedIBeam uintptr

func desktopName(hDesk uintptr) string {
	if hDesk == 0 {
		return ""
	}
	var buf [128]uint16
	var needed uint32
	const uoiName = 2
	if r, _, _ := procGetUserObjInfoW.Call(hDesk, uoiName, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&needed))); r != 0 {
		return syscall.UTF16ToString(buf[:])
	}
	return ""
}

func activeInputDesktopName() string {
	const desktopGenericAll = 0x000F01FF
	hInput, _, _ := procOpenInputDesktop.Call(0, 0, desktopGenericAll)
	if hInput == 0 {
		return "Default"
	}
	defer procCloseDesktop.Call(hInput)
	name := desktopName(hInput)
	if name == "" {
		return "Default"
	}
	return name
}

// runOnInputDesktop switches the locked OS thread to the active Windows input desktop
// (Default or Winlogon Secure Desktop) when running under SYSTEM service privileges.
func runOnInputDesktop(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const desktopGenericAll = 0x000F01FF
	hInput, _, _ := procOpenInputDesktop.Call(0, 0, desktopGenericAll)
	if hInput != 0 {
		defer procCloseDesktop.Call(hInput)
		tid, _, _ := procGetCurrentThreadID.Call()
		hCur, _, _ := procGetThreadDesktop.Call(tid)
		inName := desktopName(hInput)
		curName := desktopName(hCur)
		if inName != "" && !strings.EqualFold(inName, curName) {
			_, _, _ = procSetThreadDesktop.Call(hInput)
		}
	}
	fn()
}

func monitorOff() {
	// HWND_BROADCAST=0xFFFF, WM_SYSCOMMAND=0x0112, SC_MONITORPOWER=0xF170, lParam=2 (power off display)
	_, _, _ = procPostMessageW.Call(0xFFFF, 0x0112, 0xF170, 2)
}

func isTextInputActive() bool {
	active := false
	runOnInputDesktop(func() {
		if cachedIBeam == 0 {
			h, _, _ := procLoadCursorW.Call(0, idcIBeam)
			cachedIBeam = h
		}
		// Check 1: Active mouse cursor is the I-beam text cursor (works in Chrome, Edge, VS Code, Electron, Explorer!)
		var ci cursorInfo
		ci.cbSize = uint32(unsafe.Sizeof(ci))
		if r, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); r != 0 {
			if ci.flags != 0 && cachedIBeam != 0 && ci.hCursor == cachedIBeam {
				active = true
				return
			}
		}
		// Check 2: Active foreground thread has a live Win32 text caret (works in Notepad, Run dialog, Explorer rename, etc.)
		fg, _, _ := procGetForegroundWin.Call()
		if fg != 0 {
			tid, _, _ := procGetWindowThreadPID.Call(fg, 0)
			if tid != 0 {
				var gti guiThreadInfo
				gti.cbSize = uint32(unsafe.Sizeof(gti))
				if r, _, _ := procGetGUIThreadInfo.Call(tid, uintptr(unsafe.Pointer(&gti))); r != 0 {
					if gti.hwndCaret != 0 {
						active = true
						return
					}
				}
			}
		}
	})
	return active
}

func sendUnicodeText(text string) {
	if len(text) > 1000 {
		text = text[:1000]
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, r := range text {
		switch r {
		case '\n', '\r':
			sendVK(0x0D, false)
			time.Sleep(6 * time.Millisecond)
			sendVK(0x0D, true)
			continue
		case '\t':
			sendVK(0x09, false)
			time.Sleep(6 * time.Millisecond)
			sendVK(0x09, true)
			continue
		case '\b':
			sendVK(0x08, false)
			time.Sleep(6 * time.Millisecond)
			sendVK(0x08, true)
			continue
		}
		runOnInputDesktop(func() {
			for _, u := range utf16.Encode([]rune{r}) {
				down := winInputKey{typ: inputKeyboard, ki: keybdInput{wVk: 0, wScan: u, dwFlags: keyEventUnicode}}
				up := winInputKey{typ: inputKeyboard, ki: keybdInput{wVk: 0, wScan: u, dwFlags: keyEventUnicode | keyEventKeyUp}}
				_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&down)), unsafe.Sizeof(down))
				_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&up)), unsafe.Sizeof(up))
			}
		})
	}
}

func mouseFlags(btn byte, down bool) uint32 {
	switch btn {
	case 1:
		if down {
			return mouseRightDown
		}
		return mouseRightUp
	case 2:
		if down {
			return mouseMiddleDown
		}
		return mouseMiddleUp
	default:
		if down {
			return mouseLeftDown
		}
		return mouseLeftUp
	}
}

func (c *InputController) HandleUIBC(pkt []byte) bool {
	if !c.IsEnabled() || len(pkt) != 8 {
		return false
	}
	mtype := pkt[0]
	flags := pkt[1]
	btn := flags & 0x03
	count := int((flags >> 4) & 0x0F)
	if count < 1 {
		count = 1
	} else if count > 2 {
		count = 2
	}
	xu := binary.BigEndian.Uint16(pkt[2:4])
	yu := binary.BigEndian.Uint16(pkt[4:6])
	data := int16(binary.BigEndian.Uint16(pkt[6:8]))

	switch mtype {
	case uibcMove:
		sendMouseRaw(mouseMove|mouseAbsolute, xu, yu, 0)
	case uibcDown:
		sendMouseRaw(mouseMove|mouseAbsolute, xu, yu, 0)
		sendMouseRaw(mouseFlags(btn, true)|mouseAbsolute, xu, yu, 0)
	case uibcUp:
		sendMouseRaw(mouseMove|mouseAbsolute, xu, yu, 0)
		sendMouseRaw(mouseFlags(btn, false)|mouseAbsolute, xu, yu, 0)
	case uibcClick:
		sendMouseRaw(mouseMove|mouseAbsolute, xu, yu, 0)
		time.Sleep(6 * time.Millisecond)
		fd := mouseFlags(btn, true)
		fu := mouseFlags(btn, false)
		for i := 0; i < count; i++ {
			sendMouseRaw(fd, 0, 0, 0)
			time.Sleep(16 * time.Millisecond)
			sendMouseRaw(fu, 0, 0, 0)
			if count > 1 && i == 0 {
				time.Sleep(55 * time.Millisecond)
			}
		}
	case uibcScrollV:
		sendMouseRaw(mouseWheel, 0, 0, int32(data)*wheelDelta)
	case uibcScrollH:
		sendMouseRaw(mouseHWheel, 0, 0, int32(data)*wheelDelta)
	default:
		return false
	}
	return true
}

func keyNameToVK(k string) (uint16, bool) {
	k = strings.ToLower(strings.TrimSpace(k))
	if vk, ok := vkMap[k]; ok {
		return vk, true
	}
	if len(k) == 1 {
		b := k[0]
		if b >= 'a' && b <= 'z' {
			return uint16(b - 'a' + 'A'), true
		}
		if b >= '0' && b <= '9' {
			return uint16(b), true
		}
	}
	return 0, false
}

func (c *InputController) HandleJSONCommand(msg map[string]any) bool {
	if !c.IsEnabled() {
		return false
	}
	mtype, _ := msg["type"].(string)
	switch strings.ToUpper(mtype) {
	case "KEY_TYPE":
		txt, _ := msg["text"].(string)
		if txt != "" {
			sendUnicodeText(txt)
		}
		return true
	case "KEY_PRESS":
		key, _ := msg["key"].(string)
		if vk, ok := keyNameToVK(key); ok {
			sendVK(vk, false)
			time.Sleep(8 * time.Millisecond)
			sendVK(vk, true)
			return true
		}
		if len(key) == 1 {
			sendUnicodeText(key)
			return true
		}
		return false
	case "HOTKEY":
		raw, ok := msg["keys"].([]any)
		if !ok || len(raw) == 0 {
			return false
		}
		vks := make([]uint16, 0, 4)
		for _, r := range raw {
			if len(vks) >= 4 {
				break
			}
			ks, _ := r.(string)
			if vk, found := keyNameToVK(ks); found {
				vks = append(vks, vk)
			}
		}
		if len(vks) == 0 {
			return false
		}
		for _, vk := range vks {
			sendVK(vk, false)
		}
		time.Sleep(15 * time.Millisecond)
		for i := len(vks) - 1; i >= 0; i-- {
			sendVK(vks[i], true)
		}
		return true
	}
	return false
}

func lockWorkstation() {
	_, _, _ = procLockWorkStation.Call()
}

func getClipboardText() string {
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return ""
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(h)
	// Read UTF-16LE null-terminated string safely (cap at 32k chars)
	u16 := make([]uint16, 0, 256)
	for i := 0; i < 32768; i++ {
		ch := *(*uint16)(unsafe.Pointer(ptr + uintptr(i*2)))
		if ch == 0 {
			break
		}
		u16 = append(u16, ch)
	}
	return string(utf16.Decode(u16))
}

func setClipboardText(text string) bool {
	if len(text) > 50000 {
		text = text[:50000]
	}
	u16 := utf16.Encode([]rune(text))
	u16 = append(u16, 0)
	byteLen := uintptr(len(u16) * 2)

	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	_, _, _ = procEmptyClipboard.Call()
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return false
	}
	dst := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(u16))
	copy(dst, u16)
	_, _, _ = procGlobalUnlock.Call(hMem)
	_, _, _ = procSetClipboardData.Call(cfUnicodeText, hMem)
	return true
}

func getMemoryLoadPct() int {
	var ms memoryStatusEx
	ms.dwLength = uint32(unsafe.Sizeof(ms))
	r, _, _ := procGlobalMemoryStatus.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 {
		return -1
	}
	return int(ms.dwMemoryLoad)
}

func getBatteryStatus() (pct int, charging bool, ok bool) {
	var sps systemPowerStatus
	r, _, _ := procGetSystemPowerStat.Call(uintptr(unsafe.Pointer(&sps)))
	if r == 0 || sps.BatteryLifePercent > 100 {
		return 0, false, false
	}
	return int(sps.BatteryLifePercent), sps.ACLineStatus == 1, true
}

type monitorInfoExW struct {
	cbSize    uint32
	rcMonitor winRect
	rcWork    winRect
	dwFlags   uint32
	szDevice  [32]uint16
}

type MonitorDesc struct {
	Index   int    `json:"index"`
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Primary bool   `json:"primary"`
}

var (
	monEnumMu   sync.Mutex
	monEnumList []MonitorDesc
)

var monEnumCB = syscall.NewCallback(func(hMon uintptr, hdc uintptr, rect *winRect, lParam uintptr) uintptr {
	var mi monitorInfoExW
	mi.cbSize = uint32(unsafe.Sizeof(mi))
	if r, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); r != 0 {
		w := int(mi.rcMonitor.right - mi.rcMonitor.left)
		h := int(mi.rcMonitor.bottom - mi.rcMonitor.top)
		idx := len(monEnumList)
		name := "Display " + itoaSimple(idx+1)
		primary := (mi.dwFlags & 1) != 0
		if primary {
			name += " (Primary)"
		}
		monEnumList = append(monEnumList, MonitorDesc{
			Index:   idx,
			Name:    name,
			Width:   w,
			Height:  h,
			Primary: primary,
		})
	}
	return 1
})

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func listMonitors() []MonitorDesc {
	_, _, _ = procSetProcessDPIAware.Call()
	monEnumMu.Lock()
	monEnumList = nil
	_, _, _ = procEnumDisplayMons.Call(0, 0, monEnumCB, 0)
	out := make([]MonitorDesc, len(monEnumList))
	copy(out, monEnumList)
	monEnumMu.Unlock()
	if len(out) == 0 {
		w, h := getPhysicalScreenSize()
		return []MonitorDesc{{Index: 0, Name: "Display 1 (Primary)", Width: w, Height: h, Primary: true}}
	}
	return out
}
