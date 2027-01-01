package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type uiServer struct {
	app   *app
	token string
	port  int
}

const fixedUIPort = 60661

func newUIServer(a *app) *uiServer {
	// Persist the token so a bookmarked settings URL keeps working.
	tok := a.settings.get().UIToken
	if tok == "" {
		b := make([]byte, 12)
		_, _ = rand.Read(b)
		tok = hex.EncodeToString(b)
		a.settings.update(func(s *Settings) { s.UIToken = tok })
	}
	return &uiServer{app: a, token: tok}
}

func (u *uiServer) run() {
	mux := http.NewServeMux()
	mux.HandleFunc("/", u.auth(u.index))
	mux.HandleFunc("/api/state", u.auth(u.state))
	mux.HandleFunc("/api/settings", u.auth(u.saveSettings))
	mux.HandleFunc("/api/assign", u.auth(u.assign))
	mux.HandleFunc("/api/profile", u.auth(u.profile))
	mux.HandleFunc("/api/backup", u.auth(u.backup))
	mux.HandleFunc("/api/restore", u.auth(u.restore))
	mux.HandleFunc("/api/switch", u.auth(u.switchPC))
	mux.HandleFunc("/api/clipboard", u.auth(u.clipboardAction))
	mux.HandleFunc("/api/log", u.auth(u.logTail))
	mux.HandleFunc("/api/update/check", u.auth(u.updateCheck))
	mux.HandleFunc("/api/update/install", u.auth(u.updateInstall))
	// Fixed port first (bookmarkable), fall back to any free port.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", fixedUIPort))
	if err != nil {
		logf("ui: fixed port %d busy (%v), using a free port", fixedUIPort, err)
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		logf("ui: listen failed: %v", err)
		return
	}
	u.port = ln.Addr().(*net.TCPAddr).Port
	logf("ui: settings page on 127.0.0.1:%d", u.port)
	_ = http.Serve(ln, mux)
}

func (u *uiServer) url() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?t=%s", u.port, u.token)
}

func (u *uiServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") != u.token && r.Header.Get("X-AnsFlow-Token") != u.token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type deviceState struct {
	Kind     string `json:"kind"`
	Present  bool   `json:"present"`
	Receiver string `json:"receiver"`
	Channel  int    `json:"channel"`
	Battery  int    `json:"battery"`
	Charging bool   `json:"charging"`
}

func (u *uiServer) state(w http.ResponseWriter, r *http.Request) {
	devs := u.app.devices.snapshot()
	var ds []deviceState
	for _, kind := range []string{"mouse", "keyboard"} {
		st := deviceState{Kind: kind, Battery: -1}
		if d := devs[kind]; d != nil {
			st.Present = d.Present
			st.Receiver = d.Receiver
			st.Channel = d.CurrentHost + 1
			st.Battery = d.Battery
			st.Charging = d.Charging
		}
		ds = append(ds, st)
	}
	writeJSON(w, map[string]any{
		"version":   version,
		"settings":  u.app.settings.get(),
		"devices":   ds,
		"peers":     u.app.peer.peerList(),
		"controls":  u.app.devices.allControls(),
		"actions":   actionCatalog,
		"clipboard": u.app.clip.uiItems(),
		"paused":    u.app.isPaused(),
	})
}

