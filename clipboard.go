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
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
)

// Clipboard v0.2.1 (user design): AnsFlow keeps its OWN persistent store
// per PC (clipstore.go), synced with that PC's Windows clipboard history
// incl. pinned items surviving clear. Paste latest/2nd/3rd + Win+V popup
// paste FROM THE STORE. Between PCs only the latest copy syncs
// (switch-time text transfer).
type clipboardManager struct {
	mu              sync.Mutex
	lastSeq         uint32
	ignoreSeq       map[uint32]bool
	suppressUntil   time.Time // ignore clipboard changes we caused (paste set)
	lastCopied      string
	lastCopiedHash  string
	copiedSinceMove bool // new local copy since last PC switch/arrival

	storeMu     sync.Mutex
	store       []clipStoreItem
	hidden      map[string]bool // hashes hidden by user: never auto re-import
	lastSyncErr string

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

// run captures new copies into the store fast (Win32 clipboard) and
// tracks last copied text for switch-time transfer. Windows history
// sync runs alongside (syncLoop).
func (c *clipboardManager) run() {
	c.loadStore()
	go c.syncLoop()
	c.lastSeq = clipboardSeq()
	if txt, ok := getClipboardText(); ok && txt != "" {
		c.mu.Lock()
		c.lastCopied = txt
		c.lastCopiedHash = hashText(txt)
		c.mu.Unlock()
	}
	// No startup capture: only copies made while AnsFlow runs enter the
	// store, so pre-existing Windows history (incl. pinned items) stays out.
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
		c.captureCurrent()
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
		c.addFreshToStore(clipStoreItem{Kind: "text", Text: txt,
			Hash: clipHash("text", []byte(txt))})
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

// ---- Windows clipboard history via hidden PowerShell WinRT helper ----

type winClipItem struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // text | image | other
	Preview string `json:"preview"`
	Text    string `json:"text,omitempty"` // full text for store import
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
  if ($mode -eq 'clear') {
    # ClearHistory keeps Windows-pinned items.
    $okClear = $Clipboard::ClearHistory()
    Write-Output (@{ ok = [bool]$okClear } | ConvertTo-Json -Compress)
    exit 0
  }
  if ($mode -eq 'delete') {
    $done = $false
    foreach ($it in $items) {
      if ($it.Id -eq $env:ANSFLOW_CLIP_ID) {
        $done = Await ($Clipboard::DeleteItemFromHistoryAsync($it)) ([bool])
        break
      }
    }
    Write-Output (@{ ok = [bool]$done } | ConvertTo-Json -Compress)
    exit 0
  }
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
      # Image read routes, tried in order. PS5.1 wraps the stream as
      # __ComObject; DataReader ctor conversion failed on user PC
      # (v0.1.9 log). Route 1: explicit IInputStream cast. Route 2:
      # GetInputStreamAt(0). Route 3: compiled C# cast helper.
      $bytes = $null
      $routeErr = ''
      foreach ($route in 1,2,3) {
        try {
          if ($route -eq 1) {
            $reader = [Windows.Storage.Streams.DataReader]::new([Windows.Storage.Streams.IInputStream]$stream)
          } elseif ($route -eq 2) {
            $reader = [Windows.Storage.Streams.DataReader]::new($stream.GetInputStreamAt(0))
          } else {
            if (-not ('AnsFlowStream' -as [type])) {
              Add-Type -TypeDefinition @'
using System;
using Windows.Storage.Streams;
public static class AnsFlowStream {
  public static byte[] ReadAll(object o) {
    var s = (IRandomAccessStreamWithContentType)o;
    var r = new DataReader(s);
    r.LoadAsync((uint)s.Size).AsTask().Wait();
    var b = new byte[s.Size];
    r.ReadBytes(b);
    return b;
  }
}
'@ -ReferencedAssemblies @('System.Runtime.WindowsRuntime', 'C:\Windows\System32\WinMetadata\Windows.winmd')
            }
            $bytes = [AnsFlowStream]::ReadAll($stream)
          }
          if ($route -ne 3) {
            $size = [uint32]$stream.Size
            $null = Await ($reader.LoadAsync($size)) ([uint32])
            $buf = $reader.ReadBuffer($size)
            [Windows.Security.Cryptography.CryptographicBuffer]::CopyToByteArray($buf, [ref]$bytes)
          }
          if ($bytes -and $bytes.Length -gt 0) { break }
          $routeErr = $routeErr + " route$route empty;"
        } catch {
          $routeErr = $routeErr + " route$route " + $_.Exception.Message + ';'
          $bytes = $null
        }
      }
      if (-not $bytes -or $bytes.Length -eq 0) { throw ('image read failed:' + $routeErr) }
      [System.IO.File]::WriteAllBytes($env:ANSFLOW_CLIP_TMP, $bytes)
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
      $full = $txt
      if ($full.Length -gt 100000) { $full = $full.Substring(0, 100000) }
      if ($txt.Length -gt 200) { $txt = $txt.Substring(0, 200) }
      $out += @{ id = $it.Id; kind = 'text'; preview = $txt; text = $full }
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

// pasteItem pastes store[index] (0=latest, 1=2nd, 2=3rd), text or
// image, FROM THE ANSFLOW STORE — no per-paste Windows fetch. Clipboard
// is set with history-exclusion formats (order never changes), Ctrl+V,
// then the previous clipboard is restored after 2.5s in the background
// (Discord reads the clipboard late; the old 400ms restore made it
// paste the latest instead of the 2nd item — user log 2027-01-01).
// Restore is skipped if the user copied something new meanwhile.
func (c *clipboardManager) pasteItem(index int) {
	if index < 0 {
		return
	}
	if atomic.AddInt32(&c.pastePending, 1) > 4 {
		atomic.AddInt32(&c.pastePending, -1)
		logf("clipboard: paste queue full, dropping item %d", index+1)
		return
	}
	defer atomic.AddInt32(&c.pastePending, -1)
	c.pasteMu.Lock()
	defer c.pasteMu.Unlock()

	items := c.storeSnapshot()
	if index >= len(items) {
		logf("clipboard: paste item %d but store has %d items", index+1, len(items))
		if index == 0 {
			sendShortcut(0x11, 'V')
		}
		return
	}
	it := items[index]
	var content clipContent
	if it.Kind == "image" {
		if it.ImageFile == "" {
			logf("clipboard: paste item %d image not imported yet", index+1)
			return
		}
		data, err := os.ReadFile(filepath.Join(clipImageDir(), it.ImageFile))
		if err != nil {
			logf("clipboard: paste item %d image read failed: %v", index+1, err)
			return
		}
		if it.ImageKind == "dib" {
			content.dib = data
		} else {
			dib, derr := encodeDIB(data)
			if derr != nil {
				logf("clipboard: paste item %d image decode failed: %v", index+1, derr)
				return
			}
			content.dib = dib
			if it.ImageKind == "png" {
				content.png = data
			}
		}
	} else {
		txt := it.Text
		content.text = &txt
	}
	prev := snapshotClipboard()
	if !setClipboardExcluded(content) {
		logf("clipboard: paste item %d clipboard set failed", index+1)
		return
	}
	c.suppressOwnChange()
	seqAfter := clipboardSeq()
	time.Sleep(60 * time.Millisecond)
	sendShortcut(0x11, 'V')
	logf("clipboard: pasted store item %d (%s, order preserved)", index+1, it.Kind)
	go func() {
		time.Sleep(2500 * time.Millisecond)
		if clipboardSeq() == seqAfter {
			if setClipboardExcluded(prev) {
				c.suppressOwnChange()
			}
		}
	}()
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

// historyPreview is the popup list: AnsFlow store items, pin marked.
func (c *clipboardManager) historyPreview() []string {
	items := c.uiItems()
	out := make([]string, len(items))
	for i, it := range items {
		p := it.Preview
		if it.Pinned {
			p = "[Pinned] " + p
		}
		if len(p) > 80 {
			p = p[:80] + "…"
		}
		out[i] = p
	}
	return out
}
