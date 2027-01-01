package main

// AnsFlow clipboard store (v0.2.0, user's design): AnsFlow keeps its OWN
// persistent clipboard per PC, synced with that PC's Windows clipboard
// history. Paste latest/2nd/3rd and the Win+V popup paste FROM THIS
// STORE (text and image), never a per-paste Windows history fetch.
// Between PCs only the latest copy syncs (switch-time text transfer).
//
// Pin reality: WinRT ClipboardHistoryItem exposes Id/Content/Timestamp
// only — there is no API to read or set pin state. So pin lives in this
// store (settings/popup UI). Windows ClearHistory() keeps Windows-pinned
// items, and they stay in the sync list, so they survive in AnsFlow too;
// AnsFlow Clear-all keeps AnsFlow-pinned items in both stores.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type clipStoreItem struct {
	ID        string `json:"id"`              // AnsFlow id (hash-based)
	WinID     string `json:"winId,omitempty"` // Windows history item id, if linked
	Kind      string `json:"kind"`            // text | image
	Text      string `json:"text,omitempty"`
	ImageFile string `json:"imageFile,omitempty"` // file name under clip-images/
	ImageKind string `json:"imageKind,omitempty"` // png | dib | jpg | gif
	Hash      string `json:"hash"`
	Pinned    bool   `json:"pinned,omitempty"`
	Time      int64  `json:"time"` // unix ms, newest first ordering key
}

func clipHash(kind string, data []byte) string {
	h := sha256.Sum256(append([]byte(kind+":"), data...))
	return hex.EncodeToString(h[:12])
}

func clipStorePath() string { return filepath.Join(appDir(), "clipboard.json") }
func clipImageDir() string {
	d := filepath.Join(appDir(), "clip-images")
	_ = os.MkdirAll(d, 0o755)
	return d
}

func (c *clipboardManager) loadStore() {
	data, err := os.ReadFile(clipStorePath())
	if err != nil {
		return
	}
	var items []clipStoreItem
	if json.Unmarshal(data, &items) == nil {
		c.storeMu.Lock()
		c.store = items
		c.storeMu.Unlock()
		logf("clipboard: store loaded, %d items", len(items))
	}
}

// saveStoreLocked persists; caller holds storeMu.
func (c *clipboardManager) saveStoreLocked() {
	data, err := json.MarshalIndent(c.store, "", " ")
	if err != nil {
		return
	}
	tmp := clipStorePath() + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, clipStorePath())
	}
}

func (c *clipboardManager) storeSnapshot() []clipStoreItem {
	c.storeMu.Lock()
	defer c.storeMu.Unlock()
	out := make([]clipStoreItem, len(c.store))
	copy(out, c.store)
	return out
}

// upsertFront inserts/moves an item to the front by hash (newest first),
// preserving pin state and WinID link. Returns the stored item.
func upsertFront(items []clipStoreItem, it clipStoreItem) []clipStoreItem {
	for i, ex := range items {
		if ex.Hash == it.Hash {
			it.Pinned = ex.Pinned
			if it.WinID == "" {
				it.WinID = ex.WinID
			}
			if it.ImageFile == "" {
				it.ImageFile, it.ImageKind = ex.ImageFile, ex.ImageKind
			}
			items = append(items[:i], items[i+1:]...)
			break
		}
	}
	if it.ID == "" {
		it.ID = it.Hash
	}
	return append([]clipStoreItem{it}, items...)
}

// clearUnpinned keeps only pinned items (Clear-all semantics).
func clearUnpinned(items []clipStoreItem) []clipStoreItem {
	out := items[:0]
	// copy to avoid mutating caller's backing array unexpectedly
	out = nil
	for _, it := range items {
		if it.Pinned {
			out = append(out, it)
		}
	}
	if out == nil {
		out = []clipStoreItem{}
	}
	return out
}

const maxStoreItems = 100

func trimStore(items []clipStoreItem) []clipStoreItem {
	if len(items) <= maxStoreItems {
		return items
	}
	// Drop oldest unpinned first; pinned always stay.
	out := make([]clipStoreItem, 0, maxStoreItems)
	dropped := 0
	for i := len(items) - 1; i >= 0 && len(items)-dropped > maxStoreItems; i-- {
		if !items[i].Pinned {
			items[i].Hash = "" // mark drop
			dropped++
		}
	}
	for _, it := range items {
		if it.Hash != "" {
			out = append(out, it)
		}
	}
	return out
}

