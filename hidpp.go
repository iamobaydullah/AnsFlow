package main

// Logitech HID++ 2.0 over Bolt (046D:C548) and Unifying (046D:C52B) receivers.
// Vendor collections: usage page 0xFF00, usage 1 = short reports (0x10, 7 bytes),
// usage 2 = long reports (0x11, 20 bytes). Devices addressed by index 1-6.

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	setupapi = syscall.NewLazyDLL("setupapi.dll")
	hidDLL   = syscall.NewLazyDLL("hid.dll")

	pSetupDiGetClassDevsW        = proc(setupapi, "SetupDiGetClassDevsW")
	pSetupDiEnumDeviceInterfaces = proc(setupapi, "SetupDiEnumDeviceInterfaces")
	pSetupDiGetDetailW           = proc(setupapi, "SetupDiGetDeviceInterfaceDetailW")
	pSetupDiDestroy              = proc(setupapi, "SetupDiDestroyDeviceInfoList")
	pHidDGetAttributes           = proc(hidDLL, "HidD_GetAttributes")
	pHidDGetPreparsed            = proc(hidDLL, "HidD_GetPreparsedData")
	pHidDFreePreparsed           = proc(hidDLL, "HidD_FreePreparsedData")
	pHidPGetCaps                 = proc(hidDLL, "HidP_GetCaps")
	pCreateFileW                 = proc(kernel32, "CreateFileW")
	pReadFile                    = proc(kernel32, "ReadFile")
	pWriteFile                   = proc(kernel32, "WriteFile")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var hidGuid = guid{0x4D1E55B2, 0xF16F, 0x11CF, [8]byte{0x88, 0xCB, 0x00, 0x11, 0x11, 0x00, 0x00, 0x30}}

type devIfaceData struct {
	CbSize             uint32
	InterfaceClassGuid guid
	Flags              uint32
	Reserved           uintptr
}

type hidInterface struct {
	Path      string
	VendorID  uint16
	ProductID uint16
	UsagePage uint16
	Usage     uint16
	InputLen  int
	OutputLen int
}

func enumerateHID() []hidInterface {
	set, _, _ := pSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(&hidGuid)), 0, 0, 0x12) // PRESENT|DEVICEINTERFACE
	if set == 0 || set == ^uintptr(0) {
		return nil
	}
	defer pSetupDiDestroy.Call(set)
	var out []hidInterface
	for i := 0; ; i++ {
		var data devIfaceData
		data.CbSize = uint32(unsafe.Sizeof(data))
		r, _, _ := pSetupDiEnumDeviceInterfaces.Call(set, 0,
			uintptr(unsafe.Pointer(&hidGuid)), uintptr(i), uintptr(unsafe.Pointer(&data)))
		if r == 0 {
			break
		}
		buf := make([]byte, 2048)
		*(*uint32)(unsafe.Pointer(&buf[0])) = 8 // detail cbSize (x64)
		var required uint32
		r, _, _ = pSetupDiGetDetailW.Call(set, uintptr(unsafe.Pointer(&data)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
			uintptr(unsafe.Pointer(&required)), 0)
		if r == 0 {
			continue
		}
		pathU := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[4])), 512)
		n := 0
		for n < len(pathU) && pathU[n] != 0 {
			n++
		}
		path := syscall.UTF16ToString(pathU[:n])
		iface, ok := probeInterface(path)
		if ok {
			out = append(out, iface)
		}
	}
	return out
}

func openHID(path string) uintptr {
	h, _, _ := pCreateFileW.Call(
		uintptr(unsafe.Pointer(u16(path))),
		0xC0000000, // GENERIC_READ|GENERIC_WRITE
		0x00000003, // FILE_SHARE_READ|WRITE
		0, 3, 0, 0) // OPEN_EXISTING
	if h == ^uintptr(0) {
		return 0
	}
	return h
}

