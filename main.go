package main

// AnsFlow v0.1.0 — lightweight Logi Options+ replacement with Flow-style
// Easy-Switch channel switching between two PCs (MX Master 4 on Bolt,
// MX Keys on Unifying, receivers in both PCs).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type app struct {
	settings *settingsStore
	clip     *clipboardManager
	devices  *deviceManager
	peer     *peerLink
	ui       *uiServer

	mu              sync.Mutex
	paused          bool
	lastSwitch      time.Time
	batteryNotified map[string]bool
	prevMouse       bool
	prevKeyboard    bool
	hwnd            uintptr
	edgeGuard       edgeGuard
}

// edgeGuard prevents ping-pong switching right after arrival: the arrival
// cursor sits near the switch edge, so edge switching stays disarmed for a
// short cooldown AND until the cursor has moved inward away from that edge.
type edgeGuard struct {
	disarmedUntil time.Time
	needLeave     bool
	disarmed      bool
	disarmLogged  bool
}

const (
	arrivalCooldown   = 1500 * time.Millisecond
	edgeLeaveDistance = 40 // px inward from the switch edge to re-arm
	arrivalInset      = 12 // px from the edge where the arrival cursor lands
)

func (g *edgeGuard) onArrival(now time.Time) {
	g.disarmedUntil = now.Add(arrivalCooldown)
	g.needLeave = true
	g.disarmed = true
	g.disarmLogged = false
}

// observe reports whether edge switching is allowed now, and whether this
// call transitioned disarmed -> armed (for one-time logging).
func (g *edgeGuard) observe(now time.Time, distFromSwitchEdge int) (allowed, rearmed bool) {
	if g.needLeave && distFromSwitchEdge > edgeLeaveDistance {
		g.needLeave = false
	}
	allowed = !g.needLeave && !now.Before(g.disarmedUntil)
	rearmed = g.disarmed && allowed
	if allowed {
		g.disarmed = false
	}
	return allowed, rearmed
}

func (a *app) disarmEdgeOnArrival(reason string) {
	a.mu.Lock()
	a.edgeGuard.onArrival(time.Now())
	already := a.edgeGuard.disarmLogged
	a.edgeGuard.disarmLogged = true
	a.mu.Unlock()
	if !already {
		logf("edge switch disarmed on arrival (%s), re-arms after %s and cursor leaves edge", reason, arrivalCooldown)
	}
}

func main() {
	args := strings.Join(os.Args[1:], " ")
	if strings.Contains(args, "--app") {
		runApp()
		return
	}
	// Watchdog: restart the app if it crashes; tray Exit uses code 42.
	if !acquireMutex("AnsFlowWatchdog") {
		return // already running
	}
	self, _ := os.Executable()
	for {
		cmd := exec.Command(self, "--app")
		cmd.Dir = filepath.Dir(self)
		err := cmd.Run()
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 42 {
			return
		}
		logf("watchdog: app exited (%v), restarting in 2s", err)
		time.Sleep(2 * time.Second)
	}
}

func acquireMutex(name string) bool {
	h, _, _ := pCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(u16(name))))
	if h == 0 {
		return true
	}
	err, _, _ := pGetLastError.Call()
	return err != 183 // ERROR_ALREADY_EXISTS
}

func runApp() {
	defer func() {
		if rec := recover(); rec != nil {
			logf("PANIC: %v", rec)
			os.Exit(1)
		}
	}()
	if !acquireMutex("AnsFlowApp") {
		logf("app already running, exiting")
		os.Exit(42)
	}
	a := &app{batteryNotified: map[string]bool{}}
	a.settings = loadSettings()
	a.clip = newClipboardManager()
	a.devices = newDeviceManager(a)
	a.peer = newPeerLink(a)
	a.ui = newUIServer(a)

	logf("AnsFlow %s started on %s (side=%s)", version, a.settings.get().PCName, a.settings.get().Side)
	setAutoStart(true)

	go a.clip.run()
	go a.devices.run()
	go a.devices.batteryLoop()
	go a.peer.run()
	go a.ui.run()
	go a.edgeLoop()

	if strings.TrimSpace(a.settings.get().PairCode) == "" {
		go func() {
			time.Sleep(1500 * time.Millisecond)
			a.openSettings()
		}()
	}
	a.messageLoop() // tray + hooks, blocks
}

