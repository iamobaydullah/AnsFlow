package main

import (
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")
)

func proc(d *syscall.LazyDLL, name string) *syscall.LazyProc { return d.NewProc(name) }

var (
	pRegisterClassExW    = proc(user32, "RegisterClassExW")
	pCreateWindowExW     = proc(user32, "CreateWindowExW")
	pDefWindowProcW      = proc(user32, "DefWindowProcW")
	pGetMessageW         = proc(user32, "GetMessageW")
	pTranslateMessage    = proc(user32, "TranslateMessage")
	pDispatchMessageW    = proc(user32, "DispatchMessageW")
	pPostQuitMessage     = proc(user32, "PostQuitMessage")
	pCreatePopupMenu     = proc(user32, "CreatePopupMenu")
	pAppendMenuW         = proc(user32, "AppendMenuW")
	pTrackPopupMenu      = proc(user32, "TrackPopupMenu")
	pDestroyMenu         = proc(user32, "DestroyMenu")
	pSetForegroundWindow = proc(user32, "SetForegroundWindow")
	pGetCursorPos        = proc(user32, "GetCursorPos")
	pSetCursorPos        = proc(user32, "SetCursorPos")
	pGetSystemMetrics    = proc(user32, "GetSystemMetrics")
	pLoadIconW           = proc(user32, "LoadIconW")
	pLoadCursorW         = proc(user32, "LoadCursorW")
	pSetWindowsHookExW   = proc(user32, "SetWindowsHookExW")
	pCallNextHookEx      = proc(user32, "CallNextHookEx")
	pUnhookWindowsHookEx = proc(user32, "UnhookWindowsHookEx")
	pSendInput           = proc(user32, "SendInput")
	pMapVirtualKeyW      = proc(user32, "MapVirtualKeyW")
	pOpenClipboard       = proc(user32, "OpenClipboard")
	pCloseClipboard      = proc(user32, "CloseClipboard")
	pGetClipboardData    = proc(user32, "GetClipboardData")
	pSetClipboardData    = proc(user32, "SetClipboardData")
	pEmptyClipboard      = proc(user32, "EmptyClipboard")
	pGetClipboardSeq     = proc(user32, "GetClipboardSequenceNumber")
	pGetForegroundWindow = proc(user32, "GetForegroundWindow")
	pGetWindowThreadPID  = proc(user32, "GetWindowThreadProcessId")
	pMessageBoxW         = proc(user32, "MessageBoxW")
	pRegisterHotKey      = proc(user32, "RegisterHotKey")
	pGetAsyncKeyState    = proc(user32, "GetAsyncKeyState")
	pSendMessageW        = proc(user32, "SendMessageW")
	pPostMessageW        = proc(user32, "PostMessageW")
	pDestroyWindow       = proc(user32, "DestroyWindow")
	pShowWindow          = proc(user32, "ShowWindow")
	pSetFocus            = proc(user32, "SetFocus")
	pSetWindowLongPtrW   = proc(user32, "SetWindowLongPtrW")
	pCallWindowProcW     = proc(user32, "CallWindowProcW")

	pGetModuleHandleW = proc(kernel32, "GetModuleHandleW")
	pCreateMutexW     = proc(kernel32, "CreateMutexW")
	pGetLastError     = proc(kernel32, "GetLastError")
	pCloseHandle      = proc(kernel32, "CloseHandle")
	pGlobalAlloc      = proc(kernel32, "GlobalAlloc")
	pGlobalLock       = proc(kernel32, "GlobalLock")
	pGlobalUnlock     = proc(kernel32, "GlobalUnlock")
	pGlobalFree       = proc(kernel32, "GlobalFree")
	pOpenProcess      = proc(kernel32, "OpenProcess")
	pQueryFullImage   = proc(kernel32, "QueryFullProcessImageNameW")

	pShellNotifyIconW = proc(shell32, "Shell_NotifyIconW")
	pShellExecuteW    = proc(shell32, "ShellExecuteW")

	pRegOpenKeyExW   = proc(advapi32, "RegOpenKeyExW")
	pRegSetValueExW  = proc(advapi32, "RegSetValueExW")
	pRegDeleteValueW = proc(advapi32, "RegDeleteValueW")
	pRegCloseKey     = proc(advapi32, "RegCloseKey")
)

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

type point struct{ X, Y int32 }

