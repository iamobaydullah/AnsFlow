package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
)

// Clipboard: WINDOWS clipboard history is the single source for paste
// latest/2nd/3rd, the Win+V popup list and the settings preview (text and
// image items). AnsFlow keeps no history of its own; it only tracks the
// last copied TEXT for the switch-time transfer to the other PC.
type clipboardManager struct {
	mu              sync.Mutex
	lastSeq         uint32
	ignoreSeq       map[uint32]bool
	suppressUntil   time.Time // ignore clipboard changes we caused (paste set)
	lastCopied      string
	lastCopiedHash  string
	copiedSinceMove bool // new local copy since last PC switch/arrival

	cacheMu    sync.Mutex
	cacheItems []winClipItem
	cacheAt    time.Time

	pasteMu      sync.Mutex // serializes paste actions in press order
	pastePending int32      // queued+running pastes, capped
}

func newClipboardManager() *clipboardManager {
	return &clipboardManager{ignoreSeq: map[uint32]bool{}}
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

// run tracks the last copied text only (for switch-time transfer).
func (c *clipboardManager) run() {
	c.lastSeq = clipboardSeq()
	if txt, ok := getClipboardText(); ok && txt != "" {
		c.mu.Lock()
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
		c.lastCopiedHash = hashText(txt)
		c.copiedSinceMove = true
		c.mu.Unlock()
	}
}

// setFromPeer puts transferred text on the clipboard for Ctrl+V.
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
		c.invalidateCache()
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

// ---- Windows clipboard history via hidden PowerShell WinRT helper ----

type winClipItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // text | image | other
	Preview string `json:"preview"`
}

