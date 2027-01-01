package main

import (
	"strings"
	"testing"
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