func probeInterface(path string) (hidInterface, bool) {
	h := openHID(path)
	if h == 0 {
		return hidInterface{}, false
	}
	defer pCloseHandle.Call(h)
	var attr struct {
		Size      uint32
		VendorID  uint16
		ProductID uint16
		Version   uint16
	}
	attr.Size = uint32(unsafe.Sizeof(attr))
	r, _, _ := pHidDGetAttributes.Call(h, uintptr(unsafe.Pointer(&attr)))
	if r == 0 || attr.VendorID != 0x046D {
		return hidInterface{}, false
	}
	var preparsed uintptr
	r, _, _ = pHidDGetPreparsed.Call(h, uintptr(unsafe.Pointer(&preparsed)))
	if r == 0 {
		return hidInterface{}, false
	}
	defer pHidDFreePreparsed.Call(preparsed)
	caps := make([]byte, 128)
	r, _, _ = pHidPGetCaps.Call(preparsed, uintptr(unsafe.Pointer(&caps[0])))
	if r != 0x00110000 { // HIDP_STATUS_SUCCESS
		return hidInterface{}, false
	}
	rd16 := func(off int) uint16 { return *(*uint16)(unsafe.Pointer(&caps[off])) }
	return hidInterface{
		Path: path, VendorID: attr.VendorID, ProductID: attr.ProductID,
		Usage: rd16(0), UsagePage: rd16(2),
		InputLen: int(rd16(4)), OutputLen: int(rd16(6)),
	}, true
}

// ---- Receiver ----

const swID = 0x0A

type receiver struct {
	kind       string // bolt | unifying
	shortPath  string
	longPath   string
	shortRead  uintptr
	shortWrite uintptr
	longRead   uintptr
	longWrite  uintptr
	mu         sync.Mutex // serializes requests
	pendingMu  sync.Mutex
	pending    map[string]chan []byte
	onEvent    func(recv *receiver, pkt []byte)
	closed     bool
}

func (r *receiver) open() bool {
	if r.longPath != "" {
		r.longRead = openHID(r.longPath)
		r.longWrite = openHID(r.longPath)
	}
	if r.shortPath != "" {
		r.shortRead = openHID(r.shortPath)
		r.shortWrite = openHID(r.shortPath)
	}
	if r.longWrite == 0 && r.shortWrite == 0 {
		return false
	}
	if r.longRead != 0 {
		go r.readLoop(r.longRead, 20)
	}
	if r.shortRead != 0 {
		go r.readLoop(r.shortRead, 7)
	}
	return true
}

func (r *receiver) readLoop(h uintptr, size int) {
	buf := make([]byte, 64)
	for {
		var read uint32
		ok, _, _ := pReadFile.Call(h, uintptr(unsafe.Pointer(&buf[0])),
			uintptr(size), uintptr(unsafe.Pointer(&read)), 0)
		if ok == 0 || read == 0 {
			if !r.closed {
				logf("hidpp: %s receiver read ended", r.kind)
			}
			return
		}
		pkt := make([]byte, read)
		copy(pkt, buf[:read])
		r.dispatch(pkt)
	}
}

func pktKey(dev, feat, fnSw byte) string { return fmt.Sprintf("%d/%d/%d", dev, feat, fnSw) }

func (r *receiver) dispatch(pkt []byte) {
	if len(pkt) < 4 {
		return
	}
	// HID++ 2.0 error: [report, dev, 0xFF, featIdx, fnSw, errCode]
	// HID++ 1.0 error: [0x10, dev, 0x8F, sub, addr, errCode]
	if pkt[2] == 0xFF && len(pkt) >= 6 {
		key := pktKey(pkt[1], pkt[3], pkt[4])
		r.deliver(key, pkt)
		return
	}
	if pkt[2] == 0x8F {
		// deliver to any pending for this device as error
		r.pendingMu.Lock()
		for k, ch := range r.pending {
			var dev int
			fmt.Sscanf(k, "%d/", &dev)
			if byte(dev) == pkt[1] {
				select {
				case ch <- pkt:
				default:
				}
			}
		}
		r.pendingMu.Unlock()
		return
	}
	key := pktKey(pkt[1], pkt[2], pkt[3])
	if r.deliver(key, pkt) {
		return
	}
	// unsolicited event
	if r.onEvent != nil {
		r.onEvent(r, pkt)
	}
}

