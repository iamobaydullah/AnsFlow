package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const version = "0.3.4"

type Assignment struct {
	Action   string `json:"action"`
	Shortcut string `json:"shortcut,omitempty"`
}

type Settings struct {
	PCName               string                           `json:"pcName"`
	Side                 string                           `json:"side"` // left | right (this PC)
	PairCode             string                           `json:"pairCode,omitempty"`
	PeerID               string                           `json:"peerId,omitempty"`
	DeviceID             string                           `json:"deviceId"`
	MouseChannelThis     int                              `json:"mouseChannelThis"`    // 1-3, 0=auto-learn
	KeyboardChannelThis  int                              `json:"keyboardChannelThis"` // 1-3, 0=auto-learn
	MouseChannelOther    int                              `json:"mouseChannelOther"`   // 1-3, 0=auto
	KeyboardChannelOther int                              `json:"keyboardChannelOther"`
	EdgeSwitch           bool                             `json:"edgeSwitch"`
	EdgeDwellMs          int                              `json:"edgeDwellMs"`
	BatteryLowPercent    int                              `json:"batteryLowPercent"`
	NotifyArrival        bool                             `json:"notifyArrival"`
	NotifyBattery        bool                             `json:"notifyBattery"`
	NotifySwitchFailed   bool                             `json:"notifySwitchFailed"`
	MouseDPI             int                              `json:"mouseDpi,omitempty"`
	UIToken              string                           `json:"uiToken,omitempty"`
	V013Migrated         bool                             `json:"v013Migrated,omitempty"`
	Assignments          map[string]Assignment            `json:"assignments"`
	Profiles             map[string]map[string]Assignment `json:"profiles"` // exe name -> control -> assignment
}

func defaultSettings() Settings {
	host, _ := os.Hostname()
	if host == "" {
		host = "My PC"
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return Settings{
		PCName:            host,
		Side:              "left",
		DeviceID:          hex.EncodeToString(b),
		EdgeSwitch:        true,
		EdgeDwellMs:       150,
		BatteryLowPercent: 20,
		NotifyArrival:     true, NotifyBattery: true, NotifySwitchFailed: true,
		V013Migrated: true,
		Assignments:  fixedDefaults(),
		Profiles:     map[string]map[string]Assignment{},
	}
}

// fixedDefaults are the button assignments the user fixed on 2027-01-01.
func fixedDefaults() map[string]Assignment {
	return map[string]Assignment{
		"mouse:forward": {Action: "copy"},
		"mouse:back":    {Action: "paste"},
		"hid:00c4":      {Action: "close-tab"},
		"hid:01a0":      {Action: "windows-clipboard"},
	}
}

type settingsStore struct {
	mu sync.RWMutex
	s  Settings
}

func settingsPath() string { return filepath.Join(appDir(), "settings.json") }

func loadSettings() *settingsStore {
	st := &settingsStore{s: defaultSettings()}
	data, err := os.ReadFile(settingsPath())
	if err == nil {
		var loaded Settings
		if json.Unmarshal(data, &loaded) == nil {
			st.s = loaded
		} else {
			logf("settings parse failed, using defaults")
		}
	}
	if st.s.Assignments == nil {
		st.s.Assignments = map[string]Assignment{}
	}
	if st.s.Profiles == nil {
		st.s.Profiles = map[string]map[string]Assignment{}
	}
	if st.s.Side != "left" && st.s.Side != "right" {
		st.s.Side = "left"
	}
	if st.s.EdgeDwellMs <= 0 {
		st.s.EdgeDwellMs = 150
	}
	if st.s.BatteryLowPercent <= 0 || st.s.BatteryLowPercent > 90 {
		st.s.BatteryLowPercent = 20
	}
	if st.s.DeviceID == "" {
		st.s.DeviceID = defaultSettings().DeviceID
	}
	if !st.s.V013Migrated {
		// v0.1.3 one-time migration: notification toggles default on, and the
		// fixed button defaults the user named. Other assignments preserved.
		st.s.NotifyArrival = true
		st.s.NotifyBattery = true
		st.s.NotifySwitchFailed = true
		for id, a := range fixedDefaults() {
			st.s.Assignments[id] = a
		}
		st.s.V013Migrated = true
		logf("settings: v0.1.3 migration applied (fixed defaults + notify toggles)")
	}
	if n := migrateRemovedClipboardActions(&st.s); n > 0 {
		logf("settings: v0.3.0 migration, %d clipboard assignment(s) reset to Default", n)
	}
	st.saveLocked()
	return st
}

// migrateRemovedClipboardActions (v0.3.0): the AnsFlow clipboard and
// Paste latest/2nd/3rd actions are removed (user decision 2027-01-01).
// Assignments pointing at them go back to Default so e.g. Volume
// up/down/mute do their native job again. The one exception is the
// Back button's fixed Paste, which becomes plain Paste (Ctrl+V).
// Returns how many assignments changed.
func migrateRemovedClipboardActions(s *Settings) int {
	changed := 0
	fix := func(m map[string]Assignment) {
		for control, a := range m {
			switch a.Action {
			case "paste1", "paste2", "paste3", "ansflow-clipboard":
				if control == "mouse:back" && a.Action == "paste1" {
					m[control] = Assignment{Action: "paste"}
				} else {
					delete(m, control)
				}
				changed++
			}
		}
	}
	fix(s.Assignments)
	for _, prof := range s.Profiles {
		fix(prof)
	}
	return changed
}

func (st *settingsStore) get() Settings {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.s
}

func (st *settingsStore) update(fn func(*Settings)) Settings {
	st.mu.Lock()
	defer st.mu.Unlock()
	fn(&st.s)
	st.saveLocked()
	return st.s
}

func (st *settingsStore) saveLocked() {
	data, err := json.MarshalIndent(st.s, "", "  ")
	if err != nil {
		return
	}
	tmp := settingsPath() + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, settingsPath())
	}
}

