//go:build darwin

package ui

import (
	"math"
	"testing"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
)

// The health popover pads its content on every side, separates its rows,
// drops empty detail lines and is as tall as its rows need.
func TestHealthPopoverSpacing(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		h := s.healthBar
		if h == nil {
			t.Fatal("no health segment")
		}

		h.ensurePopover()
		h.syncPopover(app.HealthSnapshot{Services: []app.ServiceHealth{
			{Name: "BigQuery", State: app.HealthError, Detail: "Could not list projects: permission denied"},
			{Name: "bqpls", State: app.HealthOK},
			{Name: "Compose", State: app.HealthDisabled},
			{Name: "Autocomplete", State: app.HealthOK},
		}})

		size := objc.Send[appkit.Size](h.pop.ID(), "contentSize")
		objc.Msg(h.root, "setFrameSize:", size)
		objc.Msg(h.root, "layoutSubtreeIfNeeded")

		if fit := objc.Send[appkit.Size](h.root, "fittingSize").Height; size.Height != fit {
			t.Errorf("popover is %.1f tall, its content needs %.1f", size.Height, fit)
		}

		body := objc.Send[objc.ID](objc.Msg(h.root, "subviews"), "firstObject")
		bf := objc.Send[appkit.Rect](body, "frame")

		// Unflipped: the root's top edge is at its height.
		if top, bottom := size.Height-(bf.Origin.Y+bf.Size.Height), bf.Origin.Y; top < healthPopInset || bottom < healthPopInset {
			t.Errorf("content inset top %.1f, bottom %.1f, want at least %.1f", top, bottom, healthPopInset)
		}

		views := objc.Msg(body, "arrangedSubviews")
		n := int(objc.Send[uint64](views, "count"))

		// The stack spaces alignment rectangles; the separator's frame
		// is taller than its line.
		align := func(i int) appkit.Rect {
			v := objc.Msg(views, "objectAtIndex:", uint64(i))

			return objc.Send[appkit.Rect](v, "alignmentRectForFrame:", objc.Send[appkit.Rect](v, "frame"))
		}

		for i := 1; i < n; i++ {
			upper, lower := align(i-1), align(i)

			if gap := upper.Origin.Y - (lower.Origin.Y + lower.Size.Height); gap < healthRowSpacing-0.5 {
				t.Errorf("views %d and %d are %.1f apart, want %.1f", i-1, i, gap, healthRowSpacing)
			}
		}

		for i, r := range h.rows {
			if hidden, want := objc.Send[bool](r.detail, "isHidden"), i != 0; hidden != want {
				t.Errorf("row %d detail hidden %v, want %v", i, hidden, want)
			}
		}

		t.Logf("popover %.0f×%.0f, %d stacked views", size.Width, size.Height, n)
	})
}

// TestHealthPopoverIssueCountMatchesRows verifies that all 5 services
// (including Catalog) appear in the popover and that the number of non-green
// rows matches HealthSnapshot.IssueCount() / ShortLabel().
func TestHealthPopoverIssueCountMatchesRows(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		h := s.healthBar
		if h == nil {
			t.Fatal("no health segment")
		}

		snap := app.HealthSnapshot{Services: []app.ServiceHealth{
			app.BigQueryHealth(true, app.RetryState{}, "proj-a", nil),
			app.BQPLSHealth("running", ""),
			app.ComposeHealth(false, "", "Kiro", 0),
			app.AutocompleteHealth(true, "expired", ""),
			app.CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true, LastError: "403 forbidden"}),
		}}

		if got := snap.IssueCount(); got != 2 {
			t.Fatalf("IssueCount() = %d, want 2", got)
		}

		if got := snap.ShortLabel(); got != "2 issues" {
			t.Fatalf("ShortLabel() = %q, want %q", got, "2 issues")
		}

		h.ensurePopover()
		h.syncPopover(snap)
		h.refresh(snap)

		if got := objc.GoString(objc.Msg(h.button, "title")); got != "2 issues" {
			t.Errorf("status bar button title = %q, want %q", got, "2 issues")
		}

		if len(h.rows) != 5 {
			t.Fatalf("popover rows = %d, want 5", len(h.rows))
		}

		views := objc.Msg(h.body, "arrangedSubviews")
		if n := int(objc.Send[uint64](views, "count")); n != 7 {
			t.Errorf("arrangedSubviews count = %d, want 7 (header + sep + 5 rows)", n)
		}

		nonGreen := 0

		for i, r := range h.rows {
			if objc.Send[bool](r.view, "isHidden") {
				t.Errorf("row %d (%s) is hidden", i, snap.Services[i].Name)
			}

			if got := appkit.StringValue(r.name); got != snap.Services[i].Name {
				t.Errorf("row %d name = %q, want %q", i, got, snap.Services[i].Name)
			}

			state := appkit.StringValue(r.state)
			if state != snap.Services[i].State.Label() {
				t.Errorf("row %d state = %q, want %q", i, state, snap.Services[i].State.Label())
			}

			if state != app.HealthOK.Label() && state != app.HealthDisabled.Label() {
				nonGreen++
			}
		}

		if nonGreen != snap.IssueCount() {
			t.Errorf("non-green popover rows = %d, want %d matching IssueCount()", nonGreen, snap.IssueCount())
		}
	})
}