func (r *receiver) deliver(key string, pkt []byte) bool {
	r.pendingMu.Lock()
	ch, ok := r.pending[key]
	r.pendingMu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- pkt:
	default:
	}
	return true
}

// request sends a HID++ 2.0 call and waits for the matching reply.
// Returns reply parameter bytes (from offset 4), or nil on error/timeout.
func (r *receiver) request(dev, featIdx, fn byte, params []byte, timeout time.Duration) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	fnSw := fn<<4 | swID
	key := pktKey(dev, featIdx, fnSw)
	ch := make(chan []byte, 1)
	r.pendingMu.Lock()
	if r.pending == nil {
		r.pending = map[string]chan []byte{}
	}
	r.pending[key] = ch
	r.pendingMu.Unlock()
	defer func() {
		r.pendingMu.Lock()
		delete(r.pending, key)
		r.pendingMu.Unlock()
	}()

	var pkt []byte
	var h uintptr
	if r.longWrite != 0 {
		pkt = make([]byte, 20)
		pkt[0] = 0x11
		h = r.longWrite
	} else {
		pkt = make([]byte, 7)
		pkt[0] = 0x10
		h = r.shortWrite
	}
	pkt[1] = dev
	pkt[2] = featIdx
	pkt[3] = fnSw
	copy(pkt[4:], params)
	var written uint32
	ok, _, _ := pWriteFile.Call(h, uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)), uintptr(unsafe.Pointer(&written)), 0)
	if ok == 0 {
		return nil
	}
	select {
	case resp := <-ch:
		if len(resp) >= 3 && (resp[2] == 0xFF || resp[2] == 0x8F) {
			return nil
		}
		if len(resp) > 4 {
			return resp[4:]
		}
		return []byte{}
	case <-time.After(timeout):
		return nil
	}
}

// sendOnly fires a call without waiting (host switch: device leaves).
func (r *receiver) sendOnly(dev, featIdx, fn byte, params []byte) {
	pkt := make([]byte, 20)
	pkt[0] = 0x11
	pkt[1] = dev
	pkt[2] = featIdx
	pkt[3] = fn<<4 | swID
	copy(pkt[4:], params)
	h := r.longWrite
	if h == 0 {
		pkt = pkt[:7]
		pkt[0] = 0x10
		h = r.shortWrite
	}
	if h == 0 {
		return
	}
	var written uint32
	pWriteFile.Call(h, uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)), uintptr(unsafe.Pointer(&written)), 0)
}

func (r *receiver) featureIndex(dev byte, featureID uint16) byte {
	return r.featureIndexTimeout(dev, featureID, 350*time.Millisecond)
}

func (r *receiver) featureIndexTimeout(dev byte, featureID uint16, timeout time.Duration) byte {
	// Root feature 0x0000, function 0 getFeature(featureId)
	resp := r.request(dev, 0, 0, []byte{byte(featureID >> 8), byte(featureID)}, timeout)
	if resp == nil || len(resp) < 1 {
		return 0
	}
	return resp[0]
}

// ---- Devices ----

type hidDevice struct {
	Kind        string // mouse | keyboard
	Receiver    string // bolt | unifying
	Index       byte
	Present     bool
	CurrentHost int // 0-based, -1 unknown
	HostCount   int
	Battery     int // percent, -1 unknown
	Charging    bool
	Controls    []ControlDef
	controlCIDs map[string]uint16 // control id -> CID
	featChange  byte
	featReprog  byte
	featBattery byte
	recv        *receiver
	pressed     map[uint16]bool
	missCount   int    // consecutive failed probes while Present (hysteresis)
	divertSig   string // last logged divert assignment signature
	controlsSig string // last logged divertable-controls signature
}

type deviceManager struct {
	app       *app
	mu        sync.Mutex
	receivers map[string]*receiver // kind -> receiver
	devices   map[string]*hidDevice
	scanCount int
}

