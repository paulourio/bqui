//go:build darwin

package smoke

import (
	"fmt"
	"math"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// viewPromptResult captures the view prompt: its texts once the dry run
// answered, and the Run Preview Query button as the window shows it.
type viewPromptResult struct {
	Title, Estimate, Button string
	Estimated               bool // the fake's estimate arrived within loadTimeout

	// Mean sRGB over the button's frame and over a rect just right of it
	// (the inspector's background), from the window capture.
	Bezel, Beside [3]float64
	BesideInk     bool
	CaptureErr    string

	Accent [3]float64 // the system accent color (controlAccentColor), sRGB
}

// accentMargin is how far apart the button's mean color must put the
// accent's strongest and weakest channels: an accent bezel, not a grey
// one. A grey (graphite) accent has no such channels, so only the
// difference from the background is checked then.
const accentMargin = 0.15

// accentTint reports whether c leans the way accent does: c's channel
// where accent is strongest exceeds its channel where accent is weakest
// by accentMargin. ok is false for a grey accent.
func accentTint(c, accent [3]float64) (tinted, ok bool) {
	hi, lo := 0, 0

	for i := range accent {
		if accent[i] > accent[hi] {
			hi = i
		}

		if accent[i] < accent[lo] {
			lo = i
		}
	}

	if accent[hi]-accent[lo] < 2*accentMargin {
		return false, false
	}

	return c[hi]-c[lo] > accentMargin, true
}

// readViewPrompt reads the prompt the Preview tab shows for a view. It
// samples the window capture, never a pane capture: offscreen pane
// captures drop bezels and use light text.
func readViewPrompt(s *ui.Shell) viewPromptResult {
	var r viewPromptResult

	want := app.EstimateText(app.FakeDryRunBytes, nil)
	r.Estimated = waitMain(loadTimeout, func() bool {
		_, _, e, _ := s.Inspector.ViewPromptTexts()

		return e == want
	})

	onMain(func() {
		layoutWindow(s.Window)
		r.Title, _, r.Estimate, r.Button = s.Inspector.ViewPromptTexts()
	})
	time.Sleep(settleDelay)
	onMain(func() {
		f := appkit.ViewFrameIn(s.Inspector.ViewPromptButton(), objc.Nil) // window coordinates
		beside := appkit.Rect{Origin: appkit.Point{X: f.Origin.X + f.Size.Width + 12, Y: f.Origin.Y}, Size: appkit.Size{Width: 24, Height: f.Size.Height}}

		var err error

		if r.Bezel[0], r.Bezel[1], r.Bezel[2], err = appkit.WindowMeanColor(s.Window, f); err == nil {
			r.Beside[0], r.Beside[1], r.Beside[2], err = appkit.WindowMeanColor(s.Window, beside)
		}

		if err == nil {
			r.BesideInk, err = appkit.WindowInk(s.Window, beside)
		}

		if err != nil {
			r.CaptureErr = err.Error()
		}

		srgb := objc.Msg(objc.Cls("NSColorSpace"), "sRGBColorSpace")
		if c := objc.Msg(appkit.SystemColor("controlAccentColor"), "colorUsingColorSpace:", srgb); c != objc.Nil {
			r.Accent = [3]float64{
				objc.Send[float64](c, "redComponent"), objc.Send[float64](c, "greenComponent"), objc.Send[float64](c, "blueComponent"),
			}
		}
	})

	return r
}

func viewPromptChecks(rep *Report, r viewPromptResult) {
	rep.check("inspect-view-prompt", r.Estimated && r.Title == "This is a view" && r.Button == "Run Preview Query",
		"title %q, estimate %q (arrived %v), button %q", r.Title, r.Estimate, r.Estimated, r.Button)

	tinted, colored := accentTint(r.Bezel, r.Accent)
	differs := max(math.Abs(r.Bezel[0]-r.Beside[0]), math.Abs(r.Bezel[1]-r.Beside[1]), math.Abs(r.Bezel[2]-r.Beside[2])) > 0.1
	rep.check("inspect-view-button-accent", r.CaptureErr == "" && (tinted || !colored) && differs && !r.BesideInk,
		"button mean rgb %s, accent %s (colored %v), beside %s (ink %v) %s",
		rgb(r.Bezel), rgb(r.Accent), colored, rgb(r.Beside), r.BesideInk, r.CaptureErr)
}

func rgb(c [3]float64) string { return fmt.Sprintf("(%.2f %.2f %.2f)", c[0], c[1], c[2]) }
