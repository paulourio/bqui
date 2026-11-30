//go:build darwin

package smoke

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// backgroundResult captures the background colour scale checks.
type backgroundResult struct {
	Ready                 bool
	LowStep, HighStep     int
	LowOK, HighOK         bool
	TierMenu              []string
	LightStops, DarkStops [3]colorscale.RGB
	PartialReady          bool
	Status                string
}

// backgroundFlow colours the orders' total by percentiles on a complete
// result, checks the low and high rows, the dark stops, and the note on a
// paged result whose rows are not all loaded.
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
		r.LowStep, r.LowOK = p.CellShade(0, total) // total 0.00, the lowest
		r.HighStep, r.HighOK = p.CellShade(p.Table.Rows()-1, total)
		r.LightStops = p.ScaleStops()
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameDarkAqua")))
	})

	waitMain(loadTimeout, func() bool { return s.Results.ScaleStops() != r.LightStops })
	onMain(func() {
		r.DarkStops = s.Results.ScaleStops()
		objc.Msg(s.Window, "setAppearance:", objc.Nil)
		s.Results.RunHeaderMenuItem(total, "Background", "None")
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

func backgroundChecks(rep *Report, r backgroundResult) {
	rep.check("results-background", r.Ready && r.LowOK && r.HighOK && r.LowStep == 0 && r.HighStep == 63,
		"scale ready %v; lowest row step %d (%v), highest %d (%v)", r.Ready, r.LowStep, r.LowOK, r.HighStep, r.HighOK)
	rep.check("results-background-string", slices.Contains(r.TierMenu, "  [Gradient Percentiles (10-50-90)]"),
		"customer.tier (STRING) background items %q", r.TierMenu)
	rep.check("results-background-dark", r.DarkStops != r.LightStops && r.DarkStops != ([3]colorscale.RGB{}),
		"light stops %v, dark %v", r.LightStops, r.DarkStops)
	rep.check("results-background-partial", r.PartialReady && strings.Contains(r.Status, "colours from"),
		"status %q", r.Status)
}