// The helper reads ANSFLOW_CLIP_MODE (list|get), ANSFLOW_CLIP_INDEX,
// ANSFLOW_CLIP_ID, ANSFLOW_CLIP_KIND from the environment (no quoting
// issues) and prints one JSON line: {"ok":true,"items":[...]} or
// {"ok":false,"error":"..."}.
const winClipScript = `
$ErrorActionPreference = 'Stop'
try {
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  $null = [Windows.ApplicationModel.DataTransfer.Clipboard, Windows.ApplicationModel.DataTransfer, ContentType=WindowsRuntime]
  $null = [Windows.ApplicationModel.DataTransfer.DataPackage, Windows.ApplicationModel.DataTransfer, ContentType=WindowsRuntime]
  $null = [Windows.ApplicationModel.DataTransfer.StandardDataFormats, Windows.ApplicationModel.DataTransfer, ContentType=WindowsRuntime]
  $null = [Windows.Storage.Streams.RandomAccessStreamReference, Windows.Storage.Streams, ContentType=WindowsRuntime]
  $null = [Windows.ApplicationModel.DataTransfer.DataPackageOperation, Windows.ApplicationModel.DataTransfer, ContentType=WindowsRuntime]
  $null = [Windows.ApplicationModel.DataTransfer.ClipboardHistoryItemsResult, Windows.ApplicationModel.DataTransfer, ContentType=WindowsRuntime]
  $null = [Windows.Storage.Streams.IRandomAccessStreamWithContentType, Windows.Storage.Streams, ContentType=WindowsRuntime]
  $null = [Windows.Storage.Streams.IInputStream, Windows.Storage.Streams, ContentType=WindowsRuntime]
  $null = [Windows.Storage.Streams.DataReader, Windows.Storage.Streams, ContentType=WindowsRuntime]
  $null = [Windows.Security.Cryptography.CryptographicBuffer, Windows.Security.Cryptography, ContentType=WindowsRuntime]
  function Await($op, $type) {
    $m = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
      $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
      $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1'
    } | Select-Object -First 1
    $task = $m.MakeGenericMethod($type).Invoke($null, @($op))
    $task.Wait()
    return $task.Result
  }
  $Clipboard = [Windows.ApplicationModel.DataTransfer.Clipboard]
  $Formats = [Windows.ApplicationModel.DataTransfer.StandardDataFormats]
  if (-not $Clipboard::IsHistoryEnabled()) {
    Write-Output '{"ok":false,"error":"clipboard history is disabled in Windows Settings"}'
    exit 0
  }
  $res = Await ($Clipboard::GetHistoryItemsAsync()) ([Windows.ApplicationModel.DataTransfer.ClipboardHistoryItemsResult, Windows.ApplicationModel.DataTransfer, ContentType=WindowsRuntime])
  if ("$($res.Status)" -ne 'Success') {
    Write-Output ('{"ok":false,"error":"history status ' + $res.Status + '"}')
    exit 0
  }
  # Materialize to a plain PowerShell array FIRST. $res.Items is a WinRT
  # IVectorView: $res.Items.Count enumerates every item and returns an
  # array of 1s in PS5.1 (user log: "Could not compare 0 to 1 1 1...").
  $items = @($res.Items)
  $mode = $env:ANSFLOW_CLIP_MODE
  if ($mode -eq 'get') {
    $item = $null
    if ($env:ANSFLOW_CLIP_ID) {
      foreach ($it in $items) { if ($it.Id -eq $env:ANSFLOW_CLIP_ID) { $item = $it; break } }
    }
    if ($null -eq $item) {
      $idx = [int]$env:ANSFLOW_CLIP_INDEX
      if ($idx -lt 0 -or $idx -ge $items.Count) {
        Write-Output '{"ok":false,"error":"history index out of range"}'
        exit 0
      }
      $item = $items[$idx]
    }
    # Return the item CONTENT only. Go sets the clipboard itself with
    # history-exclusion formats, so pasting never reorders history
    # (SetHistoryItemAsContent/SetContent moved the item to 1st place).
    $view = $item.Content
    if ($view.Contains($Formats::Bitmap) -and ($env:ANSFLOW_CLIP_KIND -eq 'image' -or -not $view.Contains($Formats::Text))) {
      $ref = Await ($view.GetBitmapAsync()) ([Windows.Storage.Streams.RandomAccessStreamReference, Windows.Storage.Streams, ContentType=WindowsRuntime])
      $stream = Await ($ref.OpenReadAsync()) ([Windows.Storage.Streams.IRandomAccessStreamWithContentType, Windows.Storage.Streams, ContentType=WindowsRuntime])
      # Read via DataReader, not AsStreamForRead: the single-arg extension
      # overload does not resolve in PS5.1 (user log: "Cannot find an
      # overload for AsStreamForRead and the argument count: 1").
      try {
        $reader = [Windows.Storage.Streams.DataReader]::new($stream)
        try {
          $size = [uint32]$stream.Size
          $null = Await ($reader.LoadAsync($size)) ([uint32])
          $buf = $reader.ReadBuffer($size)
          $bytes = $null
          [Windows.Security.Cryptography.CryptographicBuffer]::CopyToByteArray($buf, [ref]$bytes)
          [System.IO.File]::WriteAllBytes($env:ANSFLOW_CLIP_TMP, $bytes)
        } catch { throw }
      } catch { throw }
      # No Dispose/Close on WinRT COM objects: PS5.1 wraps them as
      # __ComObject without Dispose (user log v0.1.8) and cleanup
      # failure must never fail the get. Process exits right after.
      Write-Output (@{ ok = $true; kind = 'image'; path = $env:ANSFLOW_CLIP_TMP } | ConvertTo-Json -Compress)
    } elseif ($view.Contains($Formats::Text)) {
      $txt = Await ($view.GetTextAsync()) ([string])
      Write-Output (@{ ok = $true; kind = 'text'; text = $txt } | ConvertTo-Json -Compress)
    } else {
      Write-Output '{"ok":false,"error":"history item has no text or image"}'
    }
    exit 0
  }
  $out = @()
  foreach ($it in $items) {
    $view = $it.Content
    if ($view.Contains($Formats::Text)) {
      $txt = Await ($view.GetTextAsync()) ([string])
      if ($txt.Length -gt 200) { $txt = $txt.Substring(0, 200) }
      $out += @{ id = $it.Id; kind = 'text'; preview = $txt }
    } elseif ($view.Contains($Formats::Bitmap)) {
      $out += @{ id = $it.Id; kind = 'image'; preview = '[Image]' }
    } else {
      $out += @{ id = $it.Id; kind = 'other'; preview = '[Other]' }
    }
  }
  Write-Output (@{ ok = $true; items = @($out) } | ConvertTo-Json -Compress -Depth 4)
} catch {
  $msg = ($_.Exception.Message -replace '["\\]', ' ')
  Write-Output ('{"ok":false,"error":"' + $msg + '"}')
}
`