func cursorPos() (int, int) {
	var pt point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	return int(pt.X), int(pt.Y)
}

func setCursorPos(x, y int) { pSetCursorPos.Call(uintptr(x), uintptr(y)) }

// virtual screen bounds
func virtualScreen() (left, top, width, height int) {
	l, _, _ := pGetSystemMetrics.Call(76) // SM_XVIRTUALSCREEN
	t, _, _ := pGetSystemMetrics.Call(77)
	w, _, _ := pGetSystemMetrics.Call(78)
	h, _, _ := pGetSystemMetrics.Call(79)
	return int(int32(l)), int(int32(t)), int(int32(w)), int(int32(h))
}

// ---- SendInput ----

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}
type mouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}
type input struct {
	Type uint32
	_    uint32
	Ki   keybdInput // union sized by mouseInput (same-ish); pad below
	_    [8]byte
}

const (
	inputMouse    = 0
	inputKeyboard = 1
	keyUp         = 0x0002
	keyExtended   = 0x0001
	keyScanCode   = 0x0008

	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000
	mouseXDown      = 0x0080
	mouseXUp        = 0x0100
)

func sendKey(vk uint16, up bool) {
	flags := uint32(0)
	if up {
		flags |= keyUp
	}
	if isExtendedVK(vk) {
		flags |= keyExtended
	}
	// Include the scan code: some targets (shell Win+V, Discord)
	// ignore VK-only synthetic input with wScan=0.
	scan, _, _ := pMapVirtualKeyW.Call(uintptr(vk), 0) // MAPVK_VK_TO_VSC
	in := input{Type: inputKeyboard, Ki: keybdInput{WVk: vk, WScan: uint16(scan), DwFlags: flags}}
	r, _, errno := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r == 0 {
		logf("sendinput: key 0x%02X up=%v failed: %v", vk, up, errno)
	}
}

func isExtendedVK(vk uint16) bool {
	switch vk {
	case 0x5B, 0x5C, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E, 0x24, 0x23, 0x21, 0x22, 0xA3, 0xA5:
		return true
	}
	return false
}

func tapKey(vk uint16) {
	sendKey(vk, false)
	time.Sleep(45 * time.Millisecond)
	sendKey(vk, true)
}

// sendShortcut holds keys briefly: instant down/up was missed by some apps
// (screenshot-selection copy with mouse-button Ctrl+C failed, 2027-01-01).
func keyInput(vk uint16, up bool) input {
	flags := uint32(0)
	if up {
		flags |= keyUp
	}
	if isExtendedVK(vk) {
		flags |= keyExtended
	}
	scan, _, _ := pMapVirtualKeyW.Call(uintptr(vk), 0)
	return input{Type: inputKeyboard, Ki: keybdInput{WVk: vk, WScan: uint16(scan), DwFlags: flags}}
}

func sendInputs(ins []input, what string) {
	if len(ins) == 0 {
		return
	}
	r, _, errno := pSendInput.Call(uintptr(len(ins)), uintptr(unsafe.Pointer(&ins[0])), unsafe.Sizeof(ins[0]))
	if int(r) != len(ins) {
		logf("sendinput: %s sent %d/%d failed: %v", what, r, len(ins), errno)
	}
}

// scanCodeForVK returns the set-1 scan code for common keys, for
// KEYEVENTF_SCANCODE input that looks like a physical key press.
// Extended keys (Win, arrows, ...) carry the E0 prefix via the
// KEYEVENTF_EXTENDEDKEY flag, so only the low byte is returned.
func scanCodeForVK(vk uint16) (uint16, bool) {
	if vk >= 'A' && vk <= 'Z' {
		// QWERTY rows: Q..P, A..L, Z..M
		rows := []struct {
			keys string
			base uint16
		}{
			{"QWERTYUIOP", 0x10},
			{"ASDFGHJKL", 0x1E},
			{"ZXCVBNM", 0x2C},
		}
		for _, r := range rows {
			for i := 0; i < len(r.keys); i++ {
				if uint16(r.keys[i]) == vk {
					return r.base + uint16(i), true
				}
			}
		}
	}
	if vk >= '1' && vk <= '9' {
		return 0x02 + (vk - '1'), true
	}
	switch vk {
	case '0':
		return 0x0B, true
	case 0x5B: // LWin
		return 0x5B, true
	case 0x5C: // RWin
		return 0x5C, true
	case 0x11: // LCtrl
		return 0x1D, true
	case 0x10: // LShift
		return 0x2A, true
	case 0x12: // LAlt
		return 0x38, true
	case 0x09: // Tab
		return 0x0F, true
	case 0x0D: // Enter
		return 0x1C, true
	case 0x1B: // Esc
		return 0x01, true
	case 0x20: // Space
		return 0x39, true
	case 0x25: // Left
		return 0x4B, true
	case 0x26: // Up
		return 0x48, true
	case 0x27: // Right
		return 0x4D, true
	case 0x28: // Down
		return 0x50, true
	case 0x2D: // Insert
		return 0x52, true
	case 0x2E: // Delete
		return 0x53, true
	case 0x24: // Home
		return 0x47, true
	case 0x23: // End
		return 0x4F, true
	case 0x21: // PageUp
		return 0x49, true
	case 0x22: // PageDown
		return 0x51, true
	}
	if vk >= 0x70 && vk <= 0x7B { // F1..F12
		if vk <= 0x79 {
			return 0x3B + (vk - 0x70), true
		}
		return 0x57 + (vk - 0x7A), true
	}
	return 0, false
}

