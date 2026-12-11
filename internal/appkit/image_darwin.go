//go:build darwin

package appkit

import (
	"math"

	"github.com/paulourio/bqui/internal/objc"
)

// MaxImagePixels bounds an image RenderImage draws (64 MiB of RGBA).
const MaxImagePixels = 16 << 20

// RenderImage draws draw into a new image of size points at scale device
// pixels a point (a window's backingScaleFactor, or less to fit a cap),
// with the origin at the top left as on a Canvas, and returns it
// retained: Release it. draw uses the drawing calls of this package. Nil
// for an empty size or scale, or one whose pixels pass MaxImagePixels
// (lower the scale to fit). Main thread; one bitmap of size × scale²
// pixels.
func RenderImage(size Size, scale float64, draw func()) objc.ID {
	w, h := math.Ceil(size.Width*scale), math.Ceil(size.Height*scale)

	if !(scale > 0) || !(w >= 1 && h >= 1) || w*h > MaxImagePixels {
		return objc.Nil
	}

	rep := objc.Msg(objc.Msg(objc.Cls("NSBitmapImageRep"), "alloc"),
		"initWithBitmapDataPlanes:pixelsWide:pixelsHigh:bitsPerSample:samplesPerPixel:hasAlpha:isPlanar:colorSpaceName:bytesPerRow:bitsPerPixel:",
		uintptr(0), int64(w), int64(h), int64(8), int64(4), true, false,
		objc.String("NSCalibratedRGBColorSpace"), int64(0), int64(0))
	if rep == objc.Nil {
		return objc.Nil
	}

	// Tagged sRGB, as the colours drawn into it (RGB) are.
	srgb := objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace")
	if tagged := objc.Msg(rep, "bitmapImageRepByRetaggingWithColorSpace:", srgb); tagged != objc.Nil {
		objc.Release(rep)
		rep = objc.Retain(tagged)
	}

	defer objc.Release(rep) // the image keeps it

	objc.Msg(rep, "setSize:", size)

	return renderWithRep(size, rep, draw)
}

func renderWithRep(size Size, rep objc.ID, draw func()) objc.ID {
	// The context says it is flipped, as a Canvas is: text reads that to
	// draw upright under the flip below (it would draw upside down).
	ctxClass := objc.Cls("NSGraphicsContext")
	flipped := flippedGraphicsContext(ctxClass, rep)
	if flipped == objc.Nil {
		return objc.Nil
	}

	objc.Msg(ctxClass, "saveGraphicsState")
	defer objc.Msg(ctxClass, "restoreGraphicsState")

	objc.Msg(ctxClass, "setCurrentContext:", flipped)

	flip := objc.Msg(objc.Cls("NSAffineTransform"), "transform")
	objc.Msg(flip, "translateXBy:yBy:", 0.0, size.Height)
	objc.Msg(flip, "scaleXBy:yBy:", 1.0, -1.0)
	objc.Msg(flip, "concat")

	if draw != nil {
		draw()
	}

	img := objc.Msg(objc.Msg(objc.Cls("NSImage"), "alloc"), "initWithSize:", size)
	objc.Msg(img, "addRepresentation:", rep)

	return img
}

func flippedGraphicsContext(ctxClass, rep objc.ID) objc.ID {
	if ctxClass == objc.Nil || rep == objc.Nil {
		return objc.Nil
	}

	if !objc.Send[bool](rep, "isKindOfClass:", objc.Cls("NSBitmapImageRep")) {
		return objc.Nil
	}

	bmpCtx := objc.Msg(ctxClass, "graphicsContextWithBitmapImageRep:", rep)
	if bmpCtx == objc.Nil {
		return objc.Nil
	}

	cg := objc.Send[uintptr](bmpCtx, "CGContext")
	if cg == 0 {
		return objc.Nil
	}

	return objc.Msg(ctxClass, "graphicsContextWithCGContext:flipped:", cg, true)
}

// nsCompositingOperationSourceOver is NSCompositingOperationSourceOver.
const nsCompositingOperationSourceOver = 2

// DrawImage draws img into r of the current (flipped) view.
func DrawImage(img objc.ID, r Rect) {
	if img == objc.Nil {
		return
	}

	objc.Msg(img, "drawInRect:fromRect:operation:fraction:respectFlipped:hints:",
		r, Rect{}, uint64(nsCompositingOperationSourceOver), 1.0, true, objc.Nil)
}
