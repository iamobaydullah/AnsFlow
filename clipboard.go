package main

import (
	"sync"
	"time"
)

// Clipboard v0.3.0 (user decision 2027-01-01): no AnsFlow clipboard.
// Copy/paste and Win+V are plain Windows. AnsFlow only remembers the
// last copied TEXT so it can hand it to the other PC at switch time
// (no continuous sync, no files, no images, no history).
type clipboardManager struct {
	mu              sync.Mutex
	lastSeq         uint32
	ignoreSeq       map[uint32]bool
	suppressUntil   time.Time // ignore the change we caused (peer text)
	lastCopied      string
	copiedSinceMove bool // new local copy since last PC switch/arrival
}

func newClipboardManager() *clipboardManager {
	return &clipboardManager{ignoreSeq: map[uint32]bool{}}
}

// run tracks the last copied text for switch-time transfer only.
func (c *clipboardManager) run() {
	c.lastSeq = clipboardSeq()
	if txt, ok := getClipboardText(); ok && txt != "" {
		c.mu.Lock()
		c.lastCopied = txt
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
		ignore := c.ignoreSeq[seq] || time.Now().Before(c.suppressUntil)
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
		c.lastCopied = txt
		c.copiedSinceMove = true
		c.mu.Unlock()
	}
}

// setFromPeer puts transferred text on the Windows clipboard for Ctrl+V.
func (c *clipboardManager) setFromPeer(txt string) {
	if txt == "" {
		return
	}
	if setClipboardText(txt) {
		c.mu.Lock()
		c.ignoreSeq[clipboardSeq()] = true
		c.suppressUntil = time.Now().Add(2 * time.Second)
		c.copiedSinceMove = false
		c.mu.Unlock()
		logf("clipboard: received latest copy from other PC (%d chars)", len(txt))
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
