//go:build darwin

package appkit

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// MaxPasteboardBytes caps bytes copied out of NSPasteboard by PasteboardData
// (32 MiB, matching app.MaxCopyBytes) so an untrusted external pasteboard item
// cannot exhaust memory.
const MaxPasteboardBytes = 32 << 20

// Pasteboard types of an image: PNG for current apps (and what a
// screenshot copied with ⌃⇧⌘4 puts there), TIFF for older Cocoa apps
// that read only NSImage's own type.
const (
	PasteboardPNG  = "public.png"
	PasteboardTIFF = "public.tiff"
)

// nsTIFFCompressionLZW is NSTIFFCompressionLZW: lossless, and a chart's
// flat colours shrink well under it.
const nsTIFFCompressionLZW = 5

var errNoImageBitmap = errors.New("appkit: image has no bitmap to copy")

// PasteImage is an image for the general pasteboard, encoded as PNG and
// TIFF off the main thread (NewPasteImage). Copy puts both on the
// pasteboard as one item and Drop discards them; the first of them
// releases the data.
type PasteImage struct {
	data *atomic.Pointer[imageData]
	size int // the encodings' bytes, recorded when built
}

// imageData holds the retained encodings.
type imageData struct{ png, tiff objc.ID }

// NewPasteImage encodes img, an NSImage from RenderImage, as PNG and TIFF
// on the calling goroutine: work proportional to its pixels, kept off the
// main thread. Nothing else may change img meanwhile; the caller keeps
// its reference. The encodings keep the image's point size, so a 2×
// image pastes at its on-screen size (144 dpi).
func NewPasteImage(img objc.ID) (PasteImage, error) {
	var (
		d   imageData
		err error
	)

	objc.WithPool(func() {
		rep := objc.Msg(objc.Msg(img, "representations"), "firstObject")
		if rep == objc.Nil || !objc.Send[bool](rep, "isKindOfClass:", objc.Cls("NSBitmapImageRep")) {
			err = errNoImageBitmap

			return
		}

		png := objc.Msg(rep, "representationUsingType:properties:",
			bitmapImageFileTypePNG, objc.Msg(objc.Cls("NSDictionary"), "dictionary"))
		tiff := objc.Msg(rep, "TIFFRepresentationUsingCompression:factor:", uint64(nsTIFFCompressionLZW), float32(0))

		if png == objc.Nil || tiff == objc.Nil {
			err = errPNGEncoding

			return
		}

		d = imageData{png: objc.Retain(png), tiff: objc.Retain(tiff)}
	})

	if err != nil {
		return PasteImage{}, err
	}

	size := int(objc.Send[uint64](d.png, "length") + objc.Send[uint64](d.tiff, "length")) //nolint:gosec // NSData lengths fit an int
	p := PasteImage{data: new(atomic.Pointer[imageData]), size: size}
	p.data.Store(&d)

	return p, nil
}

// take returns the data and leaves the PasteImage empty.
func (p PasteImage) take() *imageData {
	if p.data == nil {
		return nil
	}

	return p.data.Swap(nil)
}

// Bytes is the size of the encodings as built (status messages, tests).
// It reads the size recorded then, never the data, so it is safe on any
// thread, also while or after Copy or Drop releases the data.
func (p PasteImage) Bytes() int { return p.size }

// Copy replaces the general pasteboard's contents with the image as PNG
// and TIFF (main thread) and releases the data. A PasteImage copies
// once; later calls do nothing.
func (p PasteImage) Copy() {
	d := p.take()
	if d == nil {
		return
	}

	defer d.release()

	pb := objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard")
	objc.Msg(pb, "clearContents")
	objc.Send[bool](pb, "setData:forType:", d.png, objc.String(PasteboardPNG))
	objc.Send[bool](pb, "setData:forType:", d.tiff, objc.String(PasteboardTIFF))
}

// Drop releases the image without touching the pasteboard (any thread).
func (p PasteImage) Drop() {
	if d := p.take(); d != nil {
		d.release()
	}
}

func (d *imageData) release() {
	objc.Release(d.png)
	objc.Release(d.tiff)
}

// PasteboardData returns a copy of the general pasteboard's data of type
// uti (nil when it has none or when the payload exceeds MaxPasteboardBytes).
// Main thread; O(data).
func PasteboardData(uti string) []byte {
	var out []byte

	objc.WithPool(func() {
		pb := objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard")

		d := objc.Msg(pb, "dataForType:", objc.String(uti))
		if d == objc.Nil {
			return
		}

		n := objc.Send[uint64](d, "length")
		if n > pasteboardLimit {
			_, _ = fmt.Fprintf(pasteWarnOut, "bqui: appkit: pasteboard data for %q exceeds cap (%d > %d bytes)\n", uti, n, pasteboardLimit)

			return
		}

		out = dataBytes(d, n)
	})

	return out
}

// dataBytes copies the n bytes of NSData d into Go memory.
func dataBytes(d objc.ID, n uint64) []byte {
	out := make([]byte, n)

	if n > 0 {
		var pin runtime.Pinner

		pin.Pin(&out[0])
		defer pin.Unpin()

		objc.Msg(d, "getBytes:length:", uintptr(unsafe.Pointer(&out[0])), n)
	}

	return out
}

// PasteboardChanges is the general pasteboard's change count: it grows
// with every write, from any app.
func PasteboardChanges() int64 {
	return objc.Send[int64](objc.Msg(objc.Cls("NSPasteboard"), "generalPasteboard"), "changeCount")
}

// DrawAs runs draw with v's effective appearance as the current drawing
// appearance, so that dynamic system colours resolve as they do on
// screen when drawing outside v's drawRect: (into RenderImage, say).
// Main thread.
func DrawAs(v objc.ID, draw func()) {
	cls := objc.Cls("NSAppearance")
	prev := objc.Retain(objc.Msg(cls, "currentAppearance"))

	defer func() {
		objc.Msg(cls, "setCurrentAppearance:", prev)
		objc.Release(prev)
	}()

	objc.Msg(cls, "setCurrentAppearance:", objc.Msg(v, "effectiveAppearance"))
	draw()
}
