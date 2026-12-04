//go:build darwin

package ui

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/theme"
)

// Background colour scales of a results grid: a column's cells coloured
// by value on the theme's green–yellow–red stops. The anchors come from a
// scan of the rows the grid holds, off the main thread, paced by
// colstyle.NextScan while rows arrive and once more when loading ends.

// scaleScanTimeout bounds one scan of the rows held.
const scaleScanTimeout = time.Minute

// backgroundCol pairs a coloured column with its unique ordinal in p.cols.
type backgroundCol struct {
	index int
	col   results.Column
}

// columnScales is a pane's background state.
type columnScales struct {
	stops  [3]colorscale.RGB
	shades [colstyle.ShadeSteps]objc.ID // retained colours for stops (nil until used)

	grid    *results.Grid
	anchors map[int]colorscale.Anchors // by column ordinal, for grid
	cov     colstyle.Coverage

	gen      int // bumped when the grid or the coloured columns change
	running  bool
	timer    *time.Timer
	cancel   context.CancelFunc
	last     time.Time
	lastDur  time.Duration
	rowsThen int64
	wantCols []int // ordinals of the coloured columns the anchors were scanned for
}

// SetScaleStops sets the low, middle and high colours of background
// scales (the theme or appearance changed) and redraws.
func (p *ResultsPane) SetScaleStops(stops [3]colorscale.RGB) {
	if stops == p.scales.stops {
		return
	}

	p.scales.stops = stops
	p.releaseShades()

	if p.grid != nil {
		p.Table.Redraw()
	}
}

func (p *ResultsPane) releaseShades() {
	for i, c := range p.scales.shades {
		if c != objc.Nil {
			objc.Release(c)
			p.scales.shades[i] = objc.Nil
		}
	}
}

// shade is the retained colour of step i.
func (p *ResultsPane) shade(i int) objc.ID {
	if p.scales.stops == ([3]colorscale.RGB{}) {
		p.scales.stops = scaleStops(theme.Default().Light.Scale) // no theme applied yet
	}

	if p.scales.shades[i] == objc.Nil {
		c := colstyle.Shades(p.scales.stops)[i]
		p.scales.shades[i] = objc.Retain(appkit.RGB(c.R, c.G, c.B, 1))
	}

	return p.scales.shades[i]
}

// cellFill is the background of column i's cell holding v: nil without a
// scale, before its scan, for NULL and for values that are not finite.
func (p *ResultsPane) cellFill(i int, v any) objc.ID {
	if _, ok := p.styleOf(i).Background.Mode(); !ok || p.scales.grid != p.grid {
		return objc.Nil
	}

	a, ok := p.scales.anchors[i]
	if !ok {
		return objc.Nil
	}

	f, ok := scaleFloat(p.cols[i].Type, v)
	if !ok {
		return objc.Nil
	}

	step, ok := colstyle.Shade(a, f)
	if !ok {
		return objc.Nil
	}

	return p.shade(step)
}

func scaleFloat(typ string, v any) (float64, bool) {
	switch x := v.(type) {
	case int64:
		return float64(x), typ == results.TypeInt64
	case float64:
		return x, typ == results.TypeFloat64 && !math.IsNaN(x) && !math.IsInf(x, 0)
	case string:
		if typ != results.TypeNumeric && typ != results.TypeBigNumeric {
			return 0, false
		}

		f, err := strconv.ParseFloat(x, 64)

		return f, err == nil
	}

	return 0, false
}

// backgroundColumns lists the coloured columns of the grid with their ordinals.
func (p *ResultsPane) backgroundColumns() []backgroundCol {
	var out []backgroundCol

	for i, c := range p.cols {
		if _, ok := p.styleOf(i).Background.Mode(); ok {
			out = append(out, backgroundCol{index: i, col: c})
		}
	}

	return out
}

// colouredCount is how many columns have a background.
func (p *ResultsPane) colouredCount() int { return len(p.backgroundColumns()) }

// syncScales starts or schedules a scan when the coloured columns, the
// grid or its rows changed (main thread). A scan already running is left
// to finish; it reschedules on its return.
func (p *ResultsPane) syncScales() {
	sc := &p.scales
	cols := p.backgroundColumns()

	want := make([]int, len(cols))
	for i, bc := range cols {
		want[i] = bc.index
	}

	if p.grid != sc.grid || !slices.Equal(want, sc.wantCols) {
		p.stopScan()
		sc.grid, sc.wantCols, sc.anchors = p.grid, want, nil
		sc.cov, sc.last, sc.lastDur, sc.rowsThen = colstyle.Coverage{}, time.Time{}, 0, 0
	}

	if p.grid == nil || len(cols) == 0 || sc.running || sc.timer != nil {
		return
	}

	rows, _, complete := p.grid.Size()

	at, ok := colstyle.NextScan(time.Now(), sc.last, sc.lastDur, sc.rowsThen, rows, complete)
	if !ok {
		return
	}

	if wait := time.Until(at); wait > 0 {
		gen := sc.gen
		sc.timer = time.AfterFunc(wait, func() {
			p.post(func() {
				if sc.gen == gen {
					sc.timer = nil
					p.syncScales()
				}
			})
		})

		return
	}

	p.startScan(cols, rows)
}