// exportJSON is the offline backup: no pair code, no device id.
func (st *settingsStore) exportJSON() []byte {
	s := st.get()
	s.PairCode = ""
	s.PeerID = ""
	s.DeviceID = ""
	s.UIToken = ""
	data, _ := json.MarshalIndent(s, "", "  ")
	return data
}

func (st *settingsStore) importJSON(data []byte) error {
	var in Settings
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	st.update(func(s *Settings) {
		keepCode, keepPeer, keepID, keepTok := s.PairCode, s.PeerID, s.DeviceID, s.UIToken
		*s = in
		s.PairCode, s.PeerID, s.DeviceID, s.UIToken = keepCode, keepPeer, keepID, keepTok
		s.V013Migrated = true
		if s.Assignments == nil {
			s.Assignments = map[string]Assignment{}
		}
		if s.Profiles == nil {
			s.Profiles = map[string]map[string]Assignment{}
		}
		if s.Side != "left" && s.Side != "right" {
			s.Side = "left"
		}
		if s.EdgeDwellMs <= 0 {
			s.EdgeDwellMs = 150
		}
		if s.BatteryLowPercent <= 0 || s.BatteryLowPercent > 90 {
			s.BatteryLowPercent = 20
		}
		migrateRemovedClipboardActions(s)
	})
	return nil
}

// assignmentFor resolves per-app profile first, then global.
func (st *settingsStore) assignmentFor(control, exe string) (Assignment, bool) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if exe != "" {
		if prof, ok := st.s.Profiles[strings.ToLower(exe)]; ok {
			if a, ok := prof[control]; ok && a.Action != "" && a.Action != "default" {
				return a, true
			}
		}
	}
	a, ok := st.s.Assignments[control]
	if !ok || a.Action == "" || a.Action == "default" {
		return Assignment{}, false
	}
	return a, true
}

type ActionDef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