func (a *app) openSettings() {
	for i := 0; i < 20 && a.ui.port == 0; i++ {
		time.Sleep(200 * time.Millisecond)
	}
	openBrowser(a.ui.url())
}

func (a *app) isPaused() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paused
}

// learnChannel records which Easy-Switch channel this PC is for a device.
func (a *app) learnChannel(kind string, channel int) {
	if channel < 1 || channel > 3 {
		return
	}
	a.settings.update(func(s *Settings) {
		if kind == "mouse" {
			s.MouseChannelThis = channel
		} else {
			s.KeyboardChannelThis = channel
		}
	})
	a.peer.announce()
}

func (a *app) onPeerSeen(info *peerInfo) {
	// Learn the other PC's channels from its own announcement.
	a.settings.update(func(s *Settings) {
		if s.PeerID == "" || s.PeerID == info.ID {
			if info.MouseChannel >= 1 && info.MouseChannel <= 3 {
				s.MouseChannelOther = info.MouseChannel
			}
			if info.KeyboardChannel >= 1 && info.KeyboardChannel <= 3 {
				s.KeyboardChannelOther = info.KeyboardChannel
			}
		}
	})
}

func (a *app) onPeerMessage(msg *wireMsg) {
	switch msg.Type {
	case "clipboard":
		a.clip.setFromPeer(msg.Text)
	case "arriving":
		a.clip.markArrived()
		a.disarmEdgeOnArrival("peer notice")
		// place cursor near (inset from) the edge facing the other PC
		left, top, width, height := virtualScreen()
		s := a.settings.get()
		x := left + width - 1 - arrivalInset
		if s.Side == "right" {
			x = left + arrivalInset
		}
		y := top + int(msg.Y*float64(height))
		if y < top+2 {
			y = top + 2
		}
		if y > top+height-3 {
			y = top + height - 3
		}
		setCursorPos(x, y)
		if s.NotifyArrival {
			a.balloon("AnsFlow", "Mouse + keyboard are now on this PC")
		}
	}
}

func (a *app) onDevicesChanged() {
	devs := a.devices.snapshot()
	mouseNow := devs["mouse"] != nil && devs["mouse"].Present
	keyboardNow := devs["keyboard"] != nil && devs["keyboard"].Present
	a.mu.Lock()
	wasHere := a.prevMouse || a.prevKeyboard
	a.prevMouse, a.prevKeyboard = mouseNow, keyboardNow
	a.mu.Unlock()
	if !wasHere && (mouseNow || keyboardNow) {
		a.disarmEdgeOnArrival("devices present")
	}
	// Physical Easy-Switch away: if the other PC now has the devices,
	// send the last copied text over.
	if wasHere && !mouseNow && !keyboardNow {
		go func() {
			for i := 0; i < 10; i++ {
				time.Sleep(700 * time.Millisecond)
				peer := a.peer.chosenPeer()
				if peer != nil && (peer.MousePresent || peer.KeyboardPresent) {
					if txt := a.clip.takeForSwitch(); txt != "" {
						a.peer.send(wireMsg{Type: "clipboard", Text: txt})
						logf("clipboard: sent last text after physical switch")
					}
					return
				}
			}
		}()
	}
}

func otherChannel(this, other int) int {
	if other >= 1 && other <= 3 {
		return other
	}
	if this == 1 {
		return 2
	}
	return 1
}