func (c *clipboardManager) addToStore(it clipStoreItem) {
	if it.Time == 0 {
		it.Time = time.Now().UnixMilli()
	}
	c.storeMu.Lock()
	c.store = trimStore(upsertFront(c.store, it))
	c.saveStoreLocked()
	c.storeMu.Unlock()
}

// captureCurrent reads the live Win32 clipboard (text or image) into the
// store front. Fast path on every new copy, no helper involved.
func (c *clipboardManager) captureCurrent() {
	snap := snapshotClipboard()
	if snap.text != nil && strings.TrimSpace(*snap.text) != "" {
		c.addToStore(clipStoreItem{Kind: "text", Text: *snap.text,
			Hash: clipHash("text", []byte(*snap.text))})
		return
	}
	if len(snap.png) > 0 {
		c.addImageBytes(snap.png, "png", "")
		return
	}
	if len(snap.dib) > 0 {
		c.addImageBytes(snap.dib, "dib", "")
	}
}

func (c *clipboardManager) addImageBytes(data []byte, kind, winID string) {
	hash := clipHash("image", data)
	name := hash + "." + kind
	path := filepath.Join(clipImageDir(), name)
	if _, err := os.Stat(path); err != nil {
		if os.WriteFile(path, data, 0o644) != nil {
			return
		}
	}
	c.addToStore(clipStoreItem{Kind: "image", ImageFile: name, ImageKind: kind,
		Hash: hash, WinID: winID})
}

// ---- Windows history sync ----

// syncFromWindows diffs the Windows history list against the store:
// new items import (image bytes fetched once), items deleted/cleared in
// Windows disappear here too unless pinned. Order: store order wins,
// new Windows items prepend in Windows order.
func (c *clipboardManager) syncFromWindows() {
	res, err := runWinClip("list", 0, "", "", "")
	if err != nil || !res.OK {
		reason := ""
		if err != nil {
			reason = err.Error()
		} else {
			reason = res.Error
		}
		if reason != c.lastSyncErr {
			c.lastSyncErr = reason
			logf("winclip: history sync unavailable: %s (AnsFlow store keeps working)", reason)
		}
		return
	}
	c.lastSyncErr = ""
	winIDs := map[string]bool{}
	for _, w := range res.Items {
		winIDs[w.ID] = true
	}
	c.storeMu.Lock()
	knownWin := map[string]bool{}
	knownHash := map[string]int{}
	for i, it := range c.store {
		if it.WinID != "" {
			knownWin[it.WinID] = true
		}
		knownHash[it.Hash] = i
	}
	changed := false
	// Link locally captured items to Windows ids by text hash.
	for _, w := range res.Items {
		if w.Kind == "text" && w.Text != "" {
			h := clipHash("text", []byte(w.Text))
			if i, ok := knownHash[h]; ok && c.store[i].WinID == "" {
				c.store[i].WinID = w.ID
				knownWin[w.ID] = true
				changed = true
			}
		}
	}
	// Remove unpinned linked items that vanished from Windows
	// (deleted or cleared there). Pinned and unlinked local items stay.
	kept := c.store[:0]
	kept = nil
	for _, it := range c.store {
		if it.WinID != "" && !winIDs[it.WinID] && !it.Pinned {
			changed = true
			continue
		}
		kept = append(kept, it)
	}
	c.store = kept
	c.storeMu.Unlock()

	// Import new Windows items (oldest of the new batch first so the
	// final front order matches Windows newest-first).
	var fresh []winClipItem
	for _, w := range res.Items {
		if !knownWin[w.ID] && w.Kind != "other" {
			fresh = append(fresh, w)
		}
	}
	for i := len(fresh) - 1; i >= 0; i-- {
		w := fresh[i]
		if w.Kind == "text" {
			if w.Text != "" {
				c.addToStore(clipStoreItem{Kind: "text", Text: w.Text, WinID: w.ID,
					Hash: clipHash("text", []byte(w.Text))})
				changed = true
			}
			continue
		}
		// image: fetch bytes once via helper get
		tmp, terr := os.CreateTemp("", "ansflow-clip-*.bin")
		if terr != nil {
			continue
		}
		tmpPath := tmp.Name()
		tmp.Close()
		gres, gerr := runWinClip("get", 0, w.ID, "image", tmpPath)
		if gerr == nil && gres.OK && gres.Kind == "image" {
			if data, rerr := os.ReadFile(tmpPath); rerr == nil && len(data) > 0 {
				kind := "png"
				if len(data) > 3 && data[0] == 0xFF && data[1] == 0xD8 {
					kind = "jpg"
				} else if len(data) > 3 && string(data[:3]) == "GIF" {
					kind = "gif"
				}
				c.addImageBytes(data, kind, w.ID)
				changed = true
			}
		} else {
			reason := ""
			if gerr != nil {
				reason = gerr.Error()
			} else {
				reason = gres.Error
			}
			logf("winclip: image import failed: %s", reason)
			// Placeholder so we don't retry every poll; paste will
			// report it. Hash by WinID keeps it unique.
			c.addToStore(clipStoreItem{Kind: "image", WinID: w.ID,
				Hash: clipHash("image-winid", []byte(w.ID))})
		}
		os.Remove(tmpPath)
	}
	if changed {
		c.storeMu.Lock()
		c.store = trimStore(c.store)
		c.saveStoreLocked()
		c.storeMu.Unlock()
	}
}