// TestHealthPopoverFollowsUISize verifies that the health popover rescales
// its width, icon constraints, and title/row/detail fonts both while open and
// across hide -> resize -> show without double-scaling.
func TestHealthPopoverFollowsUISize(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		t.Cleanup(func() { onMain(t, func() { appkit.SetUIFontSize(theme.DefaultUIFontSize) }) })
		objc.Msg(s.Window, "orderFront:", objc.Nil)

		h := s.healthBar
		if h == nil {
			t.Fatal("no health segment")
		}

		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
		rootW := func() float64 { return objc.Send[float64](h.rootW, "constant") }
		fontSize := func(v objc.ID) float64 { return objc.Send[float64](objc.Msg(v, "font"), "pointSize") }
		iconW := func(r healthRow) float64 { return objc.Send[float64](r.iconW, "constant") }
		iconH := func(r healthRow) float64 { return objc.Send[float64](r.iconH, "constant") }

		open := func() {
			if !s.HealthPopoverShown() {
				s.ToggleHealthPopover()
			}

			if !s.HealthPopoverShown() {
				t.Fatal("health popover did not open")
			}
		}
		shut := func() {
			if s.HealthPopoverShown() {
				s.ToggleHealthPopover()
			}
		}

		ratio := 18 / theme.DefaultUIFontSize
		want := func(what string, scale float64) {
			t.Helper()

			if !near(rootW(), healthPopWidth*scale) || !near(fontSize(h.title), healthTitleSize*scale) {
				t.Errorf("%s: rootW %v, title %v; want %v, %v",
					what, rootW(), fontSize(h.title), healthPopWidth*scale, healthTitleSize*scale)
			}

			if !near(fontSize(h.refreshBtn), statusFontSize*scale) {
				t.Errorf("%s: refreshBtn font %v, want %v", what, fontSize(h.refreshBtn), statusFontSize*scale)
			}

			if len(h.rows) != 5 {
				t.Fatalf("%s: rows = %d, want 5", what, len(h.rows))
			}

			for i, r := range h.rows {
				if !near(iconW(r), healthRowIconSize*scale) || !near(iconH(r), healthRowIconSize*scale) {
					t.Errorf("%s: row %d icon %vx%v, want %vx%v",
						what, i, iconW(r), iconH(r), healthRowIconSize*scale, healthRowIconSize*scale)
				}

				for kind, v := range map[string]objc.ID{"name": r.name, "state": r.state, "detail": r.detail, "full error": r.fullError} {
					if !near(fontSize(v), statusFontSize*scale) {
						t.Errorf("%s: row %d %s font %v, want %v", what, i, kind, fontSize(v), statusFontSize*scale)
					}
				}
			}
		}

		change := func(size float64) {
			old := appkit.UIFontSize()
			appkit.SetUIFontSize(size)
			rescaleWindows([]*Shell{s}, old)
		}

		open()
		want("default", 1)

		// Resizing while open: RescaleWindows visits the popover window and
		// Shell.rescaleUI calls h.rescaleUI() without double-scaling.
		change(18)
		want("open across the change", ratio)

		shut()
		open()
		want("reopened at 18 pt", ratio)

		// Resizing while closed: popover updates on next show.
		shut()
		change(theme.DefaultUIFontSize)
		open()
		want("back at the default", 1)

		shut()
		change(18)
		open()
		want("resized while closed then shown", ratio)

		shut()
	})
}
