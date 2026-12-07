//go:build darwin

package appkit

import (
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

const bitmapImageFileTypePNG uint64 = 4

var (
	errNoBitmap      = errors.New("appkit: no bitmap rep for view")
	errPNGEncoding   = errors.New("appkit: PNG encoding failed")
	errWriteFailed   = errors.New("appkit: write failed")
	maxAXDepth       = 24
	maxAXChildren    = 200
	axStringSelector = []string{"accessibilityRole", "accessibilitySubrole", "accessibilityIdentifier", "accessibilityLabel", "accessibilityTitle"}
)

// WritePNG renders view (including subviews) offscreen and writes a PNG to
// path. It needs no screen-recording permission. Visual-effect materials
// (sidebar glass) may render flat.
func WritePNG(view objc.ID, path string) error {
	bounds := objc.Send[Rect](view, "bounds")

	rep := objc.Msg(view, "bitmapImageRepForCachingDisplayInRect:", bounds)
	if rep == objc.Nil {
		return fmt.Errorf("%w: bounds %+v", errNoBitmap, bounds)
	}

	objc.Msg(view, "cacheDisplayInRect:toBitmapImageRep:", bounds, rep)

	return writeRepPNG(rep, path)
}

// WriteRegionPNG renders the part r of view (its own coordinates) with
// what view draws behind it, offscreen, and writes a PNG to path: a
// window's frame view and the rect of a pane in it give the pane over
// the window's background.
func WriteRegionPNG(view objc.ID, r Rect, path string) error {
	rep := objc.Msg(view, "bitmapImageRepForCachingDisplayInRect:", r)
	if rep == objc.Nil {
		return fmt.Errorf("%w: rect %+v", errNoBitmap, r)
	}

	objc.Msg(view, "cacheDisplayInRect:toBitmapImageRep:", r, rep)

	return writeRepPNG(rep, path)
}

// ViewPaints renders the part r of view (its own coordinates) offscreen,
// as AppKit does when it draws ahead of a scroll, and reports whether
// view paints there: any pixel of a blankSampleGrid sample that is not
// fully transparent. Only for a view that draws no background of its
// own, such as a canvas.
func ViewPaints(view objc.ID, r Rect) (bool, error) {
	rep := objc.Msg(view, "bitmapImageRepForCachingDisplayInRect:", r)
	if rep == objc.Nil {
		return false, fmt.Errorf("%w: rect %+v", errNoBitmap, r)
	}

	objc.Msg(view, "cacheDisplayInRect:toBitmapImageRep:", r, rep)

	w, h := objc.Send[int64](rep, "pixelsWide"), objc.Send[int64](rep, "pixelsHigh")
	paints := false

	objc.WithPool(func() {
		for i := range int64(blankSampleGrid) {
			for j := range int64(blankSampleGrid) {
				x, y := (2*i+1)*w/(2*blankSampleGrid), (2*j+1)*h/(2*blankSampleGrid)
				if c := objc.Msg(rep, "colorAtX:y:", x, y); c != objc.Nil && objc.Send[float64](c, "alphaComponent") > 0 {
					paints = true

					return
				}
			}
		}
	})

	return paints, nil
}

const (
	coreGraphics = "/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics"

	cgWindowListOptionIncludingWindow uint32 = 1 << 3
	cgWindowImageBoundsIgnoreFraming  uint32 = 1 << 0
	cgWindowImageBestResolution       uint32 = 1 << 3
)

var (
	cgOnce                   sync.Once
	cgWindowListCreateImage  func(bounds Rect, listOption, windowID, imageOption uint32) uintptr
	cgImageRelease           func(img uintptr)
	errWindowCaptureMissing  = errors.New("appkit: CGWindowListCreateImage unavailable")
	errWindowCaptureRejected = errors.New("appkit: window capture returned no image")

	// ErrCaptureBlank means the WindowServer returned a uniform image, which is
	// what macOS does when the process lacks Screen Recording permission.
	ErrCaptureBlank = errors.New("appkit: window capture is blank (Screen Recording permission missing?)")
)

const blankSampleGrid = 16

func loadCG() {
	h, err := purego.Dlopen(coreGraphics, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return
	}

	if _, err := purego.Dlsym(h, "CGWindowListCreateImage"); err != nil {
		return
	}

	purego.RegisterLibFunc(&cgWindowListCreateImage, h, "CGWindowListCreateImage")
	purego.RegisterLibFunc(&cgImageRelease, h, "CGImageRelease")
}

// WriteWindowPNG captures window as composited by the WindowServer (including
// Liquid Glass materials and the window shadow-free frame) and writes a PNG.
// Capturing the app's own windows does not need Screen Recording permission
// on the macOS versions tested; it fails cleanly where it does.
func WriteWindowPNG(window objc.ID, path string) error {
	rep, err := captureWindow(window)
	if err != nil {
		return err
	}
	defer objc.Release(rep)

	if isUniform(rep) {
		return ErrCaptureBlank
	}

	return writeRepPNG(rep, path)
}

// captureWindow returns a retained NSBitmapImageRep of window as the
// WindowServer composited it, its frame without the shadow.
func captureWindow(window objc.ID) (objc.ID, error) {
	cgOnce.Do(loadCG)

	if cgWindowListCreateImage == nil {
		return objc.Nil, errWindowCaptureMissing
	}

	wid := objc.Send[int64](window, "windowNumber")
	if wid <= 0 || wid > math.MaxUint32 {
		return objc.Nil, fmt.Errorf("%w: window number %d", errWindowCaptureRejected, wid)
	}

	null := Rect{Origin: Point{X: math.Inf(1), Y: math.Inf(1)}}

	img := cgWindowListCreateImage(null, cgWindowListOptionIncludingWindow, uint32(wid),
		cgWindowImageBoundsIgnoreFraming|cgWindowImageBestResolution)
	if img == 0 {
		return objc.Nil, errWindowCaptureRejected
	}
	defer cgImageRelease(img)

	return objc.Msg(objc.Msg(objc.Cls("NSBitmapImageRep"), "alloc"), "initWithCGImage:", img), nil
}

// Ink detection: a pixel is ink when its luminance is more than inkDelta
// from the background's, the most common luminance in the rect (in bins
// of 1/inkBins); a rect with at least inkPixels such pixels has ink.
const (
	inkDelta  = 0.25
	inkBins   = 32
	inkPixels = 3
	// maxInkSide bounds each side of WindowInk's rect, in points: it reads
	// every pixel with a few Objective-C calls on the main thread.
	maxInkSide = 512.0
)

var (
	errInkRect  = errors.New("appkit: WindowInk rect too large")
	errNoPixels = errors.New("appkit: no window pixels in rect")
)

// WindowInk reports whether the composited window draws anything in rect
// (window base coordinates, in points): text, not just a background. It
// tells whether what a view says it draws reaches the screen. A rect
// side over maxInkSide is an error.
func WindowInk(window objc.ID, rect Rect) (bool, error) {
	if rect.Size.Width > maxInkSide || rect.Size.Height > maxInkSide {
		return false, fmt.Errorf("%w: %.0f×%.0f pt, limit %.0f×%.0f pt",
			errInkRect, rect.Size.Width, rect.Size.Height, maxInkSide, maxInkSide)
	}

	var (
		lums []float64
		hist [inkBins + 1]int
	)

	err := windowPixels(window, rect, func(r, g, b float64) {
		l := 0.2126*r + 0.7152*g + 0.0722*b
		lums = append(lums, l)
		hist[int(min(max(l, 0), 1)*inkBins)]++
	})
	if err != nil {
		return false, err
	}

	bg := 0
	for i, n := range hist {
		if n > hist[bg] {
			bg = i
		}
	}

	bgLum := (float64(bg) + 0.5) / inkBins
	ink := 0

	for _, l := range lums {
		if math.Abs(l-bgLum) > inkDelta {
			ink++
		}
	}

	return ink >= inkPixels, nil
}

// windowPixels captures window as composited and calls fn with the sRGB
// components of each pixel in rect (window base coordinates, in points).
func windowPixels(window objc.ID, rect Rect, fn func(r, g, b float64)) error {
	rep, err := captureWindow(window)
	if err != nil {
		return err
	}
	defer objc.Release(rep)

	frame := objc.Send[Rect](window, "frame")
	pw, ph := objc.Send[int64](rep, "pixelsWide"), objc.Send[int64](rep, "pixelsHigh")

	if frame.Size.Width <= 0 || pw == 0 || ph == 0 {
		return errWindowCaptureRejected
	}

	scale := float64(pw) / frame.Size.Width
	top := frame.Size.Height - rect.Origin.Y - rect.Size.Height // from the top edge
	clamp := func(v float64, hi int64) int64 { return min(max(int64(v), 0), hi) }
	x0, x1 := clamp(math.Floor(rect.Origin.X*scale), pw), clamp(math.Ceil((rect.Origin.X+rect.Size.Width)*scale), pw)
	y0, y1 := clamp(math.Floor(top*scale), ph), clamp(math.Ceil((top+rect.Size.Height)*scale), ph)

	objc.WithPool(func() {
		srgb := objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace")

		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				c := objc.Msg(objc.Msg(rep, "colorAtX:y:", x, y), "colorUsingColorSpace:", srgb)
				if c == objc.Nil {
					continue
				}

				fn(objc.Send[float64](c, "redComponent"), objc.Send[float64](c, "greenComponent"), objc.Send[float64](c, "blueComponent"))
			}
		}
	})

	return nil
}

