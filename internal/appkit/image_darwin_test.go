//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// An image drawn at scale 2 has twice the pixels a side, and its top
// left in drawing coordinates is the top left of the bitmap.
func TestRenderImage(t *testing.T) {
	onMain(t, func() {
		red := RGB(1, 0, 0, 1)
		img := RenderImage(Size{Width: 20, Height: 10}, 2, func() {
			FillRect(MakeRect(0, 0, 10, 5), red) // the top left quarter
		})

		if img == objc.Nil {
			t.Error("no image")

			return
		}

		defer objc.Release(img)

		if sz := objc.Send[Size](img, "size"); sz != (Size{Width: 20, Height: 10}) {
			t.Errorf("size %+v", sz)
		}

		rep := objc.Msg(objc.Msg(img, "representations"), "firstObject")
		if w, h := objc.Send[int64](rep, "pixelsWide"), objc.Send[int64](rep, "pixelsHigh"); w != 40 || h != 20 {
			t.Errorf("pixels %d × %d, want 40 × 20", w, h)
		}

		alpha := func(x, y int64) float64 {
			return objc.Send[float64](objc.Msg(rep, "colorAtX:y:", x, y), "alphaComponent")
		}

		// colorAtX:y: counts rows from the top.
		if alpha(5, 5) < 0.99 || alpha(19, 9) < 0.99 {
			t.Errorf("top left not filled: alpha %v, %v", alpha(5, 5), alpha(19, 9))
		}

		if alpha(30, 5) > 0.01 || alpha(5, 15) > 0.01 || alpha(20, 10) > 0.01 {
			t.Errorf("filled outside the rect: alpha %v (right), %v (below), %v (corner)", alpha(30, 5), alpha(5, 15), alpha(20, 10))
		}
	})
}

// Sizes without pixels, or past MaxImagePixels, give no image.
func TestRenderImageBounds(t *testing.T) {
	onMain(t, func() {
		drawn := 0
		draw := func() { drawn++ }

		for _, sz := range []Size{{Width: 0, Height: 10}, {Width: 10, Height: -1}, {Width: 4097, Height: 4096}} {
			if img := RenderImage(sz, 1, draw); img != objc.Nil {
				objc.Release(img)
				t.Errorf("image for %+v", sz)
			}
		}

		if img := RenderImage(Size{Width: 10, Height: 10}, 0, draw); img != objc.Nil {
			objc.Release(img)
			t.Error("image at scale 0")
		}

		// Control: just under the cap.
		img := RenderImage(Size{Width: 4096, Height: 4096}, 1, draw)
		if img == objc.Nil || drawn != 1 {
			t.Errorf("no image at the cap (drawn %d)", drawn)
		}

		objc.Release(img)

		// Past the cap at 1×, under it at a lower scale: fewer pixels
		// than points.
		img = RenderImage(Size{Width: 8192, Height: 4096}, 0.5, draw)
		rep := objc.Msg(objc.Msg(img, "representations"), "firstObject")

		if img == objc.Nil || objc.Send[int64](rep, "pixelsWide") != 4096 || objc.Send[Size](img, "size").Width != 8192 {
			t.Errorf("half-scale image: %v", img != objc.Nil)
		}

		objc.Release(img)
	})
}

// Text drawn into an image stands upright: the context is flipped like
// a Canvas, so an underscore's ink sits low in its box, as on screen.
func TestRenderImageTextUpright(t *testing.T) {
	onMain(t, func() {
		var flipped bool

		img := RenderImage(Size{Width: 40, Height: 40}, 1, func() {
			flipped = objc.Send[bool](objc.Msg(objc.Cls("NSGraphicsContext"), "currentContext"), "isFlipped")
			DrawText("_", MakeRect(0, 0, 40, 40), SystemFont(30, WeightRegular, false), RGB(0, 0, 0, 1))
		})

		if img == objc.Nil {
			t.Error("no image")

			return
		}

		defer objc.Release(img)

		if !flipped {
			t.Error("the drawing context is not flipped")
		}

		rep := objc.Msg(objc.Msg(img, "representations"), "firstObject")

		var top, bottom float64

		for y := range int64(40) {
			for x := range int64(40) {
				a := objc.Send[float64](objc.Msg(rep, "colorAtX:y:", x, y), "alphaComponent")
				if y < 20 {
					top += a
				} else {
					bottom += a
				}
			}
		}

		if bottom <= 0 || top >= bottom {
			t.Errorf("underscore ink: top half %.1f, bottom half %.1f; want it in the bottom half", top, bottom)
		}
	})
}

// RenderImage draws nothing without a CGContext, and restores the
// graphics context when draw panics.
func TestRenderImageWithoutContextOrAfterPanic(t *testing.T) {
	onMain(t, func() {
		ctxClass := objc.Cls("NSGraphicsContext")
		if got := flippedGraphicsContext(ctxClass, objc.Nil); got != objc.Nil {
			t.Errorf("flippedGraphicsContext(nil) = %#x, want Nil", got)
		}

		plainRep := objc.New("NSImageRep")
		defer objc.Release(plainRep)
		if img := renderWithRep(Size{Width: 16, Height: 16}, plainRep, func() {
			t.Fatal("draw ran despite nil CGContext")
		}); img != objc.Nil {
			objc.Release(img)
			t.Errorf("renderWithRep(NSImageRep) = %#x, want Nil", img)
		}

		before := objc.Msg(ctxClass, "currentContext")
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Error("expected panic from draw")
				}
			}()
			img := RenderImage(Size{Width: 16, Height: 16}, 1, func() {
				panic("draw boom")
			})
			if img != objc.Nil {
				objc.Release(img)
			}
		}()

		if after := objc.Msg(ctxClass, "currentContext"); after != before {
			t.Errorf("NSGraphicsContext.currentContext after panicking RenderImage = %#x, want %#x", after, before)
		}
	})
}