func encodePS(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

type winClipResult struct {
	OK    bool          `json:"ok"`
	Error string        `json:"error"`
	Items []winClipItem `json:"items"`
	Kind  string        `json:"kind"` // get mode: text | image
	Text  string        `json:"text"`
	Path  string        `json:"path"` // get mode image: temp file with image bytes
}

func parseWinClipResult(out []byte) (*winClipResult, error) {
	// Helper prints exactly one JSON line; tolerate stray lines around it.
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var r winClipResult
		if err := json.Unmarshal([]byte(line), &r); err == nil {
			return &r, nil
		}
	}
	return nil, fmt.Errorf("no JSON in helper output: %.200s", string(out))
}

// runWinClip runs the hidden PowerShell helper with a hard timeout.
func runWinClip(mode string, index int, id, kind, tmpPath string) (*winClipResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePS(winClipScript))
	cmd.Env = append(os.Environ(),
		"ANSFLOW_CLIP_MODE="+mode,
		fmt.Sprintf("ANSFLOW_CLIP_INDEX=%d", index),
		"ANSFLOW_CLIP_ID="+id,
		"ANSFLOW_CLIP_KIND="+kind,
		"ANSFLOW_CLIP_TMP="+tmpPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v (stderr: %.200s)", err, stderr.String())
	}
	return parseWinClipResult(stdout.Bytes())
}

func (c *clipboardManager) invalidateCache() {
	c.cacheMu.Lock()
	c.cacheAt = time.Time{}
	c.cacheMu.Unlock()
}

// windowsItems returns Windows clipboard history items, newest first,
// cached briefly so popup/settings don't spawn PowerShell repeatedly.
// Fallback: current clipboard text as the only item.
func (c *clipboardManager) windowsItems() []winClipItem {
	c.cacheMu.Lock()
	if time.Since(c.cacheAt) < 2500*time.Millisecond && c.cacheItems != nil {
		items := c.cacheItems
		c.cacheMu.Unlock()
		return items
	}
	c.cacheMu.Unlock()

	res, err := runWinClip("list", 0, "", "", "")
	var items []winClipItem
	switch {
	case err != nil:
		logf("winclip: history list failed: %v", err)
	case !res.OK:
		logf("winclip: history unavailable: %s", res.Error)
	default:
		items = res.Items
	}
	if items == nil {
		// History disabled/empty/unavailable: current clipboard text only.
		if txt, ok := getClipboardText(); ok && txt != "" {
			preview := txt
			if len(preview) > 200 {
				preview = preview[:200]
			}
			items = []winClipItem{{Kind: "text", Preview: preview}}
		} else {
			items = []winClipItem{}
		}
	}
	c.cacheMu.Lock()
	c.cacheItems = items
	c.cacheAt = time.Now()
	c.cacheMu.Unlock()
	return items
}

