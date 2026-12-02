//go:build darwin

package smoke

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// imageCopyWait bounds the wait for a copied image to reach the
// pasteboard (encoded off the main thread).
const imageCopyWait = 10 * time.Second

// imageCopy is what pressing a pane's Copy Image button put on the
// pasteboard.
type imageCopy struct {
	Enabled   bool        // the button, before the press
	Want, Got image.Point // pixels: the view's points × its scale; the PNG's
	TIFF      int         // bytes of public.tiff
	Colors    int         // distinct colours on a 16 × 16 grid (blank: 1)
	Dark      bool        // the view's appearance
	CornerLum float64     // the top-left pixel's luminance
	Menu      []string    // the canvas's context menu, enabled items
	Status    string
	Err       string
	pngBytes  int
	clobbered string      // text found instead, from another app or smoke
	img       image.Image // the decoded PNG (nil: none)
}

// copyImageVia presses button (main thread), which copies view's want
// points, reads the image back from the pasteboard and saves it as
// artifact (a file name) in dir. canvas is the view whose context menu
// offers Copy Image.
func copyImageVia(s *ui.Shell, dir, artifact string, button, view, canvas objc.ID, want appkit.Size) imageCopy {
	var r imageCopy

	onMain(func() {
		r.Enabled = objc.Send[bool](button, "isEnabled")
		r.Dark = appearanceDark(view)
		r.Menu = enabledTitles(appkit.CanvasMenu(canvas, appkit.Point{X: 20, Y: 20}))
		r.Want = wantPixels(view, want)
	})

	pasteImage(s, dir, artifact, &r, func() { objc.Msg(button, "performClick:", objc.Nil) })

	return r
}

// wantPixels is size points of view in pixels at its window's scale.
// Main thread.
func wantPixels(view objc.ID, size appkit.Size) image.Point {
	scale := 2.0

	if w := objc.Msg(view, "window"); w != objc.Nil {
		scale = objc.Send[float64](w, "backingScaleFactor")
	}

	return image.Pt(int(math.Ceil(size.Width*scale)), int(math.Ceil(size.Height*scale)))
}

// pasteImage runs copyFn on the main thread over a marker on the
// pasteboard, waits for the PNG it puts there, saves it as artifact in
// dir and fills r with what it holds.
func pasteImage(s *ui.Shell, dir, artifact string, r *imageCopy, copyFn func()) {
	var before int64

	onMain(func() {
		appkit.CopyToPasteboard("-before-image-copy-")
		before = appkit.PasteboardChanges()
		copyFn()
	})

	var pngData []byte

	waitFor(imageCopyWait, func() bool {
		onMain(func() {
			if appkit.PasteboardChanges() != before {
				pngData = appkit.PasteboardData(appkit.PasteboardPNG)
				r.TIFF = len(appkit.PasteboardData(appkit.PasteboardTIFF))

				if len(pngData) == 0 {
					r.clobbered = appkit.PasteboardString()
				}
			}
		})

		return len(pngData) > 0 || r.clobbered != ""
	})

	onMain(func() { r.Status = s.Message().Text })

	r.pngBytes = len(pngData)
	if len(pngData) == 0 {
		r.Err = "no PNG on the pasteboard"
		if r.clobbered != "" {
			r.Err += fmt.Sprintf(" (text %.40q: another copy replaced it)", r.clobbered)
		}

		return
	}

	if err := os.WriteFile(filepath.Join(dir, artifact), pngData, 0o600); err != nil {
		r.Err = "save the copy: " + err.Error()
	}

	m, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		r.Err = "decode PNG: " + err.Error()

		return
	}

	r.img = m
	r.Got = m.Bounds().Size()
	r.Colors = gridColors(m, 16)
	r.CornerLum = luminance(m, m.Bounds().Min.X+1, m.Bounds().Min.Y+1)
}

// ok reports whether the copy is the view drawn whole, at its scale,
// in its appearance, with the menu offering it too.
func (r imageCopy) ok() bool {
	darkOK := r.CornerLum < 0.5
	if !r.Dark {
		darkOK = r.CornerLum > 0.5
	}

	return r.Err == "" && r.Enabled && r.Got == r.Want && r.TIFF > 0 && r.Colors > 2 && darkOK &&
		strings.HasPrefix(r.Status, "Copied the ") && len(r.Menu) > 0 && r.Menu[0] == "Copy Image"
}

func (r imageCopy) String() string {
	return fmt.Sprintf("button enabled %v; PNG %v px (%d bytes), want %v; TIFF %d bytes; %d colours; dark %v, corner luminance %.2f; menu %q; status %q %s",
		r.Enabled, r.Got, r.pngBytes, r.Want, r.TIFF, r.Colors, r.Dark, r.CornerLum, r.Menu, r.Status, r.Err)
}

// enabledTitles lists an NSMenu's enabled items (nil menu: none).
func enabledTitles(menu objc.ID) []string {
	if menu == objc.Nil {
		return nil
	}

	objc.Msg(menu, "update") // run the items' validation

	var out []string

	for _, it := range objc.ArrayItems(objc.Msg(menu, "itemArray")) {
		if objc.Send[bool](it, "isEnabled") && !objc.Send[bool](it, "isSeparatorItem") {
			out = append(out, objc.GoString(objc.Msg(it, "title")))
		}
	}

	return out
}

// appearanceDark reports whether v draws in a dark appearance.
func appearanceDark(v objc.ID) bool {
	names := objc.Array(objc.String("NSAppearanceNameAqua"), objc.String("NSAppearanceNameDarkAqua"))
	best := objc.Msg(objc.Msg(v, "effectiveAppearance"), "bestMatchFromAppearancesWithNames:", names)

	return objc.GoString(best) == "NSAppearanceNameDarkAqua"
}

// gridColors counts the distinct colours at n × n points spread over m.
func gridColors(m image.Image, n int) int {
	b := m.Bounds()
	seen := map[[4]uint32]bool{}

	for i := range n {
		for j := range n {
			x := b.Min.X + (2*i+1)*b.Dx()/(2*n)
			y := b.Min.Y + (2*j+1)*b.Dy()/(2*n)
			r, g, bl, a := m.At(x, y).RGBA()
			seen[[4]uint32{r, g, bl, a}] = true
		}
	}

	return len(seen)
}

// luminance is the relative luminance of m's pixel at x, y (0–1).
func luminance(m image.Image, x, y int) float64 {
	r, g, b, _ := m.At(x, y).RGBA()

	return (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)) / 0xffff
}
