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
// next shows, and come back exactly; an open popover closes on a change.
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
		open := func() {
			s.ToggleUsagePopover()

			if !s.UsagePopoverShown() {
				t.Fatal("usage popover did not open")
			}
		}

		open()

		if !near(chartH(), usageChartH) || !near(title(), 12) {
			t.Fatalf("default: chart %v, title %v", chartH(), title())
		}

		// A change while open closes it.
		appkit.SetUIFontSize(18)
		s.rescaleUI()

		if s.UsagePopoverShown() {
			t.Error("the popover stayed open across a size change")
		}

		ratio := 18 / theme.DefaultUIFontSize

		open()

		if !near(chartH(), usageChartH*ratio) || !near(title(), 12*ratio) {
			t.Errorf("at 18 pt: chart %v, title %v; want %v, %v", chartH(), title(), usageChartH*ratio, 12*ratio)
		}

		s.ToggleUsagePopover()
		appkit.SetUIFontSize(theme.DefaultUIFontSize)
		open()

		if !near(chartH(), usageChartH) || !near(title(), 12) {
			t.Errorf("back: chart %v, title %v", chartH(), title())
		}

		s.ToggleUsagePopover()
	})
}
