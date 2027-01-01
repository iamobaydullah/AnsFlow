package main

// AnsFlow clipboard store (v0.2.3, user's design): AnsFlow keeps its OWN
// persistent clipboard per PC. Only copies made while AnsFlow runs enter
// the store — pre-existing Windows history (incl. Windows-pinned items,
// which WinRT cannot identify) is never imported. Windows history poll
// only links known items and drops ones deleted/cleared in Windows. Paste latest/2nd/3rd and the Win+V popup paste FROM THIS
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

type clipStoreFile struct {
	Items  []clipStoreItem `json:"items"`
	Hidden []string        `json:"hidden,omitempty"` // hashes hidden by user
}

func (c *clipboardManager) loadStore() {
	data, err := os.ReadFile(clipStorePath())
	if err != nil {
		return
	}
	var items []clipStoreItem
	var hidden []string
	var f clipStoreFile
	if json.Unmarshal(data, &f) == nil && f.Items != nil {
		items, hidden = f.Items, f.Hidden
	} else if json.Unmarshal(data, &items) != nil { // legacy v0.2.0 array
		return
	}
	c.storeMu.Lock()
	c.store = items
	c.hidden = map[string]bool{}
	for _, h := range hidden {
		c.hidden[h] = true
	}
	c.storeMu.Unlock()
	logf("clipboard: store loaded, %d items, %d hidden", len(items), len(hidden))
}

// saveStoreLocked persists; caller holds storeMu.
func (c *clipboardManager) saveStoreLocked() {
	hidden := make([]string, 0, len(c.hidden))
	for h := range c.hidden {
		hidden = append(hidden, h)
	}
	data, err := json.MarshalIndent(clipStoreFile{Items: c.store, Hidden: hidden}, "", " ")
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

// addToStore inserts an item unless the user hid its hash. Automatic
// paths (sync) must use this so hidden items never come back.
func (c *clipboardManager) addToStore(it clipStoreItem) {
	if it.Time == 0 {
		it.Time = time.Now().UnixMilli()
	}
	c.storeMu.Lock()
	if c.hidden[it.Hash] {
		c.storeMu.Unlock()
		return
	}
	c.store = trimStore(upsertFront(c.store, it))
	c.saveStoreLocked()
	c.storeMu.Unlock()
}

// addFreshToStore is for a real new copy (user copied again, or latest
// arrived from the other PC): a fresh copy un-hides the content.
func (c *clipboardManager) addFreshToStore(it clipStoreItem) {
	c.storeMu.Lock()
	delete(c.hidden, it.Hash)
	c.storeMu.Unlock()
	c.addToStore(it)
}

// captureCurrent reads the live Win32 clipboard (text or image) into the
// store front. Fast path on every new copy, no helper involved.
func (c *clipboardManager) captureCurrent() {
	snap := snapshotClipboard()
	if snap.text != nil && strings.TrimSpace(*snap.text) != "" {
		c.addFreshToStore(clipStoreItem{Kind: "text", Text: *snap.text,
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
	c.addFreshToStore(clipStoreItem{Kind: "image", ImageFile: name, ImageKind: kind,
		Hash: hash, WinID: winID})
}

// ---- Windows history sync ----

// reconcileWithWindows links known store items to Windows history ids
// and drops unpinned linked items deleted/cleared in Windows. It NEVER
// adds items: unknown Windows history entries (old copies, Windows-
// pinned items) stay out of AnsFlow. Pure function for tests.
func reconcileWithWindows(store []clipStoreItem, win []winClipItem) ([]clipStoreItem, bool) {
	winIDs := map[string]bool{}
	for _, w := range win {
		winIDs[w.ID] = true
	}
	changed := false
	byHash := map[string]int{}
	for i, it := range store {
		byHash[it.Hash] = i
	}
	for _, w := range win {
		if w.Kind == "text" && w.Text != "" {
			if i, ok := byHash[clipHash("text", []byte(w.Text))]; ok && store[i].WinID == "" {
				store[i].WinID = w.ID
				changed = true
			}
		}
	}
	kept := make([]clipStoreItem, 0, len(store))
	for _, it := range store {
		if it.WinID != "" && !winIDs[it.WinID] && !it.Pinned {
			changed = true
			continue
		}
		kept = append(kept, it)
	}
	return kept, changed
}

// syncFromWindows polls Windows history ONLY to reconcile items AnsFlow
// already has (link ids, notice delete/clear there). No import.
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
	c.storeMu.Lock()
	kept, changed := reconcileWithWindows(c.store, res.Items)
	if changed {
		c.store = kept
		c.saveStoreLocked()
	}
	c.storeMu.Unlock()
}

// syncLoop polls Windows history for delete/clear reconciliation only;
// captureCurrent covers new copies fast. Nothing is imported.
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

// hideItem removes an item from AnsFlow only (Windows history untouched)
// and blocklists its hash so sync/capture never brings it back. Copying
// the same content again manually un-hides it (fresh copy wins).
func (c *clipboardManager) hideItem(id string) {
	c.storeMu.Lock()
	if c.hidden == nil {
		c.hidden = map[string]bool{}
	}
	out := make([]clipStoreItem, 0, len(c.store))
	for _, it := range c.store {
		if it.ID == id {
			c.hidden[it.Hash] = true
			logf("clipboard: item hidden in AnsFlow only (Windows untouched)")
			continue
		}
		out = append(out, it)
	}
	c.store = out
	c.saveStoreLocked()
	c.storeMu.Unlock()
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
