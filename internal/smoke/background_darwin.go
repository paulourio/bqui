//go:build darwin

package smoke

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/theme"
	"github.com/paulourio/bqui/internal/ui"
)

// backgroundResult captures the background colour scale checks.
type backgroundResult struct {
	Ready bool
	// The lowest and highest shade steps over the lines holding a total
	// (array lines below a row hold none), and how many lines did.
	LowStep, HighStep, Shaded int
	TierMenu                  []string
	LightStops, DarkStops     [3]colorscale.RGB
	WantLight, WantDark       [3]colorscale.RGB // the default theme's stops
	PartialReady              bool
	Status                    string
}

// backgroundFlow colours the orders' total by percentiles on a complete
// result, checks the lowest and highest shades, the stops in light and
// dark, and the note on a paged result whose rows are not all loaded.
func backgroundFlow(s *ui.Shell) backgroundResult {
	var r backgroundResult

	waitRun(s, func() {
		s.SelectTab(ui.TabResults)
		s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 20")
	})

	var total int

	onMain(func() {
		p := s.Results
		total = p.ColumnIndex("total")
		p.RunHeaderMenuItem(total, "Background", "Gradient Percentiles (10-50-90)")
		r.TierMenu = p.HeaderMenuTitles(p.ColumnIndex("customer.tier"))
	})

	r.Ready = waitMain(loadTimeout, func() bool { return s.Results.ScalesReady() })

	onMain(func() {
		p := s.Results
		r.LowStep, r.HighStep = colstyle.ShadeSteps, -1

		// With 10-50-90 percentiles the lowest totals sit at or below p10
		// (step 0) and the highest at or above p90 (the last step).
		for line := range p.Table.Rows() {
			if step, ok := p.CellShade(line, total); ok {
				r.Shaded++
				r.LowStep, r.HighStep = min(r.LowStep, step), max(r.HighStep, step)
			}
		}

		// The stops follow the app's appearance, whatever the Mac's: force
		// light, then dark, restyling as a system switch does, then go
		// back to the system's.
		r.WantLight, r.WantDark = themeStops(theme.Default().Light.Scale), themeStops(theme.Default().Dark.Scale)

		for _, look := range []struct {
			name string
			into *[3]colorscale.RGB
		}{{"NSAppearanceNameAqua", &r.LightStops}, {"NSAppearanceNameDarkAqua", &r.DarkStops}} {
			objc.Msg(s.NSApp, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(look.name)))
			s.Restyle()
			*look.into = p.ScaleStops()
		}

		objc.Msg(s.NSApp, "setAppearance:", objc.Nil)
		s.ApplyTheme(s.Theme.Name) // restores the theme's appearance
		p.RunHeaderMenuItem(total, "Background", "None")
	})

	// A paged result: colours come from the rows loaded so far.
	waitRun(s, func() { s.RunSQL("SELECT order_id, total FROM orders LIMIT 30000") })
	onMain(func() {
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("total"), "Background", "Gradient Min-Avg-Max")
	})
	r.PartialReady = waitMain(loadTimeout, func() bool {
		return s.Results.ScalesReady() && strings.Contains(s.Results.StatusText(), "colours from")
	})
	onMain(func() {
		r.Status = s.Results.StatusText()
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("total"), "Background", "None")
	})

	return r
}

// themeStops parses a theme's scale colours as the results pane does.
func themeStops(sc theme.ScaleColors) [3]colorscale.RGB {
	var out [3]colorscale.RGB

	for i, h := range []string{sc.Low, sc.Mid, sc.High} {
		if c, err := theme.ParseColor(h); err == nil {
			out[i] = colorscale.RGB{R: c.R, G: c.G, B: c.B}
		}
	}

	return out
}

func backgroundChecks(rep *Report, r backgroundResult) {
	rep.check("results-background", r.Ready && r.Shaded >= 2 && r.LowStep == 0 && r.HighStep == colstyle.ShadeSteps-1,
		"scale ready %v; %d shaded lines, steps %d to %d (want 0 to %d)", r.Ready, r.Shaded, r.LowStep, r.HighStep, colstyle.ShadeSteps-1)
	rep.check("results-background-string", slices.Contains(r.TierMenu, "  [Gradient Percentiles (10-50-90)]"),
		"customer.tier (STRING) background items %q", r.TierMenu)
	rep.check("results-background-dark", r.LightStops == r.WantLight && r.DarkStops == r.WantDark && r.LightStops != r.DarkStops,
		"light stops %v (want %v), dark %v (want %v)", r.LightStops, r.WantLight, r.DarkStops, r.WantDark)
	rep.check("results-background-partial", r.PartialReady && strings.Contains(r.Status, "colours from"),
		"status %q", r.Status)
}