func newDeviceManager(a *app) *deviceManager {
	return &deviceManager{app: a, receivers: map[string]*receiver{}, devices: map[string]*hidDevice{}}
}

func (dm *deviceManager) ensureReceivers() {
	ifaces := enumerateHID()
	found := map[string]*receiver{}
	for _, iface := range ifaces {
		if iface.UsagePage != 0xFF00 {
			continue
		}
		kind := ""
		if iface.ProductID == 0xC548 {
			kind = "bolt"
		} else if iface.ProductID == 0xC52B {
			kind = "unifying"
		} else {
			continue
		}
		rec := found[kind]
		if rec == nil {
			rec = &receiver{kind: kind, pending: map[string]chan []byte{}}
			found[kind] = rec
		}
		if iface.Usage == 1 {
			rec.shortPath = iface.Path
		} else if iface.Usage == 2 {
			rec.longPath = iface.Path
		}
	}
	dm.mu.Lock()
	defer dm.mu.Unlock()
	for kind, rec := range found {
		old := dm.receivers[kind]
		if old != nil && old.shortPath == rec.shortPath && old.longPath == rec.longPath &&
			(old.longWrite != 0 || old.shortWrite != 0) {
			continue
		}
		rec.onEvent = dm.onEvent
		if rec.open() {
			dm.receivers[kind] = rec
			logf("hidpp: %s receiver opened (short=%v long=%v)", kind, rec.shortWrite != 0, rec.longWrite != 0)
		}
	}
}

func (dm *deviceManager) run() {
	for {
		dm.ensureReceivers()
		dm.scan()
		// Re-apply diverts regularly: after a PC shift the device can come
		// back with diverts dropped, which left shortcuts dead for a while
		// and the Gesture button not working (2027-01-01).
		if dm.scanCount%10 == 0 {
			dm.applyAllDiverts()
		}
		time.Sleep(1 * time.Second)
	}
}

func (dm *deviceManager) scan() {
	dm.scanCount++
	dm.mu.Lock()
	recs := make([]*receiver, 0, len(dm.receivers))
	for _, r := range dm.receivers {
		recs = append(recs, r)
	}
	dm.mu.Unlock()

	var wg sync.WaitGroup
	for _, rec := range recs {
		wg.Add(1)
		go func(rec *receiver) {
			defer wg.Done()
			dm.scanReceiver(rec)
		}(rec)
	}
	wg.Wait()
	dm.app.onDevicesChanged()
}

func (dm *deviceManager) scanReceiver(rec *receiver) {
	kind := "keyboard"
	if rec.kind == "bolt" {
		kind = "mouse"
	}
	// Full index scan occasionally; otherwise only known index + 1.
	indexes := []byte{1, 2, 3, 4, 5, 6}
	dm.mu.Lock()
	known := dm.devices[kind]
	dm.mu.Unlock()
	if known != nil {
		// known index first so arrival after PC shift is detected fast
		indexes = append([]byte{known.Index}, indexes...)
		if known.Present && dm.scanCount%20 != 0 {
			indexes = []byte{known.Index}
		}
	}
	foundPresent := false
	seenIdx := map[byte]bool{}
	for _, idx := range indexes {
		if seenIdx[idx] {
			continue
		}
		seenIdx[idx] = true
		feat := rec.featureIndexTimeout(idx, 0x1814, 200*time.Millisecond) // changeHost
		if dm.scanCount <= 2 {
			logf("hidpp: probe %s index %d changeHost feature=%d", rec.kind, idx, feat)
		}
		if feat == 0 {
			continue
		}
		info := rec.request(idx, feat, 0, nil, 400*time.Millisecond) // getHostInfo
		if info == nil || len(info) < 2 {
			continue
		}
		foundPresent = true
		dm.mu.Lock()
		dev := dm.devices[kind]
		wasPresent := dev != nil && dev.Present && dev.Index == idx
		if dev == nil || dev.Index != idx {
			dev = &hidDevice{Kind: kind, Receiver: rec.kind, Index: idx,
				Battery: -1, CurrentHost: -1, controlCIDs: map[string]uint16{},
				pressed: map[uint16]bool{}}
			dm.devices[kind] = dev
		}
		dev.Present = true
		dev.missCount = 0
		dev.recv = rec
		dev.featChange = feat
		dev.HostCount = int(info[0])
		dev.CurrentHost = int(info[1])
		dm.mu.Unlock()

		if !wasPresent {
			logf("hidpp: %s present on %s index %d, host channel %d of %d",
				kind, rec.kind, idx, dev.CurrentHost+1, dev.HostCount)
			dm.app.learnChannel(kind, dev.CurrentHost+1)
			dm.setupDevice(dev)
		}
		break // one mouse / one keyboard per receiver in this setup
	}
	if !foundPresent {
		// Hysteresis: one failed probe is often a transient timeout
		// (user log showed present/no-longer flapping every few seconds,
		// re-running setup + divert re-apply each time). Only declare
		// the device gone after 3 consecutive failed scans (~3s+);
		// arrival stays instant on the first successful probe.
		dm.mu.Lock()
		if dev := dm.devices[kind]; dev != nil && dev.Present {
			dev.missCount++
			if dev.missCount >= 3 {
				dev.Present = false
				dev.missCount = 0
				logf("hidpp: %s no longer on this PC", kind)
			}
		}
		dm.mu.Unlock()
	}
}