func (a *app) switchToOtherPC(reason string) bool {
	a.mu.Lock()
	if time.Since(a.lastSwitch) < 1500*time.Millisecond {
		a.mu.Unlock()
		return false
	}
	a.lastSwitch = time.Now()
	a.mu.Unlock()

	s := a.settings.get()
	mouseTarget := otherChannel(s.MouseChannelThis, s.MouseChannelOther)
	keyboardTarget := otherChannel(s.KeyboardChannelThis, s.KeyboardChannelOther)

	// clipboard + arrival notice first, then hardware channel switch
	_, cy := cursorPos()
	_, top, _, height := virtualScreen()
	yRatio := 0.5
	if height > 0 {
		yRatio = float64(cy-top) / float64(height)
	}
	a.peer.send(wireMsg{Type: "arriving", Y: yRatio})
	if txt := a.clip.takeForSwitch(); txt != "" {
		if a.peer.send(wireMsg{Type: "clipboard", Text: txt}) {
			logf("clipboard: sent last copied text to other PC (%d chars)", len(txt))
		}
	}
	ok := a.devices.switchDevices(mouseTarget, keyboardTarget)
	logf("switch (%s): mouse->ch%d keyboard->ch%d sent=%v", reason, mouseTarget, keyboardTarget, ok)
	if !ok && s.NotifySwitchFailed {
		a.balloon("AnsFlow", "Switch failed - mouse/keyboard are not on this PC or the receiver was not found. See the log from the tray menu.")
	}
	return ok
}

func (a *app) edgeLoop() {
	var edgeSince time.Time
	var edgeSide string
	for {
		time.Sleep(15 * time.Millisecond)
		s := a.settings.get()
		if !s.EdgeSwitch || a.isPaused() {
			edgeSide = ""
			continue
		}
		devs := a.devices.snapshot()
		if devs["mouse"] == nil || !devs["mouse"].Present {
			edgeSide = ""
			continue
		}
		if a.peer.chosenPeer() == nil {
			edgeSide = "" // other PC offline: do not jump into the void
			continue
		}
		x, _ := cursorPos()
		left, _, width, _ := virtualScreen()
		distFromSwitchEdge := x - left
		if s.Side == "left" {
			distFromSwitchEdge = left + width - 1 - x
		}
		a.mu.Lock()
		allowed, rearmed := a.edgeGuard.observe(time.Now(), distFromSwitchEdge)
		a.mu.Unlock()
		if rearmed {
			logf("edge switch re-armed (cooldown over, cursor left edge)")
		}
		if !allowed {
			edgeSide = ""
			continue
		}
		side := ""
		if x <= left && s.Side == "right" {
			side = "left"
		} else if x >= left+width-1 && s.Side == "left" {
			side = "right"
		}
		if side == "" {
			edgeSide = ""
			continue
		}
		if edgeSide != side {
			edgeSide = side
			edgeSince = time.Now()
			continue
		}
		if time.Since(edgeSince) >= time.Duration(s.EdgeDwellMs)*time.Millisecond {
			edgeSide = ""
			a.switchToOtherPC("edge " + side)
			time.Sleep(1200 * time.Millisecond)
		}
	}
}

func (a *app) checkBattery(dev *hidDevice) {
	s := a.settings.get()
	a.mu.Lock()
	defer a.mu.Unlock()
	if dev.Battery < 0 {
		return
	}
	if dev.Battery > s.BatteryLowPercent+5 || dev.Charging {
		a.batteryNotified[dev.Kind] = false
		return
	}
	if dev.Battery <= s.BatteryLowPercent && !a.batteryNotified[dev.Kind] && s.NotifyBattery {
		a.batteryNotified[dev.Kind] = true
		name := "MX Master 4 mouse"
		if dev.Kind == "keyboard" {
			name = "MX Keys keyboard"
		}
		a.balloon("AnsFlow battery low", fmt.Sprintf("%s battery %d%% - please charge it", name, dev.Battery))
		logf("battery low: %s %d%%", dev.Kind, dev.Battery)
	}
}

