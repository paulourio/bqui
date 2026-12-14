//go:build darwin

package appkit

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// pngDPI reads the pixels per inch of a PNG's pHYs chunk (0: none).
func pngDPI(data []byte) float64 {
	const sig = 8

	for i := sig; i+8 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		typ := string(data[i+4 : i+8])

		if typ == "pHYs" && i+8+9 <= len(data) && data[i+8+8] == 1 { // unit: metre
			return float64(binary.BigEndian.Uint32(data[i+8:])) * 0.0254
		}

		i += 12 + n
	}

	return 0
}

// TestPasteImage encodes a 2× image off the main thread and reads both
// types back from the pasteboard: the PNG keeps its pixels, its colours
// and the 144 dpi that make it paste at its point size.
func TestPasteImage(t *testing.T) {
	var img objc.ID

	onMain(t, func() {
		img = RenderImage(Size{Width: 20, Height: 10}, 2, func() {
			FillRect(MakeRect(0, 0, 20, 10), RGB(1, 1, 1, 1))
			FillRect(MakeRect(0, 0, 10, 10), RGB(1, 0, 0, 1))
		})
	})

	if img == objc.Nil {
		t.Fatal("RenderImage returned nil")
	}

	type built struct {
		p   PasteImage
		err error
	}

	ch := make(chan built)

	go func() {
		p, err := NewPasteImage(img)
		ch <- built{p, err}
	}()

	b := <-ch
	if b.err != nil {
		t.Fatal(b.err)
	}

	size := b.p.Bytes()
	if size == 0 {
		t.Error("Bytes = 0 before Copy")
	}

	var pngData, tiffData []byte

	onMain(t, func() {
		defer objc.Release(img)

		CopyToPasteboard("-marker-")
		b.p.Copy()
		b.p.Copy() // a second Copy does nothing
		pngData, tiffData = PasteboardData(PasteboardPNG), PasteboardData(PasteboardTIFF)
	})

	if len(tiffData) == 0 {
		t.Error("no TIFF on the pasteboard")
	}

	m, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatalf("decode the pasteboard's PNG (%d bytes): %v", len(pngData), err)
	}

	if got := m.Bounds().Size(); got.X != 40 || got.Y != 20 {
		t.Errorf("PNG is %v pixels, want 40×20", got)
	}

	if dpi := pngDPI(pngData); dpi < 143 || dpi > 145 {
		t.Errorf("PNG resolution = %.1f dpi, want 144", dpi)
	}

	left, _, _, _ := m.At(5, 10).RGBA()
	_, rightG, _, _ := m.At(35, 10).RGBA()

	if left < 0xf000 || rightG < 0xf000 {
		t.Errorf("pixels: left red %#x, right green %#x; want a red half and a white half", left, rightG)
	}

	if b.p.Bytes() != size {
		t.Errorf("Bytes = %d after Copy, want the %d recorded when built", b.p.Bytes(), size)
	}

	if b.p.data.Load() != nil {
		t.Error("Copy kept its encodings: the PasteImage still holds them")
	}
}

// Bytes reads the size recorded when the image was built, never the
// encodings: after Drop released them on another goroutine, which frees
// both NSData objects, it still answers that size and messages no
// released object.
func TestPasteImageBytesAfterDrop(t *testing.T) {
	var img objc.ID

	onMain(t, func() {
		img = RenderImage(Size{Width: 8, Height: 8}, 1, func() { FillRect(MakeRect(0, 0, 8, 8), RGB(1, 0, 0, 1)) })
	})

	if img == objc.Nil {
		t.Fatal("RenderImage returned nil")
	}

	defer onMain(t, func() { objc.Release(img) })

	p, err := NewPasteImage(img)
	if err != nil {
		t.Fatal(err)
	}

	size := p.Bytes()
	if size == 0 {
		t.Fatal("Bytes = 0 for a built image")
	}

	var pngGone, tiffGone atomic.Bool

	d := p.data.Load()
	objc.WithPool(func() {
		objc.Tie(d.png, func() { pngGone.Store(true) })
		objc.Tie(d.tiff, func() { tiffGone.Store(true) })
	})

	done := make(chan struct{})

	go func() {
		defer close(done)

		objc.WithPool(p.Drop)
	}()
	<-done

	if !pngGone.Load() || !tiffGone.Load() {
		t.Errorf("after Drop: PNG freed %v, TIFF freed %v; want both freed", pngGone.Load(), tiffGone.Load())
	}

	if got := p.Bytes(); got != size {
		t.Errorf("Bytes after Drop = %d, want the %d recorded when built", got, size)
	}
}