// setupDevice enumerates controls, applies diverts, reads battery.
func (dm *deviceManager) setupDevice(dev *hidDevice) {
	rec := dev.recv
	dev.featReprog = rec.featureIndex(dev.Index, 0x1B04)
	if dev.featReprog != 0 {
		count := rec.request(dev.Index, dev.featReprog, 0, nil, 400*time.Millisecond)
		if count != nil && len(count) >= 1 {
			var controls []ControlDef
			cids := map[string]uint16{}
			group := "Mouse"
			if dev.Kind == "keyboard" {
				group = "Keyboard"
			}
			for i := 0; i < int(count[0]) && i < 40; i++ {
				info := rec.request(dev.Index, dev.featReprog, 1, []byte{byte(i)}, 400*time.Millisecond)
				if info == nil || len(info) < 5 {
					continue
				}
				cid := uint16(info[0])<<8 | uint16(info[1])
				flags := info[4]
				if flags&0x20 == 0 { // not divertable
					continue
				}
				id := fmt.Sprintf("hid:%04x", cid)
				if mediaControlForCID(cid) == "" {
					controls = append(controls, ControlDef{id, cidName(cid, dev.Kind), group})
				}
				cids[id] = cid
			}
			dm.mu.Lock()
			dev.Controls = controls
			dev.controlCIDs = cids
			dm.mu.Unlock()
			ids := make([]string, 0, len(cids))
			for id := range cids {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			sig := strings.Join(ids, ",")
			dm.mu.Lock()
			changed := dev.controlsSig != sig
			dev.controlsSig = sig
			dm.mu.Unlock()
			if changed {
				logf("hidpp: %s has %d divertable controls, cids=%v", dev.Kind, len(controls), cids)
			}
		}
	}
	// Always know the MX Master 4 special CIDs even if enumeration missed
	// them, so Gesture/mode-shift/haptic diverts still get applied.
	dm.mu.Lock()
	if dev.controlCIDs == nil {
		dev.controlCIDs = map[string]uint16{}
	}
	if dev.Kind == "mouse" {
		for id, cid := range map[string]uint16{"hid:00c3": 0x00C3, "hid:00c4": 0x00C4, "hid:01a0": 0x01A0} {
			if _, ok := dev.controlCIDs[id]; !ok {
				dev.controlCIDs[id] = cid
			}
		}
	}
	if dev.Kind == "keyboard" {
		for _, cid := range keyboardMediaCIDs {
			id := fmt.Sprintf("hid:%04x", cid)
			if _, ok := dev.controlCIDs[id]; !ok {
				dev.controlCIDs[id] = cid
			}
		}
	}
	dm.mu.Unlock()
	dm.applyDiverts(dev)
	dm.restoreDPI(dev)
	dm.readBattery(dev)
	// Device may still be settling after a channel switch; re-apply a
	// few times so shortcuts work immediately, not after a delay.
	go func() {
		for _, d := range []time.Duration{700 * time.Millisecond, 2 * time.Second, 5 * time.Second} {
			time.Sleep(d)
			dm.mu.Lock()
			present := dev.Present
			dm.mu.Unlock()
			if present {
				dm.applyDiverts(dev)
				dm.restoreDPI(dev)
			}
		}
	}()
}

// restoreDPI re-applies the saved mouse DPI (HID++ 0x2201 adjustable DPI)
// after arrival on this PC; mouse felt slow after shifting PCs.
func (dm *deviceManager) restoreDPI(dev *hidDevice) {
	if dev.Kind != "mouse" || !dev.Present {
		return
	}
	rec := dev.recv
	feat := rec.featureIndex(dev.Index, 0x2201)
	if feat == 0 {
		return
	}
	// fn1 getDpi(sensor 0) -> [sensor, dpiHi, dpiLo, ...]
	resp := rec.request(dev.Index, feat, 1, []byte{0}, 400*time.Millisecond)
	if resp == nil || len(resp) < 3 {
		return
	}
	current := int(resp[1])<<8 | int(resp[2])
	saved := dm.app.settings.get().MouseDPI
	if saved <= 0 {
		if current > 0 {
			dm.app.settings.update(func(s *Settings) { s.MouseDPI = current })
			logf("hidpp: mouse DPI learned %d", current)
		}
		return
	}
	if current != saved {
		// fn2 setDpi(sensor, dpiHi, dpiLo)
		rec.request(dev.Index, feat, 2, []byte{0, byte(saved >> 8), byte(saved)}, 400*time.Millisecond)
		logf("hidpp: mouse DPI restored %d -> %d", current, saved)
	}
}

// MX Keys media keys are HID++ reprog controls (0x1B04), divertable like
// mouse buttons. Their native consumer-control reports never reach the
// low-level keyboard hook as VK_VOLUME etc. on this setup, so an assigned
// key:VOLUME_UP etc. must divert the matching CID and translate the
// diverted event back to the key control. CIDs per OpenLogi/Solaar MX Keys.
var keyboardMediaCIDs = map[string]uint16{
	"key:PREV_TRACK":   0x00E4,
	"key:PLAY_PAUSE":   0x00E5,
	"key:NEXT_TRACK":   0x00E6,
	"key:MUTE":         0x00E7,
	"key:VOLUME_DOWN":  0x00E8,
	"key:VOLUME_UP":    0x00E9,
	"key:PRINT_SCREEN": 0x00BF,
}

func mediaControlForCID(cid uint16) string {
	for control, c := range keyboardMediaCIDs {
		if c == cid {
			return control
		}
	}
	return ""
}

func cidName(cid uint16, kind string) string {
	names := map[uint16]string{
		0x00C3: "Gesture button",
		0x00C4: "Wheel mode / SmartShift button",
		0x00ED: "DPI button",
		0x00FD: "Mode shift button",
		0x0053: "Back button (device)",
		0x00BD: "Back button (device)",
		0x00CE: "Back button (device)",
		0x00DB: "Back button (device)",
		0x0056: "Forward button (device)",
		0x00CF: "Forward button (device)",
		0x0050: "Middle button (device)",
		0x00D0: "Thumb button",
		0x01A0: "Haptic panel (Actions Ring button)",
		0x00E4: "Previous track key",
		0x00E5: "Play/Pause key",
		0x00E6: "Next track key",
		0x00E7: "Mute key",
		0x00E8: "Volume down key",
		0x00E9: "Volume up key",
		0x00BF: "Print Screen key",
		0x00C7: "Brightness down key",
		0x00C8: "Brightness up key",
		0x00E2: "Backlight down key",
		0x00E3: "Backlight up key",
	}
	if n, ok := names[cid]; ok {
		return n
	}
	if kind == "mouse" {
		return fmt.Sprintf("Mouse button 0x%04X (Haptic panel / extra)", cid)
	}
	return fmt.Sprintf("Keyboard key 0x%04X (extra)", cid)
}

// applyDiverts diverts exactly the HID controls the user assigned an action to.
func (dm *deviceManager) applyDiverts(dev *hidDevice) {
	if dev == nil || !dev.Present || dev.featReprog == 0 {
		return
	}
	s := dm.app.settings.get()
	assigned := map[string]bool{}
	for id, a := range s.Assignments {
		if a.Action != "" && a.Action != "default" {
			assigned[id] = true
		}
	}
	for _, prof := range s.Profiles {
		for id, a := range prof {
			if a.Action != "" && a.Action != "default" {
				assigned[id] = true
			}
		}
	}
	type divertEntry struct {
		id    string
		cid   uint16
		flags byte
	}
	var entries []divertEntry
	for id, cid := range dev.controlCIDs {
		isAssigned := assigned[id]
		if alias := mediaControlForCID(cid); alias != "" && assigned[alias] {
			isAssigned = true
		}
		flags := byte(0x02) // dvalid, divert off
		if isAssigned {
			flags = 0x03 // dvalid + divert on (native action suppressed)
		}
		entries = append(entries, divertEntry{id, cid, flags})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].id < entries[j].id })
	var sigParts []string
	for _, e := range entries {
		if e.flags == 0x03 {
			sigParts = append(sigParts, e.id)
		}
	}
	sig := strings.Join(sigParts, ",")
	// Periodic re-apply still sends the requests (diverts can drop after
	// a PC shift) but only logs when the assigned set changed or a
	// request failed — re-logging every re-apply spammed the log.
	logThis := dev.divertSig != sig
	dev.divertSig = sig
	for _, e := range entries {
		// remap = own CID clears any old remap (0,0 would keep it, which
		// could fire a second native action alongside the divert).
		resp := dev.recv.request(dev.Index, dev.featReprog, 3,
			[]byte{byte(e.cid >> 8), byte(e.cid), e.flags, byte(e.cid >> 8), byte(e.cid)}, 400*time.Millisecond)
		if e.flags == 0x03 && (logThis || resp == nil) {
			logf("hidpp: divert %s %s cid=0x%04x flags=0x%02x resp=%v", dev.Kind, e.id, e.cid, e.flags, resp != nil)
		}
	}
}