var mediaControls = map[string]bool{
	"key:VOLUME_UP": true, "key:VOLUME_DOWN": true, "key:MUTE": true,
	"key:PLAY_PAUSE": true, "key:NEXT_TRACK": true, "key:PREV_TRACK": true,
}

var (
	dedupeMu   sync.Mutex
	dedupeLast = map[string]time.Time{} // HID-path executions
	hookLast   = map[string]time.Time{} // hook-path executions
)

// canonicalControl maps raw HID ids of media keys (hid:00e8) to the
// key: id (key:VOLUME_DOWN) so hook and HID events for the same
// physical key share one dedupe slot and one assignment lookup,
// whichever id form the user assigned (v0.2.2 log: VOLUME_DOWN
// duplicated with no control log line, Mute never appeared).
func canonicalControl(control string) string {
	if strings.HasPrefix(control, "hid:") {
		var cid uint64
		if _, err := fmt.Sscanf(control[4:], "%x", &cid); err == nil {
			if alias := mediaControlForCID(uint16(cid)); alias != "" {
				return alias
			}
		}
	}
	return control
}

// One physical media-key press can arrive via BOTH the keyboard hook
// (F11/F12/VK, fast) and the HID++ divert event (seen ~2s later on the
// user's PC, v0.2.1 log: hook paste1 at 16:04:14, HID paste1 again at
// 16:04:16). Path selection: the hook path always executes (so rapid
// intentional repeats work); a HID event for the same control within
// 3s of a hook execution is the same press and is ignored. HID-only
// presses (e.g. Mute, which may never reach the hook) execute normally,
// deduped at 700ms against other HID events.
func shouldExecuteFrom(control, action, source string, now time.Time) bool {
	control = canonicalControl(control)
	if !mediaControls[control] {
		return true
	}
	dedupeMu.Lock()
	defer dedupeMu.Unlock()
	if source == "hook" {
		// Bounce/auto-repeat guard: a second hook event for the same
		// key+action within 400ms is the same press (v0.2.2 log
		// VOLUME_DOWN fired twice, second with no log line
		// because hook logging was throttled). Intentional repeats
		// slower than that still execute.
		if last, ok := hookLast[control+"|"+action]; ok && now.Sub(last) < 400*time.Millisecond {
			return false
		}
		hookLast[control+"|"+action] = now
		hookLast[control] = now
		return true
	}
	if last, ok := hookLast[control]; ok && now.Sub(last) < 3*time.Second {
		return false
	}
	key := control + "|" + action
	if last, ok := dedupeLast[key]; ok && now.Sub(last) < 700*time.Millisecond {
		return false
	}
	dedupeLast[key] = now
	return true
}

func shouldExecute(control, action string, now time.Time) bool {
	return shouldExecuteFrom(control, action, "hid", now)
}

func (a *app) executeControlFrom(control string, assign Assignment, source string) {
	if !shouldExecuteFrom(control, assign.Action, source, time.Now()) {
		logf("dedupe: %s action=%s duplicate press ignored (%s path)", control, assign.Action, source)
		return
	}
	a.executeAction(assign)
}

func (a *app) executeControl(control string, assign Assignment) {
	a.executeControlFrom(control, assign, "hid")
}

func (a *app) handleControl(control string) {
	control = canonicalControl(control)
	assign, ok := a.settings.assignmentFor(control, foregroundExe())
	if !ok {
		// The user may have assigned the raw hid:00e7 control instead of
		// key:MUTE (both appear in the controls list); the divert event
		// is translated to key:MUTE, so fall back to the hid id or the
		// press silently does nothing (Mute absent from v0.2.1 log).
		if cid, isMedia := keyboardMediaCIDs[control]; isMedia {
			assign, ok = a.settings.assignmentFor(fmt.Sprintf("hid:%04x", cid), foregroundExe())
		}
	}
	if !ok {
		logf("control %s pressed but no assignment found", control)
		return
	}
	a.executeControl(control, assign)
}