func isWinChord(vks []uint16) bool {
	for _, vk := range vks {
		if vk == 0x5B || vk == 0x5C {
			return true
		}
	}
	return false
}

// scanKeyInput builds a KEYEVENTF_SCANCODE input (wVk=0, ignored in
// scancode mode per MS docs) for one key press/release.
func scanKeyInput(vk uint16, up bool) (input, bool) {
	scan, ok := scanCodeForVK(vk)
	if !ok {
		return input{}, false
	}
	flags := uint32(keyScanCode)
	if up {
		flags |= keyUp
	}
	if isExtendedVK(vk) {
		flags |= keyExtended
	}
	return input{Type: inputKeyboard, Ki: keybdInput{WVk: 0, WScan: scan, DwFlags: flags}}, true
}

// sendShortcut: Win chords go out in KEYEVENTF_SCANCODE mode, one
// sequential SendInput per key with short sleeps, like a physical
// keyboard. VK-mode synthetic Win+V opened the clipboard from the
// browser but not with Notepad++ focused (manual Win+V worked
// there), v0.3.3. Other chords keep the one-batch VK path that
// Ctrl+C/V/W rely on.
func sendShortcut(vks ...uint16) {
	if isWinChord(vks) {
		downs := make([]input, 0, len(vks))
		ok := true
		for _, vk := range vks {
			in, good := scanKeyInput(vk, false)
			if !good {
				ok = false
				break
			}
			downs = append(downs, in)
		}
		if ok {
			logf("sendinput: win chord scancode mode (%d keys)", len(vks))
			for i, in := range downs {
				sendInputs([]input{in}, "win chord down")
				if i < len(downs)-1 {
					time.Sleep(40 * time.Millisecond)
				}
			}
			time.Sleep(70 * time.Millisecond)
			for i := len(vks) - 1; i >= 0; i-- {
				in, _ := scanKeyInput(vks[i], true)
				sendInputs([]input{in}, "win chord up")
				if i > 0 {
					time.Sleep(30 * time.Millisecond)
				}
			}
			return
		}
		logf("sendinput: win chord has key without scancode, VK fallback")
	}
	downs := make([]input, 0, len(vks))
	for _, vk := range vks {
		downs = append(downs, keyInput(vk, false))
	}
	sendInputs(downs, "shortcut down")
	time.Sleep(70 * time.Millisecond)
	ups := make([]input, 0, len(vks))
	for i := len(vks) - 1; i >= 0; i-- {
		ups = append(ups, keyInput(vks[i], true))
	}
	sendInputs(ups, "shortcut up")
}

func sendMouse(flags, data uint32) {
	in := input{Type: inputMouse}
	mi := (*mouseInput)(unsafe.Pointer(&in.Ki))
	mi.MouseData = data
	mi.DwFlags = flags
	r, _, errno := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r == 0 {
		logf("sendinput: mouse flags=0x%X failed: %v", flags, errno)
	}
}

