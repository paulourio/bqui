//go:build darwin

package ui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/objc"
)

// valueRun is a finished run of v FLOAT64 = 0, 1, …, n-1 with NULL in
// the rows listed, and a STRING column s.
func valueRun(t *testing.T, n int, nulls ...int) *app.Run {
	t.Helper()

	return valueRunSQL(t, "SELECT v, s FROM t", n, nulls...)
}

// valueRunSQL is valueRun's result for a run that sent sql.
func valueRunSQL(t *testing.T, sql string, n int, nulls ...int) *app.Run {
	t.Helper()

	fields := []*bigquery.TableFieldSchema{{Name: "v", Type: "FLOAT"}, {Name: "s", Type: "STRING"}}

	isNull := map[int]bool{}
	for _, i := range nulls {
		isNull[i] = true
	}

	var rows []*bigquery.TableRow

	for i := range n {
		var v any = strconv.Itoa(i)
		if isNull[i] {
			v = nil
		}

		rows = append(rows, &bigquery.TableRow{F: []*bigquery.TableCell{{V: v}, {V: "x"}}})
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: &bigquery.TableSchema{Fields: fields}, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: sql})
	<-run.Done()

	t.Cleanup(run.Close)

	return run
}

// TestResultsBackgroundScale colours v by its percentiles: values at or
// below p10 take the low colour, at or above p90 the high one, the
// median the middle; NULL has no fill; STRING columns cannot be coloured;
// new stops (an appearance change) recolour the cells.
func TestResultsBackgroundScale(t *testing.T) {
	run := valueRun(t, 101, 50) // 0..100 with 50 NULL

	var p *ResultsPane

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, app.NewColumnStyles(nil, nil, nil))
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

		titles := strings.Join(p.HeaderMenuTitles(1), "\n")
		if !strings.Contains(titles, "[Gradient Percentiles (10-50-90)]") {
			t.Errorf("STRING column offers a background:\n%s", titles)
		}

		if !p.RunHeaderMenuItem(0, "Background", "Gradient Percentiles (10-50-90)") {
			t.Fatal("no Percentiles item")
		}
	})

	if !pumpUntil(t, func() bool { return p.ScalesReady() }) {
		t.Fatal("scale never ready")
	}

	onMain(t, func() {
		for _, c := range []struct {
			line, step int
			ok         bool
		}{{0, 0, true}, {5, 0, true}, {100, 63, true}, {95, 63, true}, {50, 0, false}} {
			step, ok := p.CellShade(c.line, 0)
			if ok != c.ok || (ok && step != c.step) {
				t.Errorf("line %d: step %d %v, want %d %v", c.line, step, ok, c.step, c.ok)
			}
		}

		// The median of the 100 values left (0..100 without 50) is 50.5:
		// line 49 (49) sits just below it, line 51 (51) just above.
		if lo, _ := p.CellShade(49, 0); lo < 28 || lo > 31 {
			t.Errorf("just below the median: step %d", lo)
		}

		if hi, _ := p.CellShade(51, 0); hi < 32 || hi > 35 {
			t.Errorf("just above the median: step %d", hi)
		}

		if c := p.src.FitText(50, colKey(0)); c.Fill != objc.Nil {
			t.Error("NULL has a fill")
		}

		low := p.src.FitText(0, colKey(0))
		if low.Fill != p.shade(0) || low.Color != objc.Nil {
			t.Errorf("low cell: fill %v (want the low shade), text colour %v (want label colour)", low.Fill, low.Color)
		}

		if high := p.src.FitText(100, colKey(0)); high.Fill != p.shade(63) {
			t.Error("high cell is not the high shade")
		}

		dark := [3]colorscale.RGB{{R: 0.2, G: 0.4, B: 0.2}, {R: 0.4, G: 0.4, B: 0.1}, {R: 0.6, G: 0.2, B: 0.2}}
		p.SetScaleStops(dark)

		if again := p.src.FitText(0, colKey(0)); again.Fill == low.Fill || p.ScaleStops() != dark {
			t.Error("new stops kept the old colour")
		}

		// Partial rows: the note says how many the colours come from.
		p.snap.TotalRows = 1000
		if note := strings.Join(p.scaleNote(), " "); note != "colours from 101 of 1,000 rows" {
			t.Errorf("note %q", note)
		}

		// None clears it.
		p.RunHeaderMenuItem(0, "Background", "None")

		if c := p.src.FitText(0, colKey(0)); c.Fill != objc.Nil {
			t.Error("None kept a fill")
		}
	})
}

// TestResultsBackgroundLimit: past 16 coloured columns the menu refuses
// another and says why.
func TestResultsBackgroundLimit(t *testing.T) {
	run := styledRun(t, 3, 24)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		colored := 0

		for i := 6; i < 24 && colored < 16; i++ {
			if p.RunHeaderMenuItem(i, "Background", "Gradient Min-Avg-Max") {
				colored++
			}
		}

		if colored != 16 {
			t.Fatalf("coloured %d columns", colored)
		}

		titles := strings.Join(p.HeaderMenuTitles(23), "\n")
		if p.RunHeaderMenuItem(23, "Background", "Gradient Min-Avg-Max") || !strings.Contains(titles, "At most 16 coloured columns") {
			t.Errorf("a 17th column was coloured:\n%s", titles)
		}

		// A coloured column can still change its scale (control).
		if !p.RunHeaderMenuItem(6, "Background", "Gradient Percentiles (10-50-90)") {
			t.Error("a coloured column cannot switch scales at the limit")
		}
	})
}

// TestStyleChangeKeepsSelection checks the selected rows stay selected
// when a column's format changes, when its background scale arrives, and
// when the scale's stops change (a theme change).
func TestStyleChangeKeepsSelection(t *testing.T) {
	run := valueRun(t, 50)

	var p *ResultsPane

	want := []int{3, 4, 5}

	onMain(t, func() {
		var win objc.ID

		p, win = styledPane(run, app.NewColumnStyles(nil, nil, nil))
		t.Cleanup(func() { onMain(t, func() { objc.Msg(win, "close") }) })

		p.Table.SelectRows(3, 5)

		if got := p.Table.SelectedRows(); !slices.Equal(got, want) {
			t.Fatalf("SelectRows: selected %v, want %v", got, want)
		}

		if !p.RunHeaderMenuItem(0, "Format", "Data Size") {
			t.Fatal("no Data Size item")
		}

		if got := p.Table.SelectedRows(); !slices.Equal(got, want) {
			t.Errorf("after a format change: selected %v, want %v", got, want)
		}

		p.RunHeaderMenuItem(0, "Background", "Gradient Min-Avg-Max")
	})

	if !pumpUntil(t, func() bool { return p.ScalesReady() }) {
		t.Fatal("scale never ready")
	}

	onMain(t, func() {
		if got := p.Table.SelectedRows(); !slices.Equal(got, want) {
			t.Errorf("after the scale arrived: selected %v, want %v", got, want)
		}

		p.SetScaleStops([3]colorscale.RGB{{R: 0.2, G: 0.4, B: 0.2}, {R: 0.4, G: 0.4, B: 0.1}, {R: 0.6, G: 0.2, B: 0.2}})

		if got := p.Table.SelectedRows(); !slices.Equal(got, want) {
			t.Errorf("after new stops: selected %v, want %v", got, want)
		}
	})
}