// shortcutForAction maps shortcut actions to VK sequences. Kept pure
// for tests: v0.3.0 clipboard removal left paste/windows-clipboard
// assignments visible in Settings but presses did nothing on the
// user's PC with no log line, so dispatch is now logged + tested.
func shortcutForAction(action string) []uint16 {
	switch action {
	case "paste":
		return []uint16{0x11, 'V'}
	case "copy":
		return []uint16{0x11, 'C'}
	case "close-tab":
		return []uint16{0x11, 'W'}
	case "windows-clipboard":
		return []uint16{0x5B, 'V'}
	case "cut":
		return []uint16{0x11, 'X'}
	case "undo":
		return []uint16{0x11, 'Z'}
	case "redo":
		return []uint16{0x11, 'Y'}
	case "screenshot":
		return []uint16{0x5B, 0x10, 'S'}
	case "task-view":
		return []uint16{0x5B, 0x09}
	case "desktop-left":
		return []uint16{0x11, 0x5B, 0x25}
	case "desktop-right":
		return []uint16{0x11, 0x5B, 0x27}
	case "show-desktop":
		return []uint16{0x5B, 'D'}
	case "lock-pc":
		return []uint16{0x5B, 'L'}
	case "zoom-in":
		return []uint16{0x11, 0xBB}
	case "zoom-out":
		return []uint16{0x11, 0xBD}
	}
	return nil
}

func (a *app) executeAction(as Assignment) {
	logf("action: executing %s", as.Action)
	if as.Action == "windows-clipboard" {
		logf("windows-clipboard: sending Win+V scancode mode, foreground=%s", foregroundExe())
	}
	if vks := shortcutForAction(as.Action); vks != nil {
		sendShortcut(vks...)
		return
	}
	switch as.Action {
	case "volume-up":
		tapKey(0xAF)
	case "volume-down":
		tapKey(0xAE)
	case "mute":
		tapKey(0xAD)
	case "play-pause":
		tapKey(0xB3)
	case "next-track":
		tapKey(0xB0)
	case "prev-track":
		tapKey(0xB1)
	case "calculator":
		tapKey(0xB7)
	case "back":
		sendMouse(mouseXDown, 1)
		sendMouse(mouseXUp, 1)
	case "forward":
		sendMouse(mouseXDown, 2)
		sendMouse(mouseXUp, 2)
	case "middle-click":
		sendMouse(mouseMiddleDown, 0)
		sendMouse(mouseMiddleUp, 0)
	case "scroll-up":
		sendMouse(mouseWheel, 120)
	case "scroll-down":
		sendMouse(mouseWheel, uint32(0xFFFFFF88)) // -120
	case "hscroll-left":
		sendMouse(mouseHWheel, uint32(0xFFFFFF88))
	case "hscroll-right":
		sendMouse(mouseHWheel, 120)
	case "switch-pc":
		a.switchToOtherPC("assigned action")
	case "keyboard-shortcut":
		if vks := parseShortcut(as.Shortcut); len(vks) > 0 {
			sendShortcut(vks...)
		}
	case "none":
	default:
		logf("action: unknown action %q, nothing executed", as.Action)
	}
}

// ---- Tray + hooks + message loop ----

const (
	wmTrayIcon = 0x0400 + 1 // WM_USER+1
	wmHotkey   = 0x0312
	wmCommand  = 0x0111
	wmDestroy  = 0x0002

	menuSettings = 1001
	menuSwitch   = 1002
	menuPause    = 1003
	menuLog      = 1004
	menuExit     = 1005

	nimAdd     = 0
	nimModify  = 1
	nimDelete  = 2
	nifMessage = 0x01
	nifIcon    = 0x02
	nifTip     = 0x04
	nifInfo    = 0x10
)

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeout         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

var globalApp *app