func (dm *deviceManager) applyAllDiverts() {
	dm.mu.Lock()
	devs := make([]*hidDevice, 0, len(dm.devices))
	for _, d := range dm.devices {
		devs = append(devs, d)
	}
	dm.mu.Unlock()
	for _, d := range devs {
		dm.applyDiverts(d)
	}
}

func (dm *deviceManager) readBattery(dev *hidDevice) {
	rec := dev.recv
	// Unified battery 0x1004: fn1 getStatus -> [percent, level, status]
	if dev.featBattery == 0 {
		dev.featBattery = rec.featureIndex(dev.Index, 0x1004)
	}
	if dev.featBattery != 0 {
		resp := rec.request(dev.Index, dev.featBattery, 1, nil, 500*time.Millisecond)
		if resp != nil && len(resp) >= 3 && resp[0] <= 100 {
			dm.mu.Lock()
			dev.Battery = int(resp[0])
			dev.Charging = resp[2] == 1 || resp[2] == 2
			dm.mu.Unlock()
			dm.app.checkBattery(dev)
			return
		}
	}
	// Battery level status 0x1000: fn0 -> [percent, nextPercent, status]
	feat := rec.featureIndex(dev.Index, 0x1000)
	if feat != 0 {
		resp := rec.request(dev.Index, feat, 0, nil, 500*time.Millisecond)
		if resp != nil && len(resp) >= 3 && resp[0] <= 100 {
			dm.mu.Lock()
			dev.Battery = int(resp[0])
			dev.Charging = resp[2] != 0
			dm.mu.Unlock()
			dm.app.checkBattery(dev)
		}
	}
}

