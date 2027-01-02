package main

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestParseShortcut(t *testing.T) {
	vks := parseShortcut("ctrl+shift+t")
	if len(vks) != 3 || vks[0] != 0x11 || vks[1] != 0x10 || vks[2] != 'T' {
		t.Fatalf("bad shortcut %v", vks)
	}
}

func TestEncryptRoundTrip(t *testing.T) {
	line, err := encryptMsg("482913", wireMsg{Type: "clipboard", Text: "hello AnsFlow"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := decryptMsg("482913", line)
	if err != nil || msg.Text != "hello AnsFlow" {
		t.Fatalf("decrypt failed %v %+v", err, msg)
	}
	if _, err := decryptMsg("wrong", line); err == nil {
		t.Fatal("wrong code decrypted")
	}
}

func TestOtherChannel(t *testing.T) {
	if otherChannel(1, 0) != 2 || otherChannel(2, 0) != 1 || otherChannel(1, 3) != 3 {
		t.Fatal("channel logic")
	}
}

func TestBackupExcludesSecrets(t *testing.T) {
	st := &settingsStore{s: defaultSettings()}
	st.s.PairCode = "secret123"
	st.s.Assignments["mouse:back"] = Assignment{Action: "paste"}
	out := string(st.exportJSON())
	if strings.Contains(out, "secret123") {
		t.Fatal("pair code in backup")
	}
	if !strings.Contains(out, "\"paste\"") {
		t.Fatal("assignment missing in backup")
	}
}

func TestVersionNewer(t *testing.T) {
	if !versionNewer("0.1.4", "0.1.3") || versionNewer("0.1.3", "0.1.3") || versionNewer("0.1.2", "0.1.3") || !versionNewer("v1.0.0", "0.9.9") {
		t.Fatal("version compare")
	}
}

func TestFixedDefaults(t *testing.T) {
	d := fixedDefaults()
	if d["mouse:forward"].Action != "copy" || d["mouse:back"].Action != "paste" ||
		d["hid:00c4"].Action != "close-tab" || d["hid:01a0"].Action != "windows-clipboard" {
		t.Fatalf("fixed defaults %v", d)
	}
}

func TestMediaCIDAlias(t *testing.T) {
	if mediaControlForCID(0x00E9) != "key:VOLUME_UP" || mediaControlForCID(0x00E8) != "key:VOLUME_DOWN" ||
		mediaControlForCID(0x00E5) != "key:PLAY_PAUSE" || mediaControlForCID(0x00C3) != "" {
		t.Fatal("media CID alias")
	}
	if controlForVK(0xAF) != "key:VOLUME_UP" || controlForVK(0x7B) != "key:F12" || controlForVK('A') != "" {
		t.Fatal("vk control map")
	}
}

func TestDedupeMediaPress(t *testing.T) {
	now := time.Now()
	if !shouldExecute("key:VOLUME_UP", "volume-up", now) {
		t.Fatal("first press must execute")
	}
	if shouldExecute("key:VOLUME_UP", "volume-up", now.Add(200*time.Millisecond)) {
		t.Fatal("duplicate within 700ms must be deduped")
	}
	if !shouldExecute("key:VOLUME_UP", "volume-up", now.Add(900*time.Millisecond)) {
		t.Fatal("press after window must execute")
	}
	// Path selection (v0.2.1 log): hook executes fast, HID event for the
	// same press ~2s later must be ignored; hook repeats always execute.
	base := now.Add(time.Hour)
	if !shouldExecuteFrom("key:VOLUME_UP", "volume-up", "hook", base) {
		t.Fatal("hook press must execute")
	}
	if shouldExecuteFrom("key:VOLUME_UP", "volume-up", "hid", base.Add(2*time.Second)) {
		t.Fatal("HID duplicate 2s after hook must be ignored")
	}
	if !shouldExecuteFrom("key:VOLUME_UP", "volume-up", "hook", base.Add(2100*time.Millisecond)) {
		t.Fatal("intentional hook repeat must execute")
	}
	if !shouldExecuteFrom("key:MUTE", "mute", "hid", base) {
		t.Fatal("HID-only Mute press must execute")
	}
	if !shouldExecute("mouse:back", "paste", now) || !shouldExecute("mouse:back", "paste", now) {
		t.Fatal("non-media controls are not deduped")
	}
	// Canonical ids: hid:00e8/hid:00e7 share dedupe slot with key: ids.
	if canonicalControl("hid:00e8") != "key:VOLUME_DOWN" || canonicalControl("hid:00e7") != "key:MUTE" ||
		canonicalControl("hid:00c3") != "hid:00c3" || canonicalControl("key:MUTE") != "key:MUTE" {
		t.Fatal("canonicalControl")
	}
	down := base.Add(2 * time.Hour)
	if !shouldExecuteFrom("key:VOLUME_DOWN", "volume-down", "hook", down) {
		t.Fatal("down hook must execute")
	}
	if shouldExecuteFrom("hid:00e8", "volume-down", "hid", down.Add(2*time.Second)) {
		t.Fatal("down HID duplicate (hid id) must be ignored")
	}
	if shouldExecuteFrom("key:VOLUME_DOWN", "volume-down", "hook", down.Add(200*time.Millisecond)) {
		t.Fatal("down hook bounce within 400ms must be ignored")
	}
	mute := base.Add(3 * time.Hour)
	if !shouldExecuteFrom("hid:00e7", "mute", "hid", mute) {
		t.Fatal("mute HID press must execute")
	}
	if shouldExecuteFrom("key:MUTE", "mute", "hid", mute.Add(200*time.Millisecond)) {
		t.Fatal("mute duplicate across id forms must be ignored")
	}
	if fnFallbackControl(0x79) != "key:MUTE" || fnFallbackControl(0x7A) != "key:VOLUME_DOWN" ||
		fnFallbackControl(0x7B) != "key:VOLUME_UP" || fnFallbackControl(0x41) != "" {
		t.Fatal("Fn fallback map")
	}
}

func TestEmbeddedIconData(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(iconPNG64)
	if err != nil || len(raw) < 100 || string(raw[1:4]) != "PNG" {
		t.Fatalf("embedded icon png bad: %v %d", err, len(raw))
	}
}

func TestMigrateRemovedClipboardActions(t *testing.T) {
	s := defaultSettings()
	s.Assignments["key:VOLUME_UP"] = Assignment{Action: "paste1"}
	s.Assignments["key:VOLUME_DOWN"] = Assignment{Action: "paste2"}
	s.Assignments["key:MUTE"] = Assignment{Action: "paste3"}
	s.Assignments["hid:00c3"] = Assignment{Action: "ansflow-clipboard"}
	s.Assignments["mouse:back"] = Assignment{Action: "paste1"} // fixed Paste -> plain Ctrl+V
	s.Assignments["mouse:forward"] = Assignment{Action: "copy"}
	s.Profiles["discord.exe"] = map[string]Assignment{
		"key:VOLUME_UP": {Action: "paste2"},
		"mouse:middle":  {Action: "middle-click"},
	}
	if n := migrateRemovedClipboardActions(&s); n != 6 {
		t.Fatalf("changed %d, want 6", n)
	}
	for _, c := range []string{"key:VOLUME_UP", "key:VOLUME_DOWN", "key:MUTE", "hid:00c3"} {
		if _, ok := s.Assignments[c]; ok {
			t.Fatalf("%s should be back to Default: %+v", c, s.Assignments[c])
		}
	}
	if s.Assignments["mouse:back"].Action != "paste" || s.Assignments["mouse:forward"].Action != "copy" {
		t.Fatalf("copy/paste defaults lost: %+v", s.Assignments)
	}
	if _, ok := s.Profiles["discord.exe"]["key:VOLUME_UP"]; ok {
		t.Fatal("profile clipboard assignment should be removed")
	}
	if s.Profiles["discord.exe"]["mouse:middle"].Action != "middle-click" {
		t.Fatal("unrelated profile assignment changed")
	}
	if n := migrateRemovedClipboardActions(&s); n != 0 {
		t.Fatalf("migration not idempotent: %d", n)
	}
	// Catalog must not offer the removed actions.
	for _, a := range actionCatalog {
		switch a.ID {
		case "paste1", "paste2", "paste3", "ansflow-clipboard":
			t.Fatalf("removed action %s still in catalog", a.ID)
		}
	}
}

func TestShortcutForActionDispatch(t *testing.T) {
	want := map[string][]uint16{
		"paste":             {0x11, 'V'},
		"copy":              {0x11, 'C'},
		"close-tab":         {0x11, 'W'},
		"windows-clipboard": {0x5B, 'V'},
		"cut":               {0x11, 'X'},
		"undo":              {0x11, 'Z'},
		"redo":              {0x11, 'Y'},
	}
	for action, vks := range want {
		got := shortcutForAction(action)
		if len(got) != len(vks) {
			t.Fatalf("%s: got %v want %v", action, got, vks)
		}
		for i := range vks {
			if got[i] != vks[i] {
				t.Fatalf("%s: got %v want %v", action, got, vks)
			}
		}
	}
	// Every catalog action must be dispatchable: shortcut, or a
	// known non-shortcut case in executeAction.
	nonShortcut := map[string]bool{
		"default": true, "keyboard-shortcut": true, "volume-up": true,
		"volume-down": true, "mute": true, "play-pause": true,
		"next-track": true, "prev-track": true, "calculator": true,
		"back": true, "forward": true, "middle-click": true,
		"scroll-up": true, "scroll-down": true, "hscroll-left": true,
		"hscroll-right": true, "switch-pc": true, "none": true,
	}
	for _, def := range actionCatalog {
		if shortcutForAction(def.ID) == nil && !nonShortcut[def.ID] {
			t.Fatalf("catalog action %q has no dispatch path", def.ID)
		}
	}
}

func TestEdgeGuardArrivalCooldown(t *testing.T) {
	now := time.Now()
	var g edgeGuard
	// Fresh guard: armed.
	if ok, _ := g.observe(now, 0); !ok {
		t.Fatal("fresh guard should allow edge switch")
	}
	g.onArrival(now)
	// Cursor still at edge inset: blocked during and after cooldown.
	if ok, _ := g.observe(now.Add(500*time.Millisecond), arrivalInset); ok {
		t.Fatal("blocked during cooldown at edge")
	}
	if ok, _ := g.observe(now.Add(2*time.Second), arrivalInset); ok {
		t.Fatal("blocked after cooldown until cursor leaves edge")
	}
	// Cursor leaves edge but cooldown still running: blocked, then re-arms.
	g.onArrival(now)
	if ok, _ := g.observe(now.Add(500*time.Millisecond), edgeLeaveDistance+50); ok {
		t.Fatal("blocked during cooldown even after leaving edge")
	}
	ok, rearmed := g.observe(now.Add(arrivalCooldown+time.Millisecond), edgeLeaveDistance+50)
	if !ok || !rearmed {
		t.Fatalf("should re-arm after cooldown+leave, ok=%v rearmed=%v", ok, rearmed)
	}
	// Re-arm transition reported once only.
	if _, rearmed = g.observe(now.Add(2*time.Second), 0); rearmed {
		t.Fatal("re-arm should be reported once")
	}
}

func TestSuppressMouseControl(t *testing.T) {
	st := &settingsStore{s: defaultSettings()}
	if !st.suppressMouseControl("mouse:back") || !st.suppressMouseControl("mouse:forward") {
		t.Fatal("fixed Back/Forward assignments must suppress native XButton")
	}
	if st.suppressMouseControl("mouse:middle") {
		t.Fatal("unassigned middle must not suppress")
	}
	st.s.Profiles["notepad++.exe"] = map[string]Assignment{"mouse:middle": {Action: "paste"}}
	if !st.suppressMouseControl("mouse:middle") {
		t.Fatal("per-app profile assignment must suppress in hook")
	}
}

func TestWinChordScanInputs(t *testing.T) {
	if !isWinChord([]uint16{0x5B, 'V'}) {
		t.Fatal("Win+V must be a win chord")
	}
	if isWinChord([]uint16{0x11, 'V'}) {
		t.Fatal("Ctrl+V must stay on the VK batch path")
	}
	win, ok := scanKeyInput(0x5B, false)
	if !ok || win.Ki.WVk != 0 || win.Ki.WScan != 0x5B ||
		win.Ki.DwFlags != keyScanCode|keyExtended {
		t.Fatalf("LWin scan input wrong: %+v ok=%v", win.Ki, ok)
	}
	v, ok := scanKeyInput('V', false)
	if !ok || v.Ki.WVk != 0 || v.Ki.WScan != 0x2F || v.Ki.DwFlags != keyScanCode {
		t.Fatalf("V scan input wrong: %+v ok=%v", v.Ki, ok)
	}
	vUp, ok := scanKeyInput('V', true)
	if !ok || vUp.Ki.DwFlags != keyScanCode|keyUp {
		t.Fatalf("V up scan input wrong: %+v ok=%v", vUp.Ki, ok)
	}
	// Other Win chords in the catalog must all have scancodes.
	for _, action := range []string{"windows-clipboard", "screenshot", "task-view", "desktop-left", "desktop-right", "show-desktop", "lock-pc"} {
		for _, vk := range shortcutForAction(action) {
			if _, ok := scanKeyInput(vk, false); !ok {
				t.Fatalf("%s key 0x%02X has no scancode", action, vk)
			}
		}
	}
}