func (a *app) balloon(title, text string) {
	if a.hwnd == 0 {
		return
	}
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hwnd
	nid.UID = 1
	nid.UFlags = nifInfo
	copyUTF16(nid.SzInfoTitle[:], title)
	copyUTF16(nid.SzInfo[:], text)
	nid.DwInfoFlags = 1 // NIIF_INFO
	pShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func copyUTF16(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	copy(dst, u)
}

func (a *app) messageLoop() {
	runtime.LockOSThread()
	globalApp = a
	hInstance, _, _ := pGetModuleHandleW.Call(0)
	className := u16("AnsFlowTrayClass")
	icon := embeddedIcon() // 2C logo, embedded so source-only builds carry it
	if icon == 0 {
		icon, _, _ = pLoadIconW.Call(hInstance, 1)
	}
	if icon == 0 {
		icon, _, _ = pLoadIconW.Call(0, 32512) // IDI_APPLICATION
	}
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInstance,
		HIcon:         icon,
		HCursor:       cursor,
		LpszClassName: className,
	}
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	hwnd, _, _ := pCreateWindowExW.Call(0x80, // WS_EX_TOOLWINDOW
		uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(u16("AnsFlow"))),
		0x80000000, 0, 0, 0, 0, 0, 0, hInstance, 0)
	a.hwnd = hwnd

	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayIcon
	nid.HIcon = icon
	copyUTF16(nid.SzTip[:], "AnsFlow "+version)
	pShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	defer pShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))

	// backup hotkeys Ctrl+Alt+Left/Right
	pRegisterHotKey.Call(hwnd, 1, 0x0001|0x0002, 0x25)
	pRegisterHotKey.Call(hwnd, 2, 0x0001|0x0002, 0x27)

	installHooks(a)

	var m msg
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	a := globalApp
	switch message {
	case wmTrayIcon:
		if lParam == 0x0205 || lParam == 0x0202 { // RBUTTONUP / LBUTTONUP
			if lParam == 0x0202 {
				go a.openSettings()
			} else {
				a.showTrayMenu()
			}
		}
		return 0
	case wmHotkey:
		go a.switchToOtherPC("hotkey")
		return 0
	case wmCommand:
		switch wParam {
		case menuSettings:
			go a.openSettings()
		case menuSwitch:
			go a.switchToOtherPC("tray menu")
		case menuPause:
			a.mu.Lock()
			a.paused = !a.paused
			paused := a.paused
			a.mu.Unlock()
			if paused {
				a.balloon("AnsFlow", "PC switching paused")
			} else {
				a.balloon("AnsFlow", "PC switching on")
			}
		case menuLog:
			openBrowser(filepath.Join(appDir(), "ansflow.log"))
		case menuExit:
			logf("exit from tray")
			os.Exit(42)
		}
		return 0
	case wmDestroy:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}

func (a *app) showTrayMenu() {
	menu, _, _ := pCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer pDestroyMenu.Call(menu)
	devs := a.devices.snapshot()
	status := "Mouse/keyboard: on the other PC"
	if (devs["mouse"] != nil && devs["mouse"].Present) || (devs["keyboard"] != nil && devs["keyboard"].Present) {
		status = "Mouse/keyboard: on this PC"
	}
	if peer := a.peer.chosenPeer(); peer != nil {
		status += " · Other: " + peer.Name
	} else {
		status += " - other PC not found"
	}
	appendMenu := func(flags uintptr, id uintptr, text string) {
		pAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(u16(text))))
	}
	appendMenu(0x0002, 0, status) // MF_GRAYED
	appendMenu(0x0800, 0, "")     // MF_SEPARATOR
	appendMenu(0, menuSettings, "Open settings")
	appendMenu(0, menuSwitch, "Switch to other PC")
	pauseText := "Pause switching"
	if a.isPaused() {
		pauseText = "Resume switching"
	}
	appendMenu(0, menuPause, pauseText)
	appendMenu(0, menuLog, "Open log")
	appendMenu(0x0800, 0, "")
	appendMenu(0, menuExit, "Exit")
	x, y := cursorPos()
	pSetForegroundWindow.Call(a.hwnd)
	pTrackPopupMenu.Call(menu, 0x0002, uintptr(x), uintptr(y), 0, a.hwnd, 0) // TPM_RIGHTBUTTON
}