func (u *uiServer) saveSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PCName               string `json:"pcName"`
		Side                 string `json:"side"`
		PairCode             string `json:"pairCode"`
		PeerID               string `json:"peerId"`
		MouseChannelThis     int    `json:"mouseChannelThis"`
		KeyboardChannelThis  int    `json:"keyboardChannelThis"`
		MouseChannelOther    int    `json:"mouseChannelOther"`
		KeyboardChannelOther int    `json:"keyboardChannelOther"`
		EdgeSwitch           bool   `json:"edgeSwitch"`
		EdgeDwellMs          int    `json:"edgeDwellMs"`
		BatteryLowPercent    int    `json:"batteryLowPercent"`
		NotifyArrival        *bool  `json:"notifyArrival"`
		NotifyBattery        *bool  `json:"notifyBattery"`
		NotifySwitchFailed   *bool  `json:"notifySwitchFailed"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "bad json", 400)
		return
	}
	u.app.settings.update(func(s *Settings) {
		if strings.TrimSpace(in.PCName) != "" {
			s.PCName = strings.TrimSpace(in.PCName)
		}
		if in.Side == "left" || in.Side == "right" {
			s.Side = in.Side
		}
		s.PairCode = strings.TrimSpace(in.PairCode)
		s.PeerID = in.PeerID
		s.MouseChannelThis = clampChannel(in.MouseChannelThis)
		s.KeyboardChannelThis = clampChannel(in.KeyboardChannelThis)
		s.MouseChannelOther = clampChannel(in.MouseChannelOther)
		s.KeyboardChannelOther = clampChannel(in.KeyboardChannelOther)
		s.EdgeSwitch = in.EdgeSwitch
		if in.EdgeDwellMs >= 0 && in.EdgeDwellMs <= 2000 {
			s.EdgeDwellMs = in.EdgeDwellMs
		}
		if in.BatteryLowPercent >= 5 && in.BatteryLowPercent <= 90 {
			s.BatteryLowPercent = in.BatteryLowPercent
		}
		if in.NotifyArrival != nil {
			s.NotifyArrival = *in.NotifyArrival
		}
		if in.NotifyBattery != nil {
			s.NotifyBattery = *in.NotifyBattery
		}
		if in.NotifySwitchFailed != nil {
			s.NotifySwitchFailed = *in.NotifySwitchFailed
		}
	})
	u.app.peer.announce()
	writeJSON(w, map[string]bool{"ok": true})
}

func clampChannel(c int) int {
	if c < 0 {
		return 0
	}
	if c > 3 {
		return 3
	}
	return c
}

func (u *uiServer) assign(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Profile  string `json:"profile"` // "" = global, else exe name
		Control  string `json:"control"`
		Action   string `json:"action"`
		Shortcut string `json:"shortcut"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.Control == "" {
		http.Error(w, "bad json", 400)
		return
	}
	u.app.settings.update(func(s *Settings) {
		target := s.Assignments
		if in.Profile != "" {
			key := strings.ToLower(in.Profile)
			if s.Profiles[key] == nil {
				s.Profiles[key] = map[string]Assignment{}
			}
			target = s.Profiles[key]
		}
		if in.Action == "" || in.Action == "default" {
			delete(target, in.Control)
		} else {
			target[in.Control] = Assignment{Action: in.Action, Shortcut: in.Shortcut}
		}
	})
	go u.app.devices.applyAllDiverts()
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *uiServer) profile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Exe    string `json:"exe"`
		Delete bool   `json:"delete"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Exe) == "" {
		http.Error(w, "bad json", 400)
		return
	}
	exe := strings.ToLower(strings.TrimSpace(in.Exe))
	if !strings.HasSuffix(exe, ".exe") {
		exe += ".exe"
	}
	u.app.settings.update(func(s *Settings) {
		if in.Delete {
			delete(s.Profiles, exe)
		} else if s.Profiles[exe] == nil {
			s.Profiles[exe] = map[string]Assignment{}
		}
	})
	go u.app.devices.applyAllDiverts()
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *uiServer) backup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="AnsFlow-backup.json"`)
	_, _ = w.Write(u.app.settings.exportJSON())
}

func (u *uiServer) restore(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read failed", 400)
		return
	}
	if err := u.app.settings.importJSON(data); err != nil {
		http.Error(w, "invalid backup file", 400)
		return
	}
	go u.app.devices.applyAllDiverts()
	writeJSON(w, map[string]bool{"ok": true})
}

func (u *uiServer) switchPC(w http.ResponseWriter, r *http.Request) {
	ok := u.app.switchToOtherPC("settings page")
	writeJSON(w, map[string]bool{"ok": ok})
}

func (u *uiServer) logTail(w http.ResponseWriter, r *http.Request) {
	data, _ := os.ReadFile(filepath.Join(appDir(), "ansflow.log"))
	if len(data) > 20000 {
		data = data[len(data)-20000:]
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(data)
}

func (u *uiServer) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(indexHTML))
}

func (u *uiServer) updateCheck(w http.ResponseWriter, r *http.Request) {
	// Manual only: this runs only when the user presses Update check.
	info, newer, err := checkUpdate()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "current": version})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "current": version, "latest": info.Version,
		"newer": newer, "notes": info.Notes, "url": info.URL})
}

func (u *uiServer) updateInstall(w http.ResponseWriter, r *http.Request) {
	info, newer, err := checkUpdate()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !newer {
		writeJSON(w, map[string]any{"ok": false, "error": "No new update - this version is already the latest"})
		return
	}
	if err := downloadAndRunUpdate(info); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "version": info.Version})
}

func (u *uiServer) clipboardAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"` // pin | hide | delete | clear
		ID     string `json:"id"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "bad json", 400)
		return
	}
	switch in.Action {
	case "pin":
		u.app.clip.togglePin(in.ID)
	case "hide":
		u.app.clip.hideItem(in.ID)
	case "delete":
		u.app.clip.deleteItem(in.ID)
	case "clear":
		u.app.clip.clearAll()
	default:
		http.Error(w, "bad action", 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
