package main

// AnsFlow clipboard list popup (Win+V): numbered history near cursor,
// click or arrow+Enter pastes into the previous app, Esc closes.

import (
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const wmShowClip = 0x0400 + 2 // WM_USER+2, posted to tray window

var (
	clipPopup     uintptr
	clipList      uintptr
	clipPrevFocus uintptr
	clipOldProc   uintptr
)

func (a *app) requestClipPopup() {
	if a.hwnd == 0 {
		return
	}
	go func() {
		a.clip.windowsItems() // prefetch/cache Windows history off UI thread
		pPostMessageW.Call(a.hwnd, wmShowClip, 0, 0)
	}()
}

func (a *app) showClipPopup() {
	if clipPopup != 0 {
		pDestroyWindow.Call(clipPopup)
		clipPopup = 0
	}
	items := a.clip.historyPreview()
	fg, _, _ := pGetForegroundWindow.Call()
	clipPrevFocus = fg
	hInstance, _, _ := pGetModuleHandleW.Call(0)
	className := u16("AnsFlowClipClass")
	icon := embeddedIcon()
	if icon == 0 {
		icon, _, _ = pLoadIconW.Call(hInstance, 1)
	}
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   syscall.NewCallback(clipWndProc),
		HInstance:     hInstance,
		HIcon:         icon,
		HCursor:       cursor,
		LpszClassName: className,
	}
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	cx, cy := cursorPos()
	left, top, width, height := virtualScreen()
	w, h := 460, 60+28*maxInt(len(items), 1)
	if h > 420 {
		h = 420
	}
	x, y := cx, cy
	if x+w > left+width {
		x = left + width - w
	}
	if y+h > top+height {
		y = top + height - h
	}
	// WS_EX_TOPMOST|WS_EX_TOOLWINDOW, WS_POPUP|WS_CAPTION|WS_SYSMENU
	hwnd, _, _ := pCreateWindowExW.Call(0x00000008|0x00000080,
		uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(u16("AnsFlow clipboard — Enter paste, Esc close"))),
		0x80000000|0x00C00000|0x00080000, uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, hInstance, 0)
	if hwnd == 0 {
		logf("clip popup: create failed")
		return
	}
	clipPopup = hwnd
	// listbox child: WS_CHILD|WS_VISIBLE|WS_VSCROLL|LBS_NOTIFY
	lb, _, _ := pCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(u16("LISTBOX"))), 0,
		0x40000000|0x10000000|0x00200000|0x0001,
		4, 4, uintptr(w-16), uintptr(h-44), hwnd, 0, hInstance, 0)
	clipList = lb
	if len(items) == 0 {
		pSendMessageW.Call(lb, 0x0180, 0, uintptr(unsafe.Pointer(u16("(Windows clipboard history is empty - copy something first)")))) // LB_ADDSTRING
	}
	for i, it := range items {
		line := fmt.Sprintf("%d. %s", i+1, strings.ReplaceAll(it, "\n", " "))
		pSendMessageW.Call(lb, 0x0180, 0, uintptr(unsafe.Pointer(u16(line))))
	}
	pSendMessageW.Call(lb, 0x0186, 0, 0) // LB_SETCURSEL 0
	// subclass listbox for Enter/Esc/digits
	old, _, _ := pSetWindowLongPtrW.Call(lb, ^uintptr(3), syscall.NewCallback(clipListProc)) // GWLP_WNDPROC=-4
	clipOldProc = old
	pShowWindow.Call(hwnd, 5) // SW_SHOW
	pSetForegroundWindow.Call(hwnd)
	pSetFocus.Call(lb)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func closeClipPopup(pasteIndex int) {
	hwnd := clipPopup
	clipPopup = 0
	clipList = 0
	if hwnd != 0 {
		pDestroyWindow.Call(hwnd)
	}
	if pasteIndex >= 0 && globalApp != nil {
		if clipPrevFocus != 0 {
			pSetForegroundWindow.Call(clipPrevFocus)
		}
		go func() {
			time.Sleep(120 * time.Millisecond)
			globalApp.clip.pasteItem(pasteIndex)
		}()
	}
}

func clipListProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if message == 0x0100 { // WM_KEYDOWN
		switch wParam {
		case 0x0D: // Enter
			sel, _, _ := pSendMessageW.Call(clipList, 0x0188, 0, 0) // LB_GETCURSEL
			closeClipPopup(int(int32(sel)))
			return 0
		case 0x1B: // Esc
			closeClipPopup(-1)
			return 0
		}
		if wParam >= '1' && wParam <= '9' {
			closeClipPopup(int(wParam - '1'))
			return 0
		}
	}
	if message == 0x0203 { // WM_LBUTTONDBLCLK
		sel, _, _ := pSendMessageW.Call(clipList, 0x0188, 0, 0)
		closeClipPopup(int(int32(sel)))
		return 0
	}
	r, _, _ := pCallWindowProcW.Call(clipOldProc, hwnd, uintptr(message), wParam, lParam)
	return r
}

func clipWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case 0x0010: // WM_CLOSE
		closeClipPopup(-1)
		return 0
	case 0x0006: // WM_ACTIVATE, losing activation closes
		if wParam&0xFFFF == 0 && clipPopup == hwnd {
			go func() {
				time.Sleep(150 * time.Millisecond)
				if clipPopup == hwnd {
					pPostMessageW.Call(hwnd, 0x0010, 0, 0)
				}
			}()
		}
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}