// ---- Low-level hooks for standard buttons / keys ----

type msllHook struct {
	Pt          point
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}
type kbdllHook struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

var (
	mouseHook uintptr
	kbdHook   uintptr
)

func installHooks(a *app) {
	hInstance, _, _ := pGetModuleHandleW.Call(0)
	mouseHook, _, _ = pSetWindowsHookExW.Call(14, // WH_MOUSE_LL
		syscall.NewCallback(mouseHookProc), hInstance, 0)
	kbdHook, _, _ = pSetWindowsHookExW.Call(13, // WH_KEYBOARD_LL
		syscall.NewCallback(kbdHookProc), hInstance, 0)
	logf("hooks installed mouse=%v keyboard=%v", mouseHook != 0, kbdHook != 0)
}

func mouseHookProc(code int32, wParam uintptr, lParam uintptr) uintptr {
	if code >= 0 && globalApp != nil {
		hs := (*msllHook)(unsafe.Pointer(lParam))
		if hs.Flags&0x01 == 0 { // not injected
			control := ""
			isDown := true
			switch wParam {
			case 0x020B, 0x020C, 0x020D: // WM_XBUTTONDOWN/UP/DBLCLK
				isDown = wParam == 0x020B
				if hs.MouseData>>16 == 1 {
					control = "mouse:back"
				} else if hs.MouseData>>16 == 2 {
					control = "mouse:forward"
				}
			case 0x0207, 0x0208, 0x0209: // WM_MBUTTONDOWN/UP/DBLCLK
				isDown = wParam == 0x0207
				control = "mouse:middle"
			case 0x020E: // WM_MOUSEHWHEEL (thumb wheel)
				if int16(hs.MouseData>>16) > 0 {
					control = "mouse:thumb-right"
				} else {
					control = "mouse:thumb-left"
				}
			}
			if control != "" && globalApp.settings.suppressMouseControl(control) {
				// Suppress BOTH down and up in every app: browsers act
				// on XBUTTONUP, Notepad++ switches tab on XButton.
				// Keep the hook proc fast (no foregroundExe/log IO):
				// resolve assignment + execute in a goroutine.
				if isDown {
					go func(control string) {
						exe := foregroundExe()
						assign, ok := globalApp.settings.assignmentFor(control, exe)
						if !ok {
							logf("mouse hook: %s suppressed in %s but no assignment resolved", control, exe)
							return
						}
						logf("mouse hook: %s action=%s suppressed native in %s", control, assign.Action, exe)
						globalApp.executeControlFrom(control, assign, "mouse")
					}(control)
				}
				return 1 // suppress native action
			}
		}
	}
	r, _, _ := pCallNextHookEx.Call(mouseHook, uintptr(code), wParam, lParam)
	return r
}

var vkControlNames = map[uint32]string{
	0xAF: "key:VOLUME_UP", 0xAE: "key:VOLUME_DOWN", 0xAD: "key:MUTE",
	0xB3: "key:PLAY_PAUSE", 0xB0: "key:NEXT_TRACK", 0xB1: "key:PREV_TRACK",
	0xB7: "key:CALCULATOR", 0x2C: "key:PRINT_SCREEN",
}

var (
	keyHeld   = map[uint32]bool{}
	lastVKLog = map[uint32]time.Time{}
	keyHeldMu sync.Mutex
)

// controlForVK maps a virtual-key code to an AnsFlow control id ("" if none).
func controlForVK(vk uint32) string {
	if c := vkControlNames[vk]; c != "" {
		return c
	}
	if vk >= 0x70 && vk <= 0x7B {
		return fmt.Sprintf("key:F%d", vk-0x70+1)
	}
	return ""
}