// syncLoop polls Windows history; captureCurrent covers new copies fast.
func (c *clipboardManager) syncLoop() {
	time.Sleep(2 * time.Second)
	c.syncFromWindows()
	for {
		time.Sleep(5 * time.Second)
		c.syncFromWindows()
	}
}

// ---- Store actions from settings UI ----

func (c *clipboardManager) togglePin(id string) {
	c.storeMu.Lock()
	for i := range c.store {
		if c.store[i].ID == id {
			c.store[i].Pinned = !c.store[i].Pinned
			logf("clipboard: item %s pinned=%v", id, c.store[i].Pinned)
		}
	}
	c.saveStoreLocked()
	c.storeMu.Unlock()
}

func (c *clipboardManager) deleteItem(id string) {
	var winID string
	c.storeMu.Lock()
	out := c.store[:0]
	out = nil
	for _, it := range c.store {
		if it.ID == id {
			winID = it.WinID
			continue
		}
		out = append(out, it)
	}
	c.store = out
	c.saveStoreLocked()
	c.storeMu.Unlock()
	if winID != "" {
		go func() {
			if res, err := runWinClip("delete", 0, winID, "", ""); err != nil || !res.OK {
				logf("winclip: delete in Windows history failed (removed in AnsFlow only)")
			}
		}()
	}
}

// clearAll clears unpinned items in AnsFlow AND Windows history
// (Clipboard.ClearHistory keeps Windows-pinned items). Pinned stay.
func (c *clipboardManager) clearAll() {
	c.storeMu.Lock()
	c.store = clearUnpinned(c.store)
	c.saveStoreLocked()
	c.storeMu.Unlock()
	go func() {
		if res, err := runWinClip("clear", 0, "", "", ""); err != nil || !res.OK {
			reason := ""
			if err != nil {
				reason = err.Error()
			} else {
				reason = res.Error
			}
			logf("winclip: clear Windows history failed: %s (AnsFlow store cleared, pinned kept)", reason)
		} else {
			logf("clipboard: cleared unpinned items in AnsFlow + Windows, pinned kept")
		}
	}()
}

type clipUIItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Preview string `json:"preview"`
	Pinned  bool   `json:"pinned"`
}

func (c *clipboardManager) uiItems() []clipUIItem {
	items := c.storeSnapshot()
	out := make([]clipUIItem, 0, len(items))
	for _, it := range items {
		p := it.Text
		if it.Kind == "image" {
			p = "[Image]"
		}
		p = strings.ReplaceAll(p, "\n", " ")
		if len(p) > 120 {
			p = p[:120] + "…"
		}
		out = append(out, clipUIItem{ID: it.ID, Kind: it.Kind, Preview: p, Pinned: it.Pinned})
	}
	return out
}