var vkNames = map[string]uint16{
	"ctrl": 0x11, "control": 0x11, "alt": 0x12, "shift": 0x10, "win": 0x5B, "meta": 0x5B,
	"tab": 0x09, "enter": 0x0D, "esc": 0x1B, "escape": 0x1B, "space": 0x20,
	"backspace": 0x08, "delete": 0x2E, "insert": 0x2D, "home": 0x24, "end": 0x23,
	"pageup": 0x21, "pagedown": 0x22, "left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
	"printscreen": 0x2C, "capslock": 0x14, "numlock": 0x90,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
	"-": 0xBD, "=": 0xBB, "[": 0xDB, "]": 0xDD, ";": 0xBA, "'": 0xDE, ",": 0xBC, ".": 0xBE, "/": 0xBF, "\\": 0xDC, "`": 0xC0,
	"volumeup": 0xAF, "volumedown": 0xAE, "mute": 0xAD,
}

func parseShortcut(s string) []uint16 {
	var out []uint16
	for _, part := range strings.Split(strings.ToLower(strings.TrimSpace(s)), "+") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if vk, ok := vkNames[part]; ok {
			out = append(out, vk)
		} else if len(part) == 1 {
			c := part[0]
			if c >= 'a' && c <= 'z' {
				out = append(out, uint16(c-'a'+'A'))
			} else if c >= '0' && c <= '9' {
				out = append(out, uint16(c))
			}
		}
	}
	return out
}

// ---- Clipboard ----

const cfUnicodeText = 13

func clipboardSeq() uint32 {
	r, _, _ := pGetClipboardSeq.Call()
	return uint32(r)
}

func getClipboardText() (string, bool) {
	r, _, _ := pOpenClipboard.Call(0)
	if r == 0 {
		return "", false
	}
	defer pCloseClipboard.Call()
	h, _, _ := pGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", false
	}
	ptr, _, _ := pGlobalLock.Call(h)
	if ptr == 0 {
		return "", false
	}
	defer pGlobalUnlock.Call(h)
	// read UTF-16 until NUL, cap 1M chars
	u := unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), 1<<20)
	n := 0
	for n < len(u) && u[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(u[:n]), true
}

func setClipboardText(s string) bool {
	r, _, _ := pOpenClipboard.Call(0)
	if r == 0 {
		return false
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return false
	}
	size := uintptr(len(u) * 2)
	h, _, _ := pGlobalAlloc.Call(0x0002, size) // GMEM_MOVEABLE
	if h == 0 {
		return false
	}
	ptr, _, _ := pGlobalLock.Call(h)
	if ptr == 0 {
		pGlobalFree.Call(h)
		return false
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(ptr)), len(u)), u)
	pGlobalUnlock.Call(h)
	r2, _, _ := pSetClipboardData.Call(cfUnicodeText, h)
	if r2 == 0 {
		pGlobalFree.Call(h)
		return false
	}
	return true
}

func foregroundExe() string {
	hwnd, _, _ := pGetForegroundWindow.Call()
	if hwnd == 0 {
		return ""
	}
	var pid uint32
	pGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ""
	}
	h, _, _ := pOpenProcess.Call(0x1000, 0, uintptr(pid)) // QUERY_LIMITED_INFORMATION
	if h == 0 {
		return ""
	}
	defer pCloseHandle.Call(h)
	buf := make([]uint16, 512)
	size := uint32(len(buf))
	r, _, _ := pQueryFullImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return ""
	}
	path := syscall.UTF16ToString(buf[:size])
	if i := strings.LastIndex(path, "\\"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func openBrowser(url string) {
	pShellExecuteW.Call(0, uintptr(unsafe.Pointer(u16("open"))),
		uintptr(unsafe.Pointer(u16(url))), 0, 0, 1)
}

func setAutoStart(enabled bool) {
	var key uintptr
	r, _, _ := pRegOpenKeyExW.Call(0x80000001, // HKEY_CURRENT_USER
		uintptr(unsafe.Pointer(u16(`Software\Microsoft\Windows\CurrentVersion\Run`))),
		0, 0x0002, uintptr(unsafe.Pointer(&key))) // KEY_SET_VALUE
	if r != 0 {
		return
	}
	defer pRegCloseKey.Call(key)
	if enabled {
		exe, _ := os.Executable()
		val := `"` + exe + `"`
		u, _ := syscall.UTF16FromString(val)
		pRegSetValueExW.Call(key, uintptr(unsafe.Pointer(u16("AnsFlow"))), 0, 1,
			uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)*2))
	} else {
		pRegDeleteValueW.Call(key, uintptr(unsafe.Pointer(u16("AnsFlow"))))
	}
}