// fnFallbackControl maps MX Keys Fn-row F10/F11/F12 to media controls.
func fnFallbackControl(vk uint32) string {
	switch vk {
	case 0x79:
		return "key:MUTE"
	case 0x7A:
		return "key:VOLUME_DOWN"
	case 0x7B:
		return "key:VOLUME_UP"
	}
	return ""
}

func kbdHookProc(code int32, wParam uintptr, lParam uintptr) uintptr {
	if code >= 0 && globalApp != nil {
		hs := (*kbdllHook)(unsafe.Pointer(lParam))
		if hs.Flags&0x10 == 0 { // not injected
			if wParam == 0x0101 || wParam == 0x0105 { // key up
				keyHeldMu.Lock()
				delete(keyHeld, hs.VkCode)
				keyHeldMu.Unlock()
				// Suppress the up event too when the key is assigned,
				// so no native action fires on release.
				if control := controlForVK(hs.VkCode); control != "" {
					if _, ok := globalApp.settings.assignmentFor(control, foregroundExe()); ok {
						return 1
					}
					if fb := fnFallbackControl(hs.VkCode); fb != "" {
						if _, ok := globalApp.settings.assignmentFor(fb, foregroundExe()); ok {
							return 1
						}
					}
				}
			}
			if wParam == 0x0100 || wParam == 0x0104 { // key down
				// Win+V is not intercepted: Windows clipboard opens normally.
				control := controlForVK(hs.VkCode)
				// Fn-lock fallback: MX Keys volume keys may arrive as
				// F11/F12. If that F key has no own assignment but the
				// volume key does, treat it as the volume key.
				if hs.VkCode == 0x79 || hs.VkCode == 0x7A || hs.VkCode == 0x7B {
					// F10=Mute, F11=Volume down, F12=Volume up (MX Keys Fn row)
					vol := "key:MUTE"
					if hs.VkCode == 0x7A {
						vol = "key:VOLUME_DOWN"
					} else if hs.VkCode == 0x7B {
						vol = "key:VOLUME_UP"
					}
					if _, own := globalApp.settings.assignmentFor(control, foregroundExe()); !own {
						_, hasVol := globalApp.settings.assignmentFor(vol, foregroundExe())
						if !hasVol {
							// assignment may be on the raw hid:00e7 id
							_, hasVol = globalApp.settings.assignmentFor(fmt.Sprintf("hid:%04x", keyboardMediaCIDs[vol]), foregroundExe())
						}
						if hasVol {
							control = vol
						}
					}
				}
				if control != "" {
					assign, ok := globalApp.settings.assignmentFor(control, foregroundExe())
					if !ok {
						if cid, isMedia := keyboardMediaCIDs[control]; isMedia {
							assign, ok = globalApp.settings.assignmentFor(fmt.Sprintf("hid:%04x", cid), foregroundExe())
						}
					}
					if !ok && (mediaControls[control] || fnFallbackControl(hs.VkCode) != "") {
						logf("key hook: vk=0x%02X control=%s no assignment", hs.VkCode, control)
					}
					if ok {
						// debounce auto-repeat: one action per physical press
						keyHeldMu.Lock()
						held := keyHeld[hs.VkCode]
						keyHeld[hs.VkCode] = true
						keyHeldMu.Unlock()
						if !held {
							if mediaControls[control] || fnFallbackControl(hs.VkCode) != "" {
								logf("key hook: vk=0x%02X control=%s action=%s", hs.VkCode, control, assign.Action)
							} else if time.Since(lastVKLog[hs.VkCode]) > 5*time.Second {
								lastVKLog[hs.VkCode] = time.Now()
								logf("key hook: vk=0x%02X control=%s action=%s", hs.VkCode, control, assign.Action)
							}
							go globalApp.executeControlFrom(control, assign, "hook")
						}
						return 1
					}
				}
			}
		}
	}
	r, _, _ := pCallNextHookEx.Call(kbdHook, uintptr(code), wParam, lParam)
	return r
}
