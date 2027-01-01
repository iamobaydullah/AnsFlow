package main

// Embedded 2C logo -> HICON for tray/popup, so source-only GitHub
// builds (no .ico/.syso in repo) still show the orange logo.

import (
	"bytes"
	"encoding/base64"
	"image"
	_ "image/png"
	"syscall"
	"unsafe"
)

var (
	gdi32               = syscall.NewLazyDLL("gdi32.dll")
	pCreateBitmap       = proc(gdi32, "CreateBitmap")
	pCreateDIBSection   = proc(gdi32, "CreateDIBSection")
	pDeleteObject       = proc(gdi32, "DeleteObject")
	pCreateIconIndirect = proc(user32, "CreateIconIndirect")
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

func embeddedIcon() uintptr {
	raw, err := base64.StdEncoding.DecodeString(iconPNG64)
	if err != nil {
		return 0
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	bih := bitmapInfoHeader{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	var bits unsafe.Pointer
	hdc, _, _ := proc(user32, "GetDC").Call(0)
	colorBmp, _, _ := pCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bih)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	proc(user32, "ReleaseDC").Call(0, hdc)
	if colorBmp == 0 || bits == nil {
		return 0
	}
	px := unsafe.Slice((*byte)(bits), w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := (y*w + x) * 4
			px[i], px[i+1], px[i+2], px[i+3] = byte(bl>>8), byte(g>>8), byte(r>>8), byte(a>>8)
		}
	}
	mask, _, _ := pCreateBitmap.Call(uintptr(w), uintptr(h), 1, 1, 0)
	ii := iconInfo{FIcon: 1, HbmMask: mask, HbmColor: colorBmp}
	icon, _, _ := pCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	pDeleteObject.Call(colorBmp)
	pDeleteObject.Call(mask)
	return icon
}
