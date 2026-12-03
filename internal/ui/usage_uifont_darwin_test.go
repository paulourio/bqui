//go:build darwin

package ui

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/theme"
)

// The usage popover is built once and lives outside every window while
// closed: after a size change its text, chart and size follow when it
// next shows, and come back exactly. An open popover follows a change
// in the order App.applyUIFontSize applies it, and moves only once.
func TestUsagePopoverFollowsUISize(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, SpillDir: t.TempDir(),
			Settings: &store.Settings{BillingProject: app.FakeProject}, Usage: app.NewUsageTracker(db, nil),
		})
		if serr != nil {
			t.Fatal(serr)
		}

		objc.Msg(s.Window, "orderFront:", objc.Nil)
	})
	t.Cleanup(func() { onMain(t, func() { s.Close() }) })

	onMain(t, func() {
		t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(theme.DefaultUIFontSize) }) })

		u := s.usageBar
		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
		chartH := func() float64 { return objc.Send[float64](u.chartH, "constant") }
		title := func() float64 { return objc.Send[float64](objc.Msg(u.title, "font"), "pointSize") }
		// open and shut show or close the popover, whatever it was.
		open := func() {
			if !s.UsagePopoverShown() {
				s.ToggleUsagePopover()
			}

			if !s.UsagePopoverShown() {
				t.Error("usage popover did not open")
			}
		}
		shut := func() {
			if s.UsagePopoverShown() {
				s.ToggleUsagePopover()
			}
		}

		ratio := 18 / theme.DefaultUIFontSize
		want := func(what string, scale float64) {
			t.Helper()

			if !near(chartH(), usageChartH*scale) || !near(title(), usageTitleSize*scale) {
				t.Errorf("%s: chart %v, title %v; want %v, %v", what, chartH(), title(), usageChartH*scale, usageTitleSize*scale)
			}
		}
		// change applies a size as App.applyUIFontSize does.
		change := func(size float64) {
			old := appkit.UIFontSize()
			appkit.SetUIFontSize(size)
			rescaleWindows([]*Shell{s}, old)
		}

		open()
		want("default", 1)

		// A change while open: its window is among those
		// appkit.RescaleWindows visits, and the popover moves once.
		change(18)
		want("open across the change", ratio)

		shut()
		open()
		want("reopened at 18 pt", ratio)

		// A change while closed: the popover moves when it shows.
		shut()
		change(theme.DefaultUIFontSize)
		open()
		want("back at the default", 1)

		shut()
	})
}