var actionCatalog = []ActionDef{
	{"default", "Default (no change)", "Recommended"},
	{"volume-up", "Volume up", "Recommended"},
	{"keyboard-shortcut", "Keyboard shortcut…", "Recommended"},
	{"windows-clipboard", "Windows clipboard (Win+V)", "Clipboard"},
	{"paste", "Paste (Ctrl+V)", "Clipboard"},
	{"close-tab", "Close tab (Ctrl+W)", "Computer Functions"},
	{"copy", "Copy (Ctrl+C)", "Clipboard"},
	{"cut", "Cut (Ctrl+X)", "Clipboard"},
	{"undo", "Undo (Ctrl+Z)", "Clipboard"},
	{"redo", "Redo (Ctrl+Y)", "Clipboard"},
	{"back", "Back", "Mouse Functions"},
	{"forward", "Forward", "Mouse Functions"},
	{"middle-click", "Middle click", "Mouse Functions"},
	{"scroll-up", "Scroll up", "Mouse Functions"},
	{"scroll-down", "Scroll down", "Mouse Functions"},
	{"hscroll-left", "Scroll left", "Mouse Functions"},
	{"hscroll-right", "Scroll right", "Mouse Functions"},
	{"volume-down", "Volume down", "Keyboard Functions"},
	{"mute", "Mute", "Keyboard Functions"},
	{"play-pause", "Play / Pause", "Keyboard Functions"},
	{"next-track", "Next track", "Keyboard Functions"},
	{"prev-track", "Previous track", "Keyboard Functions"},
	{"calculator", "Calculator", "Keyboard Functions"},
	{"screenshot", "Screenshot (Win+Shift+S)", "Computer Functions"},
	{"task-view", "Task View (Win+Tab)", "Computer Functions"},
	{"desktop-left", "Desktop left (Ctrl+Win+Left)", "Computer Functions"},
	{"desktop-right", "Desktop right (Ctrl+Win+Right)", "Computer Functions"},
	{"show-desktop", "Show desktop (Win+D)", "Computer Functions"},
	{"lock-pc", "Lock PC (Win+L)", "Computer Functions"},
	{"switch-pc", "Switch to other PC", "Computer Functions"},
	{"zoom-in", "Zoom in (Ctrl++)", "Computer Functions"},
	{"zoom-out", "Zoom out (Ctrl+-)", "Computer Functions"},
	{"none", "Do nothing", "Computer Functions"},
}

type ControlDef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"` // Mouse | Keyboard
}

func staticControls() []ControlDef {
	c := []ControlDef{
		{"mouse:back", "Back button", "Mouse"},
		{"mouse:forward", "Forward button", "Mouse"},
		{"mouse:middle", "Middle button (wheel click)", "Mouse"},
		{"mouse:thumb-left", "Thumb wheel left", "Mouse"},
		{"mouse:thumb-right", "Thumb wheel right", "Mouse"},
		{"hid:00c3", "Gesture button", "Mouse"},
		{"hid:00c4", "Wheel mode-shift button", "Mouse"},
		{"hid:01a0", "Haptic panel (Actions Ring button)", "Mouse"},
	}
	for i := 1; i <= 12; i++ {
		c = append(c, ControlDef{"key:F" + itoa(i), "F" + itoa(i) + " key", "Keyboard"})
	}
	c = append(c,
		ControlDef{"key:VOLUME_UP", "Volume up key", "Keyboard"},
		ControlDef{"key:VOLUME_DOWN", "Volume down key", "Keyboard"},
		ControlDef{"key:MUTE", "Mute key", "Keyboard"},
		ControlDef{"key:PLAY_PAUSE", "Play/Pause key", "Keyboard"},
		ControlDef{"key:NEXT_TRACK", "Next track key", "Keyboard"},
		ControlDef{"key:PREV_TRACK", "Previous track key", "Keyboard"},
		ControlDef{"key:CALCULATOR", "Calculator key", "Keyboard"},
		ControlDef{"key:PRINT_SCREEN", "Print Screen key", "Keyboard"},
	)
	return c
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}

// suppressMouseControl reports whether a mouse control is assigned
// non-Default globally or in any per-app profile. The mouse hook uses
// this (no foregroundExe/OpenProcess in the hook proc: slow hook procs
// hit LowLevelHooksTimeout and Windows lets the native XButton through,
// e.g. Notepad++ tab switch on Back=paste).
func (st *settingsStore) suppressMouseControl(control string) bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if a, ok := st.s.Assignments[control]; ok && a.Action != "" && a.Action != "default" {
		return true
	}
	for _, prof := range st.s.Profiles {
		if a, ok := prof[control]; ok && a.Action != "" && a.Action != "default" {
			return true
		}
	}
	return false
}
