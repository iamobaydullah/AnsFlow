package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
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
	st.s.Assignments["mouse:back"] = Assignment{Action: "paste2"}
	out := string(st.exportJSON())
	if strings.Contains(out, "secret123") {
		t.Fatal("pair code in backup")
	}
	if !strings.Contains(out, "paste2") {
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
	if d["mouse:forward"].Action != "copy" || d["mouse:back"].Action != "paste1" ||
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

func TestParseWinClipResult(t *testing.T) {
	out := []byte("noise line\n{\"ok\":true,\"items\":[{\"id\":\"a\",\"kind\":\"image\",\"preview\":\"[Image]\"},{\"id\":\"b\",\"kind\":\"text\",\"preview\":\"hello\"}]}\n")
	r, err := parseWinClipResult(out)
	if err != nil || !r.OK || len(r.Items) != 2 || r.Items[0].Kind != "image" || r.Items[1].Preview != "hello" {
		t.Fatalf("parse winclip %v %+v", err, r)
	}
	r, err = parseWinClipResult([]byte(`{"ok":false,"error":"history status AccessDenied"}`))
	if err != nil || r.OK || r.Error == "" {
		t.Fatalf("parse winclip error %v %+v", err, r)
	}
	if _, err := parseWinClipResult([]byte("no json")); err == nil {
		t.Fatal("expected parse error")
	}
	if encodePS("Write-Output 1") == "" {
		t.Fatal("encodePS empty")
	}
}

func TestEncodeDIB(t *testing.T) {
	// 2x2 PNG: top row red,green; bottom row blue,white
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{255, 0, 0, 255})
	img.SetNRGBA(1, 0, color.NRGBA{0, 255, 0, 255})
	img.SetNRGBA(0, 1, color.NRGBA{0, 0, 255, 255})
	img.SetNRGBA(1, 1, color.NRGBA{255, 255, 255, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	dib, err := encodeDIB(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(dib) != 40+16 {
		t.Fatalf("dib len %d", len(dib))
	}
	le := binary.LittleEndian
	if le.Uint32(dib[0:]) != 40 || le.Uint32(dib[4:]) != 2 || le.Uint32(dib[8:]) != 2 ||
		le.Uint16(dib[14:]) != 32 || le.Uint32(dib[20:]) != 16 {
		t.Fatalf("dib header %v", dib[:24])
	}
	// bottom-up: first pixel = bottom-left = blue -> BGRA 255,0,0,255
	if dib[40] != 255 || dib[41] != 0 || dib[42] != 0 || dib[43] != 255 {
		t.Fatalf("dib first pixel %v", dib[40:44])
	}
	// last pixel = top-right = green -> BGRA 0,255,0,255
	if dib[52] != 0 || dib[53] != 255 || dib[54] != 0 {
		t.Fatalf("dib last pixel %v", dib[52:56])
	}
	if _, err := encodeDIB([]byte("not an image")); err == nil {
		t.Fatal("expected decode error")
	}
}

func TestParseWinClipGet(t *testing.T) {
	r, err := parseWinClipResult([]byte(`{"ok":true,"kind":"text","text":"hello 3rd"}`))
	if err != nil || r.Kind != "text" || r.Text != "hello 3rd" {
		t.Fatalf("parse get text %v %+v", err, r)
	}
	r, err = parseWinClipResult([]byte(`{"ok":true,"kind":"image","path":"C:\\tmp\\x.bin"}`))
	if err != nil || r.Kind != "image" || r.Path == "" {
		t.Fatalf("parse get image %v %+v", err, r)
	}
}

func TestWinClipScriptTraps(t *testing.T) {
	// v0.1.7 user-log bugs: $res.Items.Count enumerates WinRT items in
	// PS5.1 (array of 1s, compare error) and single-arg AsStreamForRead
	// has no matching overload. Neither may come back.
	if strings.Contains(winClipScript, "-ge $res.Items.Count") ||
		strings.Contains(winClipScript, "$res.Items[") ||
		strings.Contains(winClipScript, "foreach ($it in $res.Items)") {
		t.Fatal("winclip script uses WinRT collection directly; materialize @($res.Items) first")
	}
	if !strings.Contains(winClipScript, "$items = @($res.Items)") {
		t.Fatal("winclip script must materialize history items")
	}
	if strings.Contains(winClipScript, "AsStreamForRead(") {
		t.Fatal("winclip script must read image via DataReader, not AsStreamForRead")
	}
	if strings.Contains(winClipScript, `C:\\Windows`) {
		t.Fatal("winmd path must use forward slashes (backslashes were eaten)")
	}
	if !strings.Contains(winClipScript, "DataReader") ||
		!strings.Contains(winClipScript, "CopyToByteArray") {
		t.Fatal("winclip script image read path missing")
	}
}

func TestDedupeMediaPress(t *testing.T) {
	now := time.Now()
	if !shouldExecute("key:VOLUME_UP", "paste1", now) {
		t.Fatal("first press must execute")
	}
	if shouldExecute("key:VOLUME_UP", "paste1", now.Add(200*time.Millisecond)) {
		t.Fatal("duplicate within 700ms must be deduped")
	}
	if !shouldExecute("key:VOLUME_UP", "paste1", now.Add(900*time.Millisecond)) {
		t.Fatal("press after window must execute")
	}
	// Path selection (v0.2.1 log): hook executes fast, HID event for the
	// same press ~2s later must be ignored; hook repeats always execute.
	base := now.Add(time.Hour)
	if !shouldExecuteFrom("key:VOLUME_UP", "paste1", "hook", base) {
		t.Fatal("hook press must execute")
	}
	if shouldExecuteFrom("key:VOLUME_UP", "paste1", "hid", base.Add(2*time.Second)) {
		t.Fatal("HID duplicate 2s after hook must be ignored")
	}
	if !shouldExecuteFrom("key:VOLUME_UP", "paste1", "hook", base.Add(2100*time.Millisecond)) {
		t.Fatal("intentional hook repeat must execute")
	}
	if !shouldExecuteFrom("key:MUTE", "paste3", "hid", base) {
		t.Fatal("HID-only Mute press must execute")
	}
	if !shouldExecute("mouse:back", "paste1", now) || !shouldExecute("mouse:back", "paste1", now) {
		t.Fatal("non-media controls are not deduped")
	}
	// Canonical ids: hid:00e8/hid:00e7 share dedupe slot with key: ids.
	if canonicalControl("hid:00e8") != "key:VOLUME_DOWN" || canonicalControl("hid:00e7") != "key:MUTE" ||
		canonicalControl("hid:00c3") != "hid:00c3" || canonicalControl("key:MUTE") != "key:MUTE" {
		t.Fatal("canonicalControl")
	}
	down := base.Add(2 * time.Hour)
	if !shouldExecuteFrom("key:VOLUME_DOWN", "paste2", "hook", down) {
		t.Fatal("down hook must execute")
	}
	if shouldExecuteFrom("hid:00e8", "paste2", "hid", down.Add(2*time.Second)) {
		t.Fatal("down HID duplicate (hid id) must be ignored")
	}
	if shouldExecuteFrom("key:VOLUME_DOWN", "paste2", "hook", down.Add(200*time.Millisecond)) {
		t.Fatal("down hook bounce within 400ms must be ignored")
	}
	mute := base.Add(3 * time.Hour)
	if !shouldExecuteFrom("hid:00e7", "paste3", "hid", mute) {
		t.Fatal("mute HID press must execute")
	}
	if shouldExecuteFrom("key:MUTE", "paste3", "hid", mute.Add(200*time.Millisecond)) {
		t.Fatal("mute duplicate across id forms must be ignored")
	}
	if fnFallbackControl(0x79) != "key:MUTE" || fnFallbackControl(0x7A) != "key:VOLUME_DOWN" ||
		fnFallbackControl(0x7B) != "key:VOLUME_UP" || fnFallbackControl(0x41) != "" {
		t.Fatal("Fn fallback map")
	}
}

func TestWinClipNoDispose(t *testing.T) {
	if strings.Contains(winClipScript, ".Dispose()") {
		t.Fatal("winclip script must not call Dispose on WinRT COM objects")
	}
}

func TestEmbeddedIconData(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(iconPNG64)
	if err != nil || len(raw) < 100 || string(raw[1:4]) != "PNG" {
		t.Fatalf("embedded icon png bad: %v %d", err, len(raw))
	}
}

func TestClipStoreUpsertDedupeOrder(t *testing.T) {
	var items []clipStoreItem
	items = upsertFront(items, clipStoreItem{Kind: "text", Text: "one", Hash: "h1"})
	items = upsertFront(items, clipStoreItem{Kind: "text", Text: "two", Hash: "h2"})
	items = upsertFront(items, clipStoreItem{Kind: "image", Hash: "h3"})
	if len(items) != 3 || items[0].Hash != "h3" || items[1].Hash != "h2" || items[2].Hash != "h1" {
		t.Fatalf("order wrong: %+v", items)
	}
	// Re-copy of "one" moves it to front, no duplicate, pin preserved.
	items[2].Pinned = true
	items = upsertFront(items, clipStoreItem{Kind: "text", Text: "one", Hash: "h1", WinID: "w1"})
	if len(items) != 3 || items[0].Hash != "h1" || !items[0].Pinned || items[0].WinID != "w1" {
		t.Fatalf("dedupe/pin wrong: %+v", items)
	}
}

func TestClipStoreClearKeepsPinned(t *testing.T) {
	items := []clipStoreItem{
		{Hash: "a"}, {Hash: "b", Pinned: true}, {Hash: "c"},
	}
	out := clearUnpinned(items)
	if len(out) != 1 || out[0].Hash != "b" {
		t.Fatalf("clear wrong: %+v", out)
	}
	if len(clearUnpinned(nil)) != 0 {
		t.Fatal("clear empty")
	}
}

func TestClipStoreTrimKeepsPinned(t *testing.T) {
	var items []clipStoreItem
	for i := 0; i < maxStoreItems+5; i++ {
		items = append(items, clipStoreItem{Hash: string(rune('a'+i%26)) + string(rune('0'+i/26))})
	}
	items[len(items)-1].Pinned = true // oldest pinned
	out := trimStore(items)
	if len(out) != maxStoreItems {
		t.Fatalf("trim len %d", len(out))
	}
	found := false
	for _, it := range out {
		if it.Pinned {
			found = true
		}
	}
	if !found {
		t.Fatal("pinned dropped by trim")
	}
}

func TestSyncDoesNotImportUnknownItems(t *testing.T) {
	store := []clipStoreItem{{Kind: "text", Text: "mine", Hash: clipHash("text", []byte("mine"))}}
	win := []winClipItem{
		{ID: "w1", Kind: "text", Text: "mine"},
		{ID: "w2", Kind: "text", Text: "http://localhost/a3.html"}, // old/pinned: must NOT import
		{ID: "w3", Kind: "image"},
	}
	out, _ := reconcileWithWindows(store, win)
	if len(out) != 1 || out[0].Text != "mine" || out[0].WinID != "w1" {
		t.Fatalf("sync imported unknown items or failed to link: %+v", out)
	}
	// Deleted/cleared in Windows: unpinned linked item drops, pinned stays.
	store = []clipStoreItem{
		{Hash: "a", WinID: "gone"},
		{Hash: "b", WinID: "gone2", Pinned: true},
		{Hash: "c"}, // unlinked local stays
	}
	out, changed := reconcileWithWindows(store, nil)
	if !changed || len(out) != 2 || out[0].Hash != "b" || out[1].Hash != "c" {
		t.Fatalf("reconcile delete wrong: %+v", out)
	}
}

func TestHideBlocklistAndFreshCopy(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	c := &clipboardManager{hidden: map[string]bool{}}
	it := clipStoreItem{Kind: "text", Text: "http://localhost/a3.html",
		Hash: clipHash("text", []byte("http://localhost/a3.html"))}
	c.addFreshToStore(it)
	if len(c.store) != 1 {
		t.Fatalf("add failed: %+v", c.store)
	}
	c.hideItem(c.store[0].ID)
	if len(c.store) != 0 {
		t.Fatalf("hide did not remove: %+v", c.store)
	}
	// Automatic re-add (sync path) is blocked by the blocklist.
	c.addToStore(it)
	if len(c.store) != 0 {
		t.Fatalf("hidden item came back via addToStore: %+v", c.store)
	}
	// Blocklist persists across reload.
	c2 := &clipboardManager{}
	c2.loadStore()
	c2.addToStore(it)
	if len(c2.store) != 0 {
		t.Fatalf("hidden item came back after reload: %+v", c2.store)
	}
	// A fresh manual copy un-hides and shows again.
	c2.addFreshToStore(it)
	if len(c2.store) != 1 {
		t.Fatalf("fresh copy should un-hide: %+v", c2.store)
	}
}
