//go:build windows

package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	wsPopup           = 0x80000000
	wsVisible         = 0x10000000
	wsExTopmost       = 0x00000008
	wsExTransparent   = 0x00000020
	wsExToolWindow    = 0x00000080
	wsExLayered       = 0x00080000
	wsExNoActivate    = 0x08000000

	lwaAlpha              = 0x00000002
	wdaExcludeFromCapture = 0x00000011

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	wmClose   = 0x0010
	wmDestroy = 0x0002
	wmTimer   = 0x0113

	swpNoActivate = 0x0010
	swpShowWindow = 0x0040
	hwndTopmost   = ^uintptr(0) // (HWND)-1

	whKeyboardLL = 13
	whMouseLL    = 14
	llkhfInject  = 0x10
	llmhfInject  = 0x01
	wmKeyDown    = 0x0100
	wmSysKeyDown = 0x0104

	vkControl = 0x11
	vkShift   = 0x10
	vkMenu    = 0x12 // Alt
	vkP       = 0x50
)

var (
	gdi32 = syscall.NewLazyDLL("gdi32.dll")

	procRegisterClassExW          = user32.NewProc("RegisterClassExW")
	procCreateWindowExW           = user32.NewProc("CreateWindowExW")
	procDestroyWindow             = user32.NewProc("DestroyWindow")
	procDefWindowProcW            = user32.NewProc("DefWindowProcW")
	procSetLayeredWindowAttrs     = user32.NewProc("SetLayeredWindowAttributes")
	procSetWindowDisplayAffinity  = user32.NewProc("SetWindowDisplayAffinity")
	procSetWindowPos              = user32.NewProc("SetWindowPos")
	procSetTimer                  = user32.NewProc("SetTimer")
	procKillTimer                 = user32.NewProc("KillTimer")
	procGetMessageW               = user32.NewProc("GetMessageW")
	procTranslateMessage          = user32.NewProc("TranslateMessage")
	procDispatchMessageW          = user32.NewProc("DispatchMessageW")
	procPostQuitMessage           = user32.NewProc("PostQuitMessage")
	procSetWindowsHookExW         = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx       = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx            = user32.NewProc("CallNextHookEx")
	procGetAsyncKeyState          = user32.NewProc("GetAsyncKeyState")
	procCreateCursor              = user32.NewProc("CreateCursor")
	procCopyIcon                  = user32.NewProc("CopyIcon")
	procSetSystemCursor           = user32.NewProc("SetSystemCursor")
	procDestroyCursor             = user32.NewProc("DestroyCursor")
	procSystemParametersInfoW     = user32.NewProc("SystemParametersInfoW")
	procGetModuleHandleW          = kernel32.NewProc("GetModuleHandleW")
	procGetStockObject            = gdi32.NewProc("GetStockObject")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type kbdLLHookStruct struct {
	vkCode      uint32
	scanCode    uint32
	flags       uint32
	time        uint32
	dwExtraInfo uintptr
}

type msLLHookStruct struct {
	pt          winPoint
	mouseData   uint32
	flags       uint32
	time        uint32
	dwExtraInfo uintptr
}

// PrivacyController displays a pure-black WDA_EXCLUDEFROMCAPTURE shield across all physical
// monitors and blocks local physical keyboard/mouse input while letting remote phone input pass.
type PrivacyController struct {
	mu       sync.Mutex
	enabled  atomic.Bool
	hwnd     uintptr
	onLog    func(kind, msg string)
	onChange func(enabled bool)
	doneCh   chan struct{}
	classReg bool
}

var (
	globalPrivacy   *PrivacyController
	privacyWndProc  uintptr
	privacyKbdHook  uintptr
	privacyMouseHk  uintptr
	activeKbdHook   uintptr
	activeMouseHook uintptr
)

func init() {
	privacyWndProc = syscall.NewCallback(handlePrivacyWndProc)
	privacyKbdHook = syscall.NewCallback(handlePrivacyKbdHook)
	privacyMouseHk = syscall.NewCallback(handlePrivacyMouseHook)
}

func NewPrivacyController(onLog func(string, string), onChange func(bool)) *PrivacyController {
	pc := &PrivacyController{onLog: onLog, onChange: onChange}
	globalPrivacy = pc
	return pc
}

func (p *PrivacyController) IsEnabled() bool {
	return p.enabled.Load()
}

func (p *PrivacyController) SetEnabled(enable bool) error {
	p.mu.Lock()
	if enable {
		if p.enabled.Load() {
			p.mu.Unlock()
			return nil
		}
		ready := make(chan error, 1)
		done := make(chan struct{})
		p.doneCh = done
		p.mu.Unlock()
		go p.runOverlayThread(ready, done)
		if err := <-ready; err != nil {
			return err
		}
		return nil
	}
	hwnd := p.hwnd
	done := p.doneCh
	p.mu.Unlock()
	if hwnd == 0 {
		p.enabled.Store(false)
		return nil
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	if done != nil {
		<-done
	}
	return nil
}

func (p *PrivacyController) Shutdown() {
	_ = p.SetEnabled(false)
}

func virtualScreenBounds() (x, y, w, h int) {
	vx, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	vy, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	vw, _, _ := procGetSystemMetrics.Call(smCXVirtualScreen)
	vh, _, _ := procGetSystemMetrics.Call(smCYVirtualScreen)
	if vw <= 0 || vh <= 0 {
		sw, sh := getPhysicalScreenSize()
		return 0, 0, sw, sh
	}
	return int(int32(vx)), int(int32(vy)), int(int32(vw)), int(int32(vh))
}

var stdCursorIDs = []uintptr{
	32512, // OCR_NORMAL (Arrow)
	32513, // OCR_IBEAM
	32514, // OCR_WAIT
	32515, // OCR_CROSS
	32516, // OCR_UP
	32642, // OCR_SIZENWSE
	32643, // OCR_SIZENESW
	32644, // OCR_SIZEWE
	32645, // OCR_SIZENS
	32646, // OCR_SIZEALL
	32648, // OCR_NO
	32649, // OCR_HAND
	32650, // OCR_APPSTARTING
	32651, // OCR_HELP
}

// hideSystemCursors replaces all standard Windows cursors with a transparent 32x32 cursor
// so no cursor sprite is visible above the pure-black Privacy Mode overlay.
func hideSystemCursors(hInst uintptr) {
	// 32x32 1-bit mask: AND=0xFF (preserve screen), XOR=0x00 (no invert) => fully transparent.
	var andMask [128]byte
	var xorMask [128]byte
	for i := range andMask {
		andMask[i] = 0xFF
	}
	blank, _, _ := procCreateCursor.Call(
		hInst, 0, 0, 32, 32,
		uintptr(unsafe.Pointer(&andMask[0])),
		uintptr(unsafe.Pointer(&xorMask[0])),
	)
	if blank == 0 {
		return
	}
	defer procDestroyCursor.Call(blank)
	for _, id := range stdCursorIDs {
		dup, _, _ := procCopyIcon.Call(blank)
		if dup != 0 {
			// SetSystemCursor takes ownership of dup and destroys it automatically.
			_, _, _ = procSetSystemCursor.Call(dup, id)
		}
	}
}

// restoreSystemCursors reloads all default Windows cursors immediately via SPI_SETCURSORS.
func restoreSystemCursors() {
	const spiSetCursors = 0x0057
	_, _, _ = procSystemParametersInfoW.Call(spiSetCursors, 0, 0, 0)
}

func (p *PrivacyController) runOverlayThread(ready chan<- error, done chan<- struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className := syscall.StringToUTF16Ptr("MyConnectPrivacyShield")

	p.mu.Lock()
	if !p.classReg {
		blackBrush, _, _ := procGetStockObject.Call(4) // BLACK_BRUSH
		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   privacyWndProc,
			hInstance:     hInst,
			hbrBackground: blackBrush,
			lpszClassName: className,
		}
		r, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if r != 0 {
			p.classReg = true
		}
	}
	p.mu.Unlock()

	vx, vy, vw, vh := virtualScreenBounds()
	exStyle := uintptr(wsExTopmost | wsExToolWindow | wsExLayered | wsExTransparent | wsExNoActivate)
	style := uintptr(wsPopup | wsVisible)
	hwnd, _, createErr := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("MyConnect Privacy"))),
		style,
		uintptr(vx), uintptr(vy), uintptr(vw), uintptr(vh),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW failed: %v", createErr)
		return
	}

	// Solid 100% opaque black on the physical monitor.
	_, _, _ = procSetLayeredWindowAttrs.Call(hwnd, 0, 255, lwaAlpha)

	// CRITICAL: Exclude this black shield from ALL screen capture APIs (ddagrab/gdigrab/WGC)
	// so your phone sees the full bright desktop while bystanders see pure black!
	affOK, _, affErr := procSetWindowDisplayAffinity.Call(hwnd, wdaExcludeFromCapture)
	if affOK == 0 {
		_, _, _ = procDestroyWindow.Call(hwnd)
		ready <- fmt.Errorf("SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE) failed: %v", affErr)
		return
	}

	_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(vx), uintptr(vy), uintptr(vw), uintptr(vh), swpNoActivate|swpShowWindow)
	_, _, _ = procSetTimer.Call(hwnd, 1, 250, 0)

	// Hide the physical hardware cursor sprite on the laptop screen too!
	hideSystemCursors(hInst)

	// Install physical keyboard & mouse blockers (allow injected remote SendInput events!).
	activeKbdHook, _, _ = procSetWindowsHookExW.Call(whKeyboardLL, privacyKbdHook, hInst, 0)
	activeMouseHook, _, _ = procSetWindowsHookExW.Call(whMouseLL, privacyMouseHk, hInst, 0)

	p.mu.Lock()
	p.hwnd = hwnd
	p.enabled.Store(true)
	p.mu.Unlock()
	if p.onLog != nil {
		p.onLog("security", "Privacy Screen ENABLED (laptop blacked out + physical input blocked; Ctrl+Alt+Shift+P emergency exit)")
	}
	if p.onChange != nil {
		p.onChange(true)
	}
	ready <- nil

	var msg winMsg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	if activeKbdHook != 0 {
		_, _, _ = procUnhookWindowsHookEx.Call(activeKbdHook)
		activeKbdHook = 0
	}
	if activeMouseHook != 0 {
		_, _, _ = procUnhookWindowsHookEx.Call(activeMouseHook)
		activeMouseHook = 0
	}
	// Restore Windows default cursors immediately!
	restoreSystemCursors()
	p.mu.Lock()
	p.hwnd = 0
	p.doneCh = nil
	p.enabled.Store(false)
	p.mu.Unlock()
	if p.onLog != nil {
		p.onLog("security", "Privacy Screen DISABLED (laptop screen & physical input restored)")
	}
	if p.onChange != nil {
		p.onChange(false)
	}
}

func handlePrivacyWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTimer:
		vx, vy, vw, vh := virtualScreenBounds()
		_, _, _ = procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(vx), uintptr(vy), uintptr(vw), uintptr(vh), swpNoActivate|swpShowWindow)
		return 0
	case wmClose:
		_, _, _ = procKillTimer.Call(hwnd, 1)
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func isKeyDownAsync(vk int) bool {
	s, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return (s & 0x8000) != 0
}

func handlePrivacyKbdHook(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode >= 0 && lParam != 0 {
		kb := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
		// Always allow remote injected keystrokes from MyConnect (SendInput)!
		if (kb.flags & llkhfInject) != 0 {
			r, _, _ := procCallNextHookEx.Call(activeKbdHook, uintptr(nCode), wParam, lParam)
			return r
		}
		// Emergency local escape hatch: Ctrl + Alt + Shift + P
		if (wParam == wmKeyDown || wParam == wmSysKeyDown) && kb.vkCode == vkP &&
			isKeyDownAsync(vkControl) && isKeyDownAsync(vkMenu) && isKeyDownAsync(vkShift) {
			if globalPrivacy != nil {
				go func() { _ = globalPrivacy.SetEnabled(false) }()
			}
			r, _, _ := procCallNextHookEx.Call(activeKbdHook, uintptr(nCode), wParam, lParam)
			return r
		}
		// Block physical laptop keyboard while Privacy Mode is active.
		return 1
	}
	r, _, _ := procCallNextHookEx.Call(activeKbdHook, uintptr(nCode), wParam, lParam)
	return r
}

func handlePrivacyMouseHook(nCode int32, wParam uintptr, lParam uintptr) uintptr {
	if nCode >= 0 && lParam != 0 {
		ms := (*msLLHookStruct)(unsafe.Pointer(lParam))
		// Always allow remote injected mouse events from MyConnect (SendInput)!
		if (ms.flags & llmhfInject) != 0 {
			r, _, _ := procCallNextHookEx.Call(activeMouseHook, uintptr(nCode), wParam, lParam)
			return r
		}
		// Block physical laptop mouse/trackpad while Privacy Mode is active.
		return 1
	}
	r, _, _ := procCallNextHookEx.Call(activeMouseHook, uintptr(nCode), wParam, lParam)
	return r
}