func (p *ResultsPane) startScan(cols []backgroundCol, rows int64) {
	sc := &p.scales
	ctx, cancel := context.WithTimeout(context.Background(), scaleScanTimeout)
	sc.cancel, sc.running, sc.last, sc.rowsThen = cancel, true, time.Now(), rows
	g, gen := p.grid, sc.gen

	rcols := make([]results.Column, len(cols))
	for i, bc := range cols {
		rcols[i] = bc.col
	}

	go func() {
		defer cancel()

		start := time.Now()
		scales, cov, err := colstyle.ScanStats(ctx, g, rcols, 0)
		dur := time.Since(start)

		p.post(func() {
			if sc.gen != gen {
				return
			}

			sc.running, sc.lastDur, sc.cancel = false, dur, nil

			if err != nil {
				slog.Default().Warn("background scale scan", "err", err)

				return
			}

			anchors := make(map[int]colorscale.Anchors, len(cols))

			for i, bc := range cols {
				if !scales[i].OK {
					continue
				}

				m, _ := p.styleOf(bc.index).Background.Mode()
				anchors[bc.index] = scales[i].Stats.Anchors(m)
			}

			sc.anchors, sc.cov = anchors, cov
			p.Table.Redraw()

			if p.run != nil {
				p.setStatus() // the partial-rows note
			}

			p.syncScales() // rows may have arrived meanwhile
		})
	}()
}

// stopScan abandons a running or scheduled scan.
func (p *ResultsPane) stopScan() {
	sc := &p.scales
	sc.gen++
	sc.running = false

	if sc.cancel != nil {
		sc.cancel()
		sc.cancel = nil
	}

	if sc.timer != nil {
		sc.timer.Stop()
		sc.timer = nil
	}
}

// scaleNote says when colours come from part of the rows: not all rows
// are loaded yet, or a column has more values than a scale reads.
func (p *ResultsPane) scaleNote() []string {
	sc := &p.scales
	if p.grid == nil || sc.grid != p.grid || len(sc.anchors) == 0 {
		return nil
	}

	s := p.shownSnap()

	switch {
	case sc.cov.Truncated:
		return []string{"colours from the first " + app.CountInt(colorscale.MaxValues) + " values"}
	case s.More || s.LoadingMore || s.TotalRows > sc.cov.Rows:
		total := max(s.TotalRows, sc.cov.Rows)

		return []string{"colours from " + app.CountInt(sc.cov.Rows) + " of " + app.CountInt(total) + " rows"}
	}

	return nil
}

// backgroundItems is the Background submenu of column i.
func (p *ResultsPane) backgroundItems(i int, st colstyle.Style) []appkit.MenuItem {
	enabled := colstyle.BackgroundEnabled(p.cols[i].Type)
	_, coloured := st.Background.Mode()
	full := !coloured && p.colouredCount() >= colstyle.MaxBackgroundColumns

	items := make([]appkit.MenuItem, 0, len(colstyle.Backgrounds)+2)

	for j, k := range colstyle.Backgrounds {
		it := appkit.MenuItem{Title: colstyle.BackgroundTitle(k)}
		if enabled && (k == colstyle.BackgroundNone || !full) {
			it.Run = func() {
				next := p.styleOf(i)
				next.Background = colstyle.Background{Kind: k}
				p.setStyle(i, next)
			}
			it.Checked = func() bool { return st.Background.Kind == k }
		}

		items = append(items, it)

		if j == 0 {
			items = append(items, appkit.MenuItem{})
		}
	}

	if enabled && full {
		items = append(items, appkit.MenuItem{}, appkit.MenuItem{
			Title: "At most " + strconv.Itoa(colstyle.MaxBackgroundColumns) + " coloured columns",
		})
	}

	return items
}

// scaleStops parses a theme palette's scale stops.
func scaleStops(s theme.ScaleColors) [3]colorscale.RGB {
	var out [3]colorscale.RGB

	for i, h := range []string{s.Low, s.Mid, s.High} {
		if c, err := theme.ParseColor(h); err == nil {
			out[i] = colorscale.RGB{R: c.R, G: c.G, B: c.B}
		}
	}

	return out
}

// CellShade is the background step of the cell at (line, column i) and
// whether it has one (smoke and tests).
func (p *ResultsPane) CellShade(line, i int) (int, bool) {
	cells, ok := p.src.lineCells(p.grid, p.gridLine(int64(line)))
	if !ok || i >= len(cells) || cells[i].Kind != results.Value {
		return 0, false
	}

	a, ok := p.scales.anchors[i]
	if !ok || p.scales.grid != p.grid {
		return 0, false
	}

	f, ok := scaleFloat(p.cols[i].Type, cells[i].V)
	if !ok {
		return 0, false
	}

	return colstyle.Shade(a, f)
}

// ScalesReady reports whether every coloured column has its anchors
// (smoke and tests).
func (p *ResultsPane) ScalesReady() bool {
	cols := p.backgroundColumns()

	return len(cols) > 0 && p.scales.grid == p.grid && len(p.scales.anchors) == len(cols) && !p.scales.running
}

// ScaleStops are the stops in use (smoke and tests).
func (p *ResultsPane) ScaleStops() [3]colorscale.RGB { return p.scales.stops }
