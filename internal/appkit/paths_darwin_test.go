//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

const bitmapSide = 100

// drawBitmap runs draw into a fresh 100×100 sRGB bitmap (y up, as an
// unflipped context) and returns it.
func drawBitmap(t *testing.T, draw func()) objc.ID {
	t.Helper()

	rep := objc.Msg(objc.Msg(objc.Cls("NSBitmapImageRep"), "alloc"),
		"initWithBitmapDataPlanes:pixelsWide:pixelsHigh:bitsPerSample:samplesPerPixel:hasAlpha:isPlanar:colorSpaceName:bytesPerRow:bitsPerPixel:",
		objc.Nil, int64(bitmapSide), int64(bitmapSide), int64(8), int64(4), true, false,
		objc.String("NSCalibratedRGBColorSpace"), int64(0), int64(0))
	if rep == objc.Nil {
		t.Error("no bitmap")

		return objc.Nil
	}

	t.Cleanup(func() { objc.Release(rep) })

	ctx := objc.Msg(objc.Cls("NSGraphicsContext"), "graphicsContextWithBitmapImageRep:", rep)
	gc := objc.Cls("NSGraphicsContext")
	objc.Msg(gc, "saveGraphicsState")
	objc.Msg(gc, "setCurrentContext:", ctx)
	FillRect(MakeRect(0, 0, bitmapSide, bitmapSide), RGB(1, 1, 1, 1))
	draw()
	objc.Msg(ctx, "flushGraphics")
	objc.Msg(gc, "restoreGraphicsState")

	return rep
}

// dark reports whether the pixel at (x, y) (top-left origin) is far from
// white.
func dark(rep objc.ID, x, y int) bool {
	c := objc.Msg(rep, "colorAtX:y:", int64(x), int64(y))
	r := objc.Send[float64](c, "redComponent")
	g := objc.Send[float64](c, "greenComponent")

	return r+g < 1.2
}

// StrokePolyline draws every segment of its points, and a dash pattern
// leaves gaps; FillRect, FillCircle and StrokeRect cover what they name.
func TestStrokeAndFill(t *testing.T) {
	onMain(t, func() {
		black := RGB(0, 0, 0, 1)

		// y up: y = 50 is row 49/50 from the top as well.
		rep := drawBitmap(t, func() {
			StrokePolyline([]Point{{X: 0, Y: 50}, {X: 50, Y: 50}, {X: 50, Y: 0}}, 3, black, nil)
		})

		if !dark(rep, 25, 49) || !dark(rep, 50, 75) || dark(rep, 75, 25) {
			t.Error("polyline: a segment is missing or paint leaked")

			return
		}

		dashed := drawBitmap(t, func() { StrokeLine(Point{X: 0, Y: 50}, Point{X: 100, Y: 50}, 3, black, []float64{10, 10}) })

		on, off := 0, 0
		for x := range bitmapSide {
			if dark(dashed, x, 49) {
				on++
			} else {
				off++
			}
		}

		if on < 30 || off < 30 {
			t.Errorf("dashed line: %d dark, %d light columns", on, off)

			return
		}

		solid := drawBitmap(t, func() { StrokeLine(Point{X: 0, Y: 50}, Point{X: 100, Y: 50}, 3, black, nil) })
		for x := 2; x < bitmapSide-2; x++ {
			if !dark(solid, x, 49) {
				t.Errorf("solid line has a gap at %d (control)", x)

				return
			}
		}

		shapes := drawBitmap(t, func() {
			FillRect(MakeRect(10, 10, 20, 20), black)      // bottom-left (y up)
			FillCircle(Point{X: 70, Y: 70}, 10, black)     // top-right
			StrokeRect(MakeRect(60, 10, 30, 30), 2, black) // outline only
		})

		if !dark(shapes, 20, 80) || !dark(shapes, 70, 30) || !dark(shapes, 60, 75) || dark(shapes, 75, 75) || dark(shapes, 50, 50) {
			t.Error("rect, circle or outline drawn wrong")

			return
		}
	})
}

// TextSize grows with the text and the font, keeps one entry per font,
// and starts over past maxMeasureFonts; DrawTextAligned's right alignment
// puts the text at the right edge.
func TestTextSizeAndAlignment(t *testing.T) {
	onMain(t, func() {
		small, big := objc.Retain(SystemFont(11, WeightRegular, false)), objc.Retain(SystemFont(22, WeightRegular, false))
		defer objc.Release(small)
		defer objc.Release(big)

		a, b, c := TextSize("1,000", small), TextSize("1,000,000", small), TextSize("1,000", big)
		if a.Width <= 0 || b.Width <= a.Width || c.Width <= a.Width || c.Height <= a.Height || TextSize("", small).Width != 0 {
			t.Errorf("sizes %v %v %v", a, b, c)

			return
		}

		for i := range maxMeasureFonts + 5 {
			f := objc.Retain(SystemFont(8+float64(i)/4, WeightRegular, false))
			TextSize("x", f)
			objc.Release(f)
		}

		if n := MeasureFonts(); n == 0 || n > maxMeasureFonts {
			t.Errorf("%d cached fonts, cap %d", n, maxMeasureFonts)

			return
		}

		black := RGB(0, 0, 0, 1)
		font := SystemFont(14, WeightSemibold, false)
		ink := func(align CellAlign) (first, last int) {
			rep := drawBitmap(t, func() { DrawTextAligned("88", MakeRect(0, 30, bitmapSide, 30), font, black, align) })
			first, last = -1, -1

			for x := range bitmapSide {
				for y := range bitmapSide {
					if dark(rep, x, y) {
						if first < 0 {
							first = x
						}

						last = x

						break
					}
				}
			}

			return first, last
		}

		lf, _ := ink(AlignLeft)
		_, rl := ink(AlignRight)

		if lf < 0 || lf > 10 || rl < bitmapSide-10 {
			t.Errorf("left text starts at %d, right text ends at %d", lf, rl)

			return
		}
	})
}

// DrawTextAligned with a nil font or color leaves that attribute out and
// draws with the text system's default (black) instead of raising on a
// nil dictionary value.
func TestDrawTextAlignedNilFontAndColor(t *testing.T) {
	onMain(t, func() {
		inked := false
		rep := drawBitmap(t, func() {
			DrawTextAligned("88", MakeRect(0, 30, bitmapSide, 30), objc.Nil, objc.Nil, AlignLeft)
		})

		for x := range bitmapSide {
			for y := range bitmapSide {
				inked = inked || dark(rep, x, y)
			}
		}

		if !inked {
			t.Error("text drawn with a nil font and color left no ink")
		}
	})
}