func (dm *deviceManager) batteryLoop() {
	for {
		time.Sleep(5 * time.Minute)
		dm.mu.Lock()
		devs := make([]*hidDevice, 0)
		for _, d := range dm.devices {
			if d.Present {
				devs = append(devs, d)
			}
		}
		dm.mu.Unlock()
		for _, d := range devs {
			dm.readBattery(d)
		}
	}
}

// switchDevices tells mouse+keyboard to change Easy-Switch channel.
// mouseCh/keyboardCh are 1-based target channels.
func (dm *deviceManager) switchDevices(mouseCh, keyboardCh int) bool {
	dm.mu.Lock()
	mouse := dm.devices["mouse"]
	keyboard := dm.devices["keyboard"]
	dm.mu.Unlock()
	sent := false
	if mouse != nil && mouse.Present && mouse.featChange != 0 && mouseCh >= 1 {
		mouse.recv.sendOnly(mouse.Index, mouse.featChange, 1, []byte{byte(mouseCh - 1)})
		sent = true
		logf("hidpp: mouse -> channel %d", mouseCh)
	}
	if keyboard != nil && keyboard.Present && keyboard.featChange != 0 && keyboardCh >= 1 {
		keyboard.recv.sendOnly(keyboard.Index, keyboard.featChange, 1, []byte{byte(keyboardCh - 1)})
		sent = true
		logf("hidpp: keyboard -> channel %d", keyboardCh)
	}
	return sent
}