// WindowMeanColor returns the mean sRGB color the composited window draws
// in rect (window base coordinates, in points), as WindowInk reads it. A
// rect side over maxInkSide, or a rect with no pixels, is an error.
func WindowMeanColor(window objc.ID, rect Rect) (r, g, b float64, err error) {
	if rect.Size.Width > maxInkSide || rect.Size.Height > maxInkSide {
		return 0, 0, 0, fmt.Errorf("%w: %.0f×%.0f pt, limit %.0f×%.0f pt",
			errInkRect, rect.Size.Width, rect.Size.Height, maxInkSide, maxInkSide)
	}

	n := 0

	err = windowPixels(window, rect, func(pr, pg, pb float64) {
		r, g, b = r+pr, g+pg, b+pb
		n++
	})
	if err != nil {
		return 0, 0, 0, err
	}

	if n == 0 {
		return 0, 0, 0, fmt.Errorf("%w: %+v", errNoPixels, rect)
	}

	return r / float64(n), g / float64(n), b / float64(n), nil
}

// isUniform samples a grid of pixels and reports whether they are all equal.
func isUniform(rep objc.ID) bool {
	w := objc.Send[int64](rep, "pixelsWide")
	h := objc.Send[int64](rep, "pixelsHigh")

	if w == 0 || h == 0 {
		return true
	}

	first := objc.Msg(rep, "colorAtX:y:", int64(0), int64(0))

	for i := range int64(blankSampleGrid) {
		for j := range int64(blankSampleGrid) {
			x, y := (2*i+1)*w/(2*blankSampleGrid), (2*j+1)*h/(2*blankSampleGrid)
			if !objc.Send[bool](objc.Msg(rep, "colorAtX:y:", x, y), "isEqual:", first) {
				return false
			}
		}
	}

	return true
}