// pasteItem pastes Windows clipboard history[index] (0=latest, 1=2nd,
// 2=3rd), text or image, into the foreground app WITHOUT reordering
// history: the helper returns the item content, Go sets the clipboard
// with history-exclusion formats, sends Ctrl+V, then restores the
// previous clipboard (also excluded). Paste latest goes through the
// same path for consistency; the excluded set cannot reorder either.
func (c *clipboardManager) pasteItem(index int) {
	if index < 0 {
		return
	}
	// Serialize: helper fetch takes ~1s; without this, keys pressed in
	// sequence interleave and mapping looks shifted (user v0.1.8).
	if atomic.AddInt32(&c.pastePending, 1) > 4 {
		atomic.AddInt32(&c.pastePending, -1)
		logf("winclip: paste queue full, dropping item %d", index+1)
		return
	}
	defer atomic.AddInt32(&c.pastePending, -1)
	c.pasteMu.Lock()
	defer c.pasteMu.Unlock()
	id, kind := "", ""
	c.cacheMu.Lock()
	if time.Since(c.cacheAt) < 2500*time.Millisecond && index < len(c.cacheItems) {
		id = c.cacheItems[index].ID
		kind = c.cacheItems[index].Kind
	}
	c.cacheMu.Unlock()

	tmp, err := os.CreateTemp("", "ansflow-clip-*.bin")
	tmpPath := ""
	if err == nil {
		tmpPath = tmp.Name()
		tmp.Close()
		defer os.Remove(tmpPath)
	}
	res, err := runWinClip("get", index, id, kind, tmpPath)
	if err != nil || !res.OK {
		reason := ""
		if err != nil {
			reason = err.Error()
		} else {
			reason = res.Error
		}
		logf("winclip: paste item %d failed: %s", index+1, reason)
		if index == 0 {
			sendShortcut(0x11, 'V') // latest = current clipboard anyway
		}
		return
	}
	var content clipContent
	if res.Kind == "image" {
		data, rerr := os.ReadFile(res.Path)
		if rerr != nil {
			logf("winclip: paste item %d image read failed: %v", index+1, rerr)
			return
		}
		dib, derr := encodeDIB(data)
		if derr != nil {
			logf("winclip: paste item %d image decode failed: %v", index+1, derr)
			return
		}
		content.dib = dib
		if len(data) > 8 && string(data[1:4]) == "PNG" {
			content.png = data
		}
	} else {
		content.text = &res.Text
	}
	prev := snapshotClipboard()
	if !setClipboardExcluded(content) {
		logf("winclip: paste item %d clipboard set failed", index+1)
		return
	}
	c.suppressOwnChange()
	seqAfter := clipboardSeq()
	time.Sleep(60 * time.Millisecond)
	sendShortcut(0x11, 'V')
	logf("winclip: pasted Windows history item %d (order preserved)", index+1)
	time.Sleep(400 * time.Millisecond)
	if clipboardSeq() == seqAfter {
		if setClipboardExcluded(prev) {
			c.suppressOwnChange()
		} else {
			logf("winclip: restore previous clipboard failed")
		}
	} // else user copied something new meanwhile; leave it
}

func (c *clipboardManager) suppressOwnChange() {
	c.mu.Lock()
	c.ignoreSeq[clipboardSeq()] = true
	c.suppressUntil = time.Now().Add(2 * time.Second)
	c.mu.Unlock()
}

// encodeDIB converts PNG/JPEG/GIF bytes to a CF_DIB payload
// (BITMAPINFOHEADER + 32bpp BGRA, bottom-up).
func encodeDIB(data []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("empty image")
	}
	out := make([]byte, 40+w*h*4)
	le := binary.LittleEndian
	le.PutUint32(out[0:], 40)             // biSize
	le.PutUint32(out[4:], uint32(w))      // biWidth
	le.PutUint32(out[8:], uint32(h))      // biHeight positive = bottom-up
	le.PutUint16(out[12:], 1)             // biPlanes
	le.PutUint16(out[14:], 32)            // biBitCount
	le.PutUint32(out[16:], 0)             // biCompression BI_RGB
	le.PutUint32(out[20:], uint32(w*h*4)) // biSizeImage
	for y := 0; y < h; y++ {
		srcY := b.Min.Y + (h - 1 - y)
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, srcY)).(color.NRGBA)
			o := 40 + (y*w+x)*4
			out[o], out[o+1], out[o+2], out[o+3] = c.B, c.G, c.R, c.A
		}
	}
	return out, nil
}

// historyPreview is the settings-page / popup list: Windows history items.
func (c *clipboardManager) historyPreview() []string {
	items := c.windowsItems()
	out := make([]string, len(items))
	for i, it := range items {
		p := it.Preview
		if it.Kind == "image" {
			p = "[Image]"
		}
		if len(p) > 80 {
			p = p[:80] + "…"
		}
		out[i] = p
	}
	return out
}