func (dm *deviceManager) onEvent(rec *receiver, pkt []byte) {
	if len(pkt) < 4 {
		return
	}
	dm.mu.Lock()
	var dev *hidDevice
	for _, d := range dm.devices {
		if d.recv == rec && d.Index == pkt[1] {
			dev = d
		}
	}
	dm.mu.Unlock()
	if dev == nil {
		return
	}
	// divertedButtonsEvent: reprog feature, function 0, up to 4 CIDs
	if dev.featReprog != 0 && pkt[2] == dev.featReprog && pkt[3]>>4 == 0 {
		now := map[uint16]bool{}
		for i := 4; i+1 < len(pkt) && i < 12; i += 2 {
			cid := uint16(pkt[i])<<8 | uint16(pkt[i+1])
			if cid != 0 {
				now[cid] = true
			}
		}
		dm.mu.Lock()
		prev := dev.pressed
		dev.pressed = now
		dm.mu.Unlock()
		for cid := range now {
			if !prev[cid] {
				controlID := fmt.Sprintf("hid:%04x", cid)
				if alias := mediaControlForCID(cid); alias != "" {
					controlID = alias
				}
				logf("hidpp: %s control %s (cid 0x%04x) pressed", dev.Kind, controlID, cid)
				go dm.app.handleControl(controlID)
			}
		}
		return
	}
	if dev.featReprog != 0 && pkt[2] == dev.featReprog {
		// Non-button reprog events (fn!=0, e.g. haptic panel
		// keepalive roughly every minute) are not presses;
		// logging them only spams the log (2027-01-02 log).
		return
	}
	// changeHost announcement (user pressed Easy-Switch): fn0 unsolicited
	if dev.featChange != 0 && pkt[2] == dev.featChange && pkt[3]>>4 == 0 {
		logf("hidpp: %s host change announced", dev.Kind)
	}
}

func (dm *deviceManager) snapshot() map[string]*hidDevice {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	out := map[string]*hidDevice{}
	for k, v := range dm.devices {
		cp := *v
		out[k] = &cp
	}
	return out
}

func (dm *deviceManager) allControls() []ControlDef {
	controls := staticControls()
	seen := map[string]bool{}
	for _, c := range controls {
		seen[c.ID] = true
	}
	dm.mu.Lock()
	defer dm.mu.Unlock()
	for _, kind := range []string{"mouse", "keyboard"} {
		if dev := dm.devices[kind]; dev != nil {
			for _, c := range dev.Controls {
				if !seen[c.ID] {
					controls = append(controls, c)
					seen[c.ID] = true
				}
			}
		}
	}
	return controls
}