// TestPasteImageNoBitmap: an image without a bitmap is an error, and the
// pasteboard keeps what it had; a dropped image copies nothing.
func TestPasteImageNoBitmap(t *testing.T) {
	var got string

	onMain(t, func() {
		empty := objc.Msg(objc.Msg(objc.Cls("NSImage"), "alloc"), "initWithSize:", Size{Width: 4, Height: 4})
		defer objc.Release(empty)

		if _, err := NewPasteImage(empty); err == nil {
			t.Error("NewPasteImage of an image without a bitmap: no error")
		}

		img := RenderImage(Size{Width: 4, Height: 4}, 1, func() {})
		defer objc.Release(img)

		p, err := NewPasteImage(img)
		if err != nil {
			t.Error(err)

			return
		}

		CopyToPasteboard("-kept-")
		p.Drop()
		p.Copy()
		p.Drop()

		got = PasteboardString()
	})

	if got != "-kept-" {
		t.Errorf("pasteboard = %q after Drop and Copy, want -kept-", got)
	}
}

// TestPasteboardDataCap verifies PasteboardData returns payloads within
// MaxPasteboardBytes and rejects payloads exceeding the cap.
func TestPasteboardDataCap(t *testing.T) {
	const uti = "com.bqui.test.pasteboard-cap"

	var under, over []byte

	onMain(t, func() {
		pb := objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard")
		typ := objc.String(uti)

		small := objc.Msg(objc.Cls("NSMutableData"), "dataWithLength:", uint64(64))
		objc.Msg(pb, "clearContents")
		objc.Send[bool](pb, "setData:forType:", small, typ)
		under = PasteboardData(uti)

		huge := objc.Msg(objc.Cls("NSMutableData"), "dataWithLength:", uint64(MaxPasteboardBytes+1))
		objc.Msg(pb, "clearContents")
		objc.Send[bool](pb, "setData:forType:", huge, typ)
		over = PasteboardData(uti)

		objc.Msg(pb, "clearContents")
	})

	if len(under) != 64 {
		t.Errorf("under-cap PasteboardData len = %d, want 64", len(under))
	}

	if over != nil {
		t.Errorf("over-cap PasteboardData len = %d, want nil", len(over))
	}
}

// PasteboardString refuses text over the cap with a warning naming it,
// before copying it; text at the cap arrives whole (control). It used to
// copy any length.
func TestPasteboardStringCap(t *testing.T) {
	const limit = 64

	var warn bytes.Buffer

	origLimit, origOut := pasteboardLimit, pasteWarnOut
	pasteboardLimit, pasteWarnOut = limit, &warn

	t.Cleanup(func() { pasteboardLimit, pasteWarnOut = origLimit, origOut })

	var atCap, overUnits, overBytes string

	onMain(t, func() {
		CopyToPasteboard(strings.Repeat("x", limit))
		atCap = PasteboardString()

		CopyToPasteboard(strings.Repeat("x", limit+1)) // over in UTF-16 units
		overUnits = PasteboardString()

		CopyToPasteboard(strings.Repeat("é", limit/2+1)) // 33 units, 66 bytes
		overBytes = PasteboardString()
	})

	if atCap != strings.Repeat("x", limit) {
		t.Errorf("text at the cap: got %d bytes, want %d", len(atCap), limit)
	}

	if overUnits != "" || overBytes != "" {
		t.Errorf("text over the cap: got %d and %d bytes, want none", len(overUnits), len(overBytes))
	}

	if w := warn.String(); strings.Count(w, "MaxPasteboardBytes") != 2 || !strings.Contains(w, "65 > 64") || !strings.Contains(w, "66 > 64") {
		t.Errorf("warnings = %q, want one per refused text with its size and the cap", w)
	}
}