func writeRepPNG(rep objc.ID, path string) error {
	data := objc.Msg(rep, "representationUsingType:properties:",
		bitmapImageFileTypePNG, objc.Msg(objc.Cls("NSDictionary"), "dictionary"))
	if data == objc.Nil {
		return errPNGEncoding
	}

	if !objc.Send[bool](data, "writeToFile:atomically:", objc.String(path), true) {
		return fmt.Errorf("%w: %s", errWriteFailed, path)
	}

	return nil
}

// AXNode is one element of an accessibility tree snapshot.
type AXNode struct {
	Role       string    `json:"role,omitempty"`
	Subrole    string    `json:"subrole,omitempty"`
	Identifier string    `json:"identifier,omitempty"`
	Label      string    `json:"label,omitempty"`
	Title      string    `json:"title,omitempty"`
	Children   []*AXNode `json:"children,omitempty"`
}

// AXTree snapshots the accessibility hierarchy below element (usually a
// window), as VoiceOver and UI tests see it.
func AXTree(element objc.ID) *AXNode {
	return axNode(element, 0)
}

func axNode(el objc.ID, depth int) *AXNode {
	n := &AXNode{}
	fields := []*string{&n.Role, &n.Subrole, &n.Identifier, &n.Label, &n.Title}

	for i, sel := range axStringSelector {
		if objc.RespondsTo(el, sel) {
			*fields[i] = objc.GoString(objc.Msg(el, sel))
		}
	}

	if depth >= maxAXDepth || !objc.RespondsTo(el, "accessibilityChildren") {
		return n
	}

	kids := objc.ArrayItems(objc.Msg(el, "accessibilityChildren"))
	if len(kids) > maxAXChildren {
		kids = kids[:maxAXChildren]
	}

	for _, k := range kids {
		n.Children = append(n.Children, axNode(k, depth+1))
	}

	return n
}

// Find returns the first node (depth-first) for which match is true.
func (n *AXNode) Find(match func(*AXNode) bool) *AXNode {
	if n == nil {
		return nil
	}

	if match(n) {
		return n
	}

	for _, c := range n.Children {
		if f := c.Find(match); f != nil {
			return f
		}
	}

	return nil
}
