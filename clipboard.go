package main

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// Local clipboard history (per PC, never shared) + last-copy tracking for
// the switch-time transfer to the other PC.
type clipboardManager struct {
	mu              sync.Mutex
	history         []string // newest first, local copies only
	lastSeq         uint32
	ignoreSeq       map[uint32]bool
	lastCopied      string
	lastCopiedHash  string
	copiedSinceMove bool // new local copy since last PC switch/arrival
}

func newClipboardManager() *clipboardManager {
	return &clipboardManager{ignoreSeq: map[uint32]bool{}}
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func (c *clipboardManager) run() {
	c.lastSeq = clipboardSeq()
	if txt, ok := getClipboardText(); ok && txt != "" {
		c.mu.Lock()
		c.history = []string{txt}
		c.lastCopied = txt
		c.lastCopiedHash = hashText(txt)
		c.mu.Unlock()
	}
	for {
		time.Sleep(300 * time.Millisecond)
		seq := clipboardSeq()
		if seq == c.lastSeq {
			continue
		}
		c.lastSeq = seq
		c.mu.Lock()
		ignore := c.ignoreSeq[seq]
		delete(c.ignoreSeq, seq)
		c.mu.Unlock()
		if ignore {
			continue
		}
		txt, ok := getClipboardText()
		if !ok || txt == "" {
			continue
		}
		c.mu.Lock()
		// dedupe: move to front
		out := []string{txt}
		for _, h := range c.history {
			if h != txt {
				out = append(out, h)
			}
		}
		if len(out) > 20 {
			out = out[:20]
		}
		c.history = out
		c.lastCopied = txt
		c.lastCopiedHash = hashText(txt)
		c.copiedSinceMove = true
		c.mu.Unlock()
	}
}

// setFromPeer puts transferred text on the clipboard for Ctrl+V without
// touching local history (2nd/3rd items stay this PC's own).
func (c *clipboardManager) setFromPeer(txt string) {
	if txt == "" {
		return
	}
	if setClipboardText(txt) {
		c.mu.Lock()
		c.ignoreSeq[clipboardSeq()] = true
		c.copiedSinceMove = false
		c.mu.Unlock()
		logf("clipboard: received text from other PC (%d chars)", len(txt))
	}
}

// takeForSwitch returns the last copied text if something new was copied
// since the last switch; otherwise "" (do not overwrite the other PC).
func (c *clipboardManager) takeForSwitch() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.copiedSinceMove || c.lastCopied == "" {
		return ""
	}
	c.copiedSinceMove = false
	return c.lastCopied
}

func (c *clipboardManager) markArrived() {
	c.mu.Lock()
	c.copiedSinceMove = false
	c.mu.Unlock()
}

// pasteItem pastes history[index] (0=latest,1=2nd,2=3rd) without reordering.
func (c *clipboardManager) pasteItem(index int) {
	c.mu.Lock()
	if index < 0 || index >= len(c.history) {
		c.mu.Unlock()
		return
	}
	txt := c.history[index]
	c.mu.Unlock()
	if index == 0 {
		sendShortcut(0x11, 'V')
		return
	}
	prev, _ := getClipboardText()
	if !setClipboardText(txt) {
		return
	}
	c.mu.Lock()
	c.ignoreSeq[clipboardSeq()] = true
	c.mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	sendShortcut(0x11, 'V')
	go func() {
		time.Sleep(300 * time.Millisecond)
		// restore previous clipboard so Ctrl+V stays the latest copy
		if cur, ok := getClipboardText(); ok && cur == txt && prev != "" {
			if setClipboardText(prev) {
				c.mu.Lock()
				c.ignoreSeq[clipboardSeq()] = true
				c.mu.Unlock()
			}
		}
	}()
}

func (c *clipboardManager) historyPreview() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.history))
	for i, h := range c.history {
		if len(h) > 80 {
			h = h[:80] + "…"
		}
		out[i] = h
	}
	return out
}
