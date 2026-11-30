//go:build darwin

package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

const (
	colMinWidth         = 48.0
	colMaxWidth         = 360.0
	colPadding          = 18.0
	sampleLines         = 200
	statusInset         = 10.0
	tickInterval        = 200 * time.Millisecond
	maxCopyLines        = 100_000
	colPrefix           = "c"
	statusFontSize      = 11.0
	defaultGridFontSize = 12.0
)

// ResultsPane shows the current run: a status line over the result grid.
type ResultsPane struct {
	View  objc.ID
	Table *appkit.Table

	// Inspect receives a double-clicked row and the clicked value's path.
	Inspect func(fields []results.Field, row []any, index int64, path string)
	// ExportMenu builds the Export submenu for the context menu.
	ExportMenu func() appkit.MenuItem
	// Explain explains a failed run for the banner (nil: app.Explain).
	Explain func(app.RunSnapshot) app.Problem
	// Banner explains failures (red box under the status line).
	Banner   *appkit.Banner
	bannerID int // ID of the run whose failure the banner showed (0: none)
	noteID   int // ID of the run whose note the banner showed (0: none)
	// NullColor and NumberColor come from the theme (nil = system colors).
	NullColor, NumberColor objc.ID
	// OnZoomScroll receives a ⌘-scroll over the grid in points (positive
	// zooms in).
	OnZoomScroll func(dy float64)
	// Notify shows an app message, such as why a copy was refused (nil:
	// dropped).
	Notify func(string)

	status, empty objc.ID

	src      *gridSource
	run      *app.Run
	snap     app.RunSnapshot
	grid     *results.Grid
	cols     []results.Column
	gutterW  float64 // the gutter width last applied
	lines    int64
	fontSize float64

	post     func(func()) // the window's main-thread dispatch (Shell.main)
	jsonCols int          // Copy Row as Indented JSON's layout width ([ui.results] json_width)
	ticking  bool
	asking   bool // a FetchMore is queued
	problem  bool // the banner shows an app error (ShowProblem), not the run's

	// Column presentation (results_columns_darwin.go): the formats and
	// alignment of the shown results' columns.
	style columnStyles
}

// newResultsPane builds a results pane whose deferred work goes through
// post (Shell.main).
func newResultsPane(post func(func())) *ResultsPane {
	p := &ResultsPane{post: post, jsonCols: results.DefaultColumns}
	p.src = &gridSource{p: p}

	p.Table = appkit.NewTable(p.src, appkit.TableOptions{
		Copy: p.copyLines, Menu: p.menu, OnDoubleClick: p.inspectLine,
		HeaderMenu: p.headerMenu,
		// Columns fit the header and the first lines as they arrive.
		AutoFit: true, Fit: appkit.FitLimits{Pad: colPadding, Min: colMinWidth, Max: colMaxWidth},
		OnCommandScroll: func(dy float64, precise bool) {
			if p.OnZoomScroll != nil {
				p.OnZoomScroll(wheelPoints(dy, precise))
			}
		},
	})
	p.fontSize = p.Table.FontSize()
	p.status = appkit.WrappingLabel("", statusFontSize)
	objc.Msg(p.status, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))
	p.empty = appkit.SecondaryLabel(runPlaceholder("⌘↩"))

	p.Banner = appkit.NewBanner()

	// Status line, error banner (hidden unless something failed), grid.
	// The stack drops hidden views from the layout.
	top := appkit.VStack(6, statusInset, p.status, p.Banner.View)
	p.View = appkit.NewView()

	for _, v := range []objc.ID{top, p.Table.Scroll} {
		appkit.UseAutoLayout(v)
		objc.Msg(p.View, "addSubview:", v)
	}

	appkit.AddCenteredWrapping(p.View, p.empty, 16)

	lead, trail := appkit.Anchor(p.View, "leadingAnchor"), appkit.Anchor(p.View, "trailingAnchor")
	appkit.Activate(
		appkit.Equal(appkit.Anchor(top, "topAnchor"), appkit.Anchor(p.View, "topAnchor"), 6),
		appkit.Equal(appkit.Anchor(top, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(top, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "topAnchor"), appkit.Anchor(top, "bottomAnchor"), 6),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "leadingAnchor"), lead, 0),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "trailingAnchor"), trail, 0),
		appkit.Equal(appkit.Anchor(p.Table.Scroll, "bottomAnchor"), appkit.Anchor(p.View, "bottomAnchor"), 0),
	)

	appkit.SetHidden(p.Table.Scroll, true)

	return p
}

// Show switches to a new run. The previous run is cancelled and its spill
// file released off the main thread.
func (p *ResultsPane) Show(r *app.Run) {
	if old := p.run; old != nil && old != r {
		go old.Close()
	}

	p.run, p.grid, p.cols, p.lines, p.fontSize, p.problem = r, nil, nil, 0, p.Table.FontSize(), false
	p.src.forget()
	p.Table.SetColumns(nil)
	p.Table.Reload()
	appkit.SetHidden(p.Table.Scroll, true)
	appkit.SetHidden(p.empty, true)
	p.Banner.Hide()
	p.Update(r)
}

// ShowProblem shows an explained app error (not the run's): the banner
// with details and what to do, over the status line, until the next run
// or ClearProblem.
func (p *ResultsPane) ShowProblem(pr app.Problem) {
	p.problem = true

	// The banner says it all; the status line keeps the text for checks.
	appkit.SetString(p.status, "✕ "+pr.Title)
	appkit.SetHidden(p.status, true)
	appkit.SetHidden(p.empty, true)
	p.Banner.ShowStyled(pr.Title, pr.Detail, pr.Hint, pr.Warning)
}

// RefreshFailure explains run id's failure again in the banner it already
// shows (the error moved in the editor). An app error shown over it, or
// another run, is left alone.
func (p *ResultsPane) RefreshFailure(id int) {
	if p.problem || p.run == nil || p.snap.ID != id || p.bannerID != id || p.snap.State != app.RunFailed {
		return
	}

	pr := app.Explain(p.snap.Err)
	if p.Explain != nil {
		pr = p.Explain(p.snap)
	}

	p.Banner.ShowStyled(pr.Title, pr.Detail, pr.Hint, pr.Warning)
}

// ClearProblem hides an app error ShowProblem left up and shows the run's
// status again, with the run's own failure banner or note if it had one.
func (p *ResultsPane) ClearProblem() {
	if !p.problem {
		return
	}

	p.problem = false
	p.Banner.Hide()

	if p.run != nil {
		p.bannerID, p.noteID = 0, 0 // let the run show its own banner again
		p.setStatus()
		p.showNote()

		return
	}

	appkit.SetString(p.status, "")
	appkit.SetHidden(p.empty, false)
}

// Reset stops and forgets the current run (the pane shows its empty text).
func (p *ResultsPane) Reset() {
	if old := p.run; old != nil {
		go old.Close()
	}

	// The snapshot holds the grid, its caches and the first page: drop it
	// so the pane does not keep the last run alive.
	p.run, p.snap, p.grid, p.cols, p.lines, p.problem = nil, app.RunSnapshot{}, nil, nil, 0, false
	p.src.forget()
	p.Table.SetColumns(nil)
	p.Table.Reload()
	appkit.SetHidden(p.Table.Scroll, true)
	p.Banner.Hide()
	appkit.SetString(p.status, "")
	appkit.SetHidden(p.empty, false)
}

// SetEmptyText changes the text shown before anything runs.
func (p *ResultsPane) SetEmptyText(text string) { appkit.SetString(p.empty, text) }

// Current returns the run being shown (nil before the first run).
func (p *ResultsPane) Current() *app.Run { return p.run }

// Snapshot returns the shown run's state as of its last update; false
// when no run is shown.
func (p *ResultsPane) Snapshot() (app.RunSnapshot, bool) { return p.snap, p.run != nil }

// StatusText returns the status line (smoke checks).
func (p *ResultsPane) StatusText() string { return objc.GoString(objc.Msg(p.status, "stringValue")) }

// StatusView returns the status label (smoke checks).
func (p *ResultsPane) StatusView() objc.ID { return p.status }

// EmptyView returns the empty placeholder label (smoke checks).
func (p *ResultsPane) EmptyView() objc.ID { return p.empty }

// Update refreshes the pane for r (main thread; stale runs are ignored).
func (p *ResultsPane) Update(r *app.Run) {
	if r != p.run {
		return
	}

	p.snap = r.Snapshot()

	gridAdded := p.snap.Grid != nil && p.grid == nil
	if gridAdded {
		p.grid = p.snap.Grid
		p.cols = p.grid.Columns()
		p.fontSize = p.Table.FontSize()
		appkit.SetHidden(p.Table.Scroll, false)
	}

	if p.grid != nil {
		if !gridAdded {
			p.checkFontSize(true)
		}

		_, lines, _ := p.grid.Size()
		switch {
		case gridAdded:
			p.lines = lines
			p.Table.SetColumns(p.columns())
			p.Table.Reload()
			p.Table.ScrollToTop()
		case lines != p.lines:
			first := p.lines == 0
			p.lines = lines

			// The table refits while its sample of lines fills.
			p.Table.NoteRowsChanged()

			if first {
				p.Table.ScrollToTop()
			}
		}

		if !gridAdded {
			p.syncGutter()
		}
	}

	p.setStatus()
	p.showNote()
	p.tick()
}

// showNote shows a finished run's neutral note (a table without columns)
// in the quiet banner style, once per run.
func (p *ResultsPane) showNote() {
	if p.snap.State != app.RunDone || p.snap.Note == "" || p.noteID == p.snap.ID {
		return
	}

	p.noteID = p.snap.ID
	p.Banner.ShowNote(p.snap.Note, "", "")
	appkit.SetHidden(p.empty, true)
}

// NoteShown returns the banner's title and whether it shows in the quiet
// note style (smoke checks).
func (p *ResultsPane) NoteShown() (title string, quiet bool) {
	title, _, _ = p.Banner.Text()

	return title, p.Banner.Visible() && p.Banner.Quiet()
}

// tick keeps the elapsed time moving while the run is active.
func (p *ResultsPane) tick() {
	active := p.snap.State == app.RunRunning || p.snap.State == app.RunFetching
	if !active || p.ticking {
		return
	}

	p.ticking = true
	r := p.run

	time.AfterFunc(tickInterval, func() {
		p.post(func() {
			p.ticking = false

			// A run that finished meanwhile was already rendered; updating
			// again could cover an app error shown since (ShowProblem).
			if r == p.run && (p.snap.State == app.RunRunning || p.snap.State == app.RunFetching) {
				p.Update(r)
			}
		})
	})
}

func (p *ResultsPane) setStatus() {
	s := p.snap
	color := "secondaryLabelColor"

	var text string

	switch s.State {
	case app.RunRunning:
		text = "Running… " + seconds(s.Elapsed)
		if s.Stages > 0 {
			text += fmt.Sprintf(" · %d/%d stages", s.StagesDone, s.Stages)
		}

		if s.Job != nil {
			text += " · " + s.Job.JobID
		}
	case app.RunFetching:
		rows, _, _ := p.grid.Size()
		text = fmt.Sprintf("Loading results… %s rows · %s", app.Count(uint64(rows)), seconds(s.Elapsed)) //nolint:gosec // non-negative
	case app.RunDone:
		text = p.doneText()
	case app.RunFailed:
		// Once per run: later updates must not cover an app error
		// shown since.
		if p.bannerID != s.ID {
			p.bannerID, p.problem = s.ID, false
			pr := app.Explain(s.Err)
			if p.Explain != nil {
				pr = p.Explain(s)
			}

			p.Banner.ShowStyled(pr.Title, pr.Detail, pr.Hint, pr.Warning)
		}

		text = "Failed after " + seconds(s.Elapsed)
	case app.RunCancelled:
		text = "Cancelled after " + seconds(s.Elapsed)
	}

	appkit.SetHidden(p.status, false)
	appkit.SetString(p.status, text)
	objc.Msg(p.status, "setTextColor:", objc.Msg(objc.Cls("NSColor"), color))
}

func (p *ResultsPane) doneText() string {
	s := p.snap
	parts := []string{}

	if s.Kind == "preview" {
		parts = append(parts, s.Title)
	}

	if p.grid != nil {
		parts = append(parts, p.rowsText()...)
	} else if res := s.Result; res != nil {
		switch {
		case res.DMLAffected > 0:
			parts = append(parts, fmt.Sprintf("✓ %s rows affected", app.Count(uint64(res.DMLAffected))))
		case res.Statement != "":
			parts = append(parts, "✓ "+res.Statement+" completed")
		default:
			parts = append(parts, "✓ completed")
		}
	}

	if res := s.Result; res != nil {
		if res.BytesProc > 0 {
			parts = append(parts, noBreak(app.Bytes(res.BytesProc))+"\u00a0read")
		}

		if res.BytesBilled > 0 {
			parts = append(parts, noBreak(app.Bytes(res.BytesBilled))+"\u00a0billed")
		}

		if res.CacheHit {
			parts = append(parts, "cached")
		}
	}

	if s.SlotMs > 0 {
		parts = append(parts, "slot\u00a0"+seconds(time.Duration(s.SlotMs)*time.Millisecond))
	}

	parts = append(parts, seconds(s.Elapsed))

	return strings.Join(parts, " · ")
}

func noBreak(s string) string { return strings.ReplaceAll(s, " ", "\u00a0") }

func seconds(d time.Duration) string {
	if d < time.Second {
		return strconv.FormatInt(d.Milliseconds(), 10) + "\u00a0ms"
	}

	return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "\u00a0s"
}

// columns builds table columns: a row-number gutter, then one per leaf.
// The table fits the leaf columns to their header and first lines.
func (p *ResultsPane) columns() []appkit.TableColumn {
	p.gutterW = p.gutterWidth()
	out := []appkit.TableColumn{{ID: gutterID, Title: gutterTitle, Width: p.gutterW, MinWidth: gutterMinWidth, Fixed: true}}

	for i, c := range p.cols {
		out = append(out, appkit.TableColumn{
			ID: colPrefix + strconv.Itoa(i), Title: c.Name, ToolTip: c.Name + " · " + c.Type,
			Width: colMinWidth, MinWidth: colMinWidth, Align: p.cellAlign(i),
		})
	}

	return out
}

// gutterWidth is the row-number gutter's width: the widest row number the
// result will show, at the pane's font size.
func (p *ResultsPane) gutterWidth() float64 {
	if p.fontSize <= 0 {
		p.fontSize = p.Table.FontSize()
	}

	var rows int64
	if p.grid != nil {
		rows, _, _ = p.grid.Size()
	}

	return rowGutterWidth(p.Table, max(rows, p.snap.TotalRows))
}

// syncGutter widens or narrows the gutter when the widest row number
// changes, as rows stream in or the total becomes known.
func (p *ResultsPane) syncGutter() {
	if w := p.gutterWidth(); w != p.gutterW {
		p.gutterW = w
		p.Table.SetColumnWidth(gutterID, w)
	}
}

// lineCells returns the first n cells of a visual line in dst (cells that
// cannot be read are blank).
func lineCells(g *results.Grid, line int64, n int, dst []results.Cell) []results.Cell {
	dst, _, err := g.LineCells(line, dst)
	if err != nil || len(dst) != n {
		dst = dst[:0]
		for range n {
			dst = append(dst, results.Cell{Kind: results.Blank})
		}
	}

	return dst
}

// SetFontSize zooms the grid: its font, the row height and the gutter.
func (p *ResultsPane) SetFontSize(size float64) {
	p.Table.SetFontSize(size)
	p.Table.SetRowHeight(gridRowHeight(p.Table.FontSize()))
	p.checkFontSize(true)
}

func (p *ResultsPane) checkFontSize(sync bool) {
	// NewTable asks for the row count before p.Table is set.
	if p.Table == nil {
		return
	}

	fs := p.Table.FontSize()
	if fs <= 0 || fs == p.fontSize {
		return
	}

	p.fontSize = fs
	if p.grid == nil {
		return
	}

	if sync {
		p.applyColumnWidths()

		return
	}

	grid := p.grid
	p.post(func() {
		if p.grid == grid && p.fontSize == fs {
			p.applyColumnWidths()
		}
	})
}

// applyColumnWidths resizes the gutter for the font size; the table refits
// the other columns itself.
func (p *ResultsPane) applyColumnWidths() { p.syncGutter() }

func columnIndex(id string) (int, bool) {
	if !strings.HasPrefix(id, colPrefix) {
		return 0, false
	}

	i, err := strconv.Atoi(id[len(colPrefix):])

	return i, err == nil
}

// gridSource adapts the current grid to appkit.TableSource.
type gridSource struct {
	p *ResultsPane

	// The table asks for a line's cells one column at a time; the cells of
	// the last line are kept so a line costs one grid lookup. Appended rows
	// never change, so (grid, line) identifies the cells.
	memoGrid  *results.Grid
	memoLine  int64
	memoCells []results.Cell
}

// forget drops the memoized line: it would keep the last drawn grid
// reachable after the pane moved to another run (or to none).
func (s *gridSource) forget() {
	clear(s.memoCells[:cap(s.memoCells)]) // values point into the rows, even past len
	s.memoGrid, s.memoCells = nil, s.memoCells[:0]
	if s.p != nil { // tests use a bare source
		s.p.forgetStyleCaches()
	}
}

// lineCells returns the cells of a visual line, reusing the last lookup.
func (s *gridSource) lineCells(g *results.Grid, line int64) ([]results.Cell, bool) {
	if s.memoGrid != g || s.memoLine != line {
		cells, _, err := g.LineCells(line, s.memoCells)
		s.memoCells = cells

		if err != nil {
			s.memoGrid = nil

			return nil, false
		}

		s.memoGrid, s.memoLine = g, line
	}

	return s.memoCells, true
}

func (s *gridSource) NumberOfRows() int {
	s.p.checkFontSize(false)

	return int(s.p.lines)
}

func (s *gridSource) CellText(row int, column string) appkit.CellText {
	g := s.p.grid
	if g == nil {
		return appkit.CellText{}
	}

	if column == gutterID {
		pos, err := g.Locate(int64(row))
		if err != nil || !pos.First() {
			return appkit.CellText{}
		}

		return appkit.CellText{Text: app.Count(uint64(pos.Row + 1)), Secondary: true, Right: true} //nolint:gosec // non-negative
	}

	i, ok := columnIndex(column)
	if !ok || i >= len(s.p.cols) {
		return appkit.CellText{}
	}

	if i == 0 {
		s.p.nearEnd(row)
	}

	return s.FitText(row, column)
}

// FitText is CellText without the drawing side effect (asking for more
// rows near the end), for auto-fit's sampling.
func (s *gridSource) FitText(row int, column string) appkit.CellText {
	g := s.p.grid
	if g == nil {
		return appkit.CellText{}
	}

	i, ok := columnIndex(column)
	if !ok || i >= len(s.p.cols) {
		return appkit.CellText{}
	}

	cells, ok := s.lineCells(g, int64(row))
	if !ok || i >= len(cells) {
		return appkit.CellText{}
	}

	switch cell := cells[i]; cell.Kind {
	case results.Null:
		return appkit.CellText{Text: "null", Secondary: true, Italic: true, Color: s.p.NullColor, Align: s.p.cellAlign(i)}
	case results.Value:
		c := appkit.CellText{Text: s.p.cellText(i, cell.V), Right: s.p.cols[i].Numeric(), Align: s.p.cellAlign(i)}
		if c.Right {
			c.Color = s.p.NumberColor
		}

		return c
	case results.Blank:
	}

	return appkit.CellText{}
}

func (s *gridSource) RowSeparator(row int) bool {
	if s.p.grid == nil {
		return false
	}

	pos, err := s.p.grid.Locate(int64(row))

	return err == nil && pos.Last()
}

// inspectLine opens the value inspector on the double-clicked cell.
func (p *ResultsPane) inspectLine(line int) {
	if p.grid == nil || p.Inspect == nil {
		return
	}

	pos, err := p.grid.Locate(int64(line))
	if err != nil {
		return
	}

	row, err := p.grid.Row(pos.Row)
	if err != nil {
		return
	}

	path := ""
	if i, ok := columnIndex(p.Table.ClickedColumn()); ok && i < len(p.cols) {
		path = results.ColumnPath(p.grid.Fields(), row, p.cols[i], pos.Sub)
	}

	p.Inspect(p.grid.Fields(), row, pos.Row, path)
}

// InspectCell opens the value inspector for (line, column index) (smoke).
func (p *ResultsPane) InspectCell(line, col int) {
	if p.grid == nil || p.Inspect == nil {
		return
	}

	pos, err := p.grid.Locate(int64(line))
	if err != nil {
		return
	}

	if row, err := p.grid.Row(pos.Row); err == nil {
		p.Inspect(p.grid.Fields(), row, pos.Row, results.ColumnPath(p.grid.Fields(), row, p.cols[col], pos.Sub))
	}
}

// copyLines renders selected visual lines as TSV, exactly as displayed.
func (p *ResultsPane) copyLines(lines []int) string {
	if p.grid == nil || len(lines) == 0 {
		return ""
	}

	if len(lines) > maxCopyLines {
		lines = lines[:maxCopyLines]
	}

	var b strings.Builder

	for i, c := range p.cols {
		if i > 0 {
			b.WriteByte('\t')
		}

		b.WriteString(c.Name)
	}

	b.WriteByte('\n')

	var cells []results.Cell

	for _, line := range lines {
		cells = lineCells(p.grid, int64(line), len(p.cols), cells)

		for i, c := range p.cols {
			if i > 0 {
				b.WriteByte('\t')
			}

			switch cell := cells[i]; cell.Kind {
			case results.Value:
				b.WriteString(results.FormatCell(c.Type, cell.V))
			case results.Null:
				b.WriteString("null")
			case results.Blank:
			}
		}

		b.WriteByte('\n')
	}

	return b.String()
}

// copyNDJSON renders the logical rows behind the selected lines as NDJSON
// (one compact JSON object per line).
func (p *ResultsPane) copyNDJSON(lines []int) string {
	if p.grid == nil {
		return ""
	}

	var (
		b    []byte
		seen = make(map[int64]bool)
	)

	for _, line := range lines {
		pos, err := p.grid.Locate(int64(line))
		if err != nil || seen[pos.Row] {
			continue
		}

		seen[pos.Row] = true

		if row, err := p.grid.Row(pos.Row); err == nil {
			b = results.AppendRowJSON(b, p.grid.Fields(), row)
			b = append(b, '\n')
		}
	}

	return string(b)
}

// lineRow returns the logical row behind visual line.
func (p *ResultsPane) lineRow(line int) ([]any, bool) {
	if p.grid == nil {
		return nil, false
	}

	pos, err := p.grid.Locate(int64(line))
	if err != nil {
		return nil, false
	}

	row, err := p.grid.Row(pos.Row)

	return row, err == nil
}

// copyRow copies the logical row behind line in form, built off the main
// thread; a refused copy (past app.MaxCopyBytes) goes to Notify.
func (p *ResultsPane) copyRow(form app.RowCopy, line int) {
	if row, ok := p.lineRow(line); ok {
		copyRowLater(p.post, p.Notify, form, p.grid.Fields(), row, p.jsonCols)
	}
}

// rowCopyText is what copyRow copies for line, built at once (smoke).
func (p *ResultsPane) rowCopyText(form app.RowCopy, line int) string {
	row, ok := p.lineRow(line)
	if !ok {
		return ""
	}

	text, _ := app.CopyRow(form, p.grid.Fields(), row, p.jsonCols)

	return text
}

// SetJSONColumns sets Copy Row as Indented JSON's layout width
// ([ui.results] json_width).
func (p *ResultsPane) SetJSONColumns(cols int) { p.jsonCols = cols }

// CopyText returns what a results context-menu item copies for line, with
// lines selected (smoke checks); ok is false when the menu lacks it.
func (p *ResultsPane) CopyText(title string, line int, lines []int) (string, bool) {
	switch title {
	case "Copy Row as JSON":
		return p.rowCopyText(app.CopyRowJSON, line), p.hasMenuItem(line, title)
	case "Copy Row as Indented JSON":
		return p.rowCopyText(app.CopyRowIndented, line), p.hasMenuItem(line, title)
	case "Copy Rows as NDJSON":
		return p.copyNDJSON(lines), p.hasMenuItem(line, title)
	}

	return "", false
}

// RunMenuItem runs the context-menu item titled title for line, as a
// click on it would; false when the menu lacks it (smoke checks).
func (p *ResultsPane) RunMenuItem(title string, line int) bool {
	for _, it := range p.menu(line, "") {
		if it.Title == title && it.Run != nil {
			it.Run()

			return true
		}
	}

	return false
}

func (p *ResultsPane) hasMenuItem(line int, title string) bool {
	for _, it := range p.menu(line, "") {
		if it.Title == title {
			return true
		}
	}

	return false
}

func (p *ResultsPane) menu(row int, column string) []appkit.MenuItem {
	if p.grid == nil || row < 0 {
		return nil
	}

	lines := p.Table.SelectedRows()
	if len(lines) == 0 || !slices.Contains(lines, row) {
		lines = []int{row}
	}

	items := []appkit.MenuItem{
		{Title: "Auto-fit Column Widths", Symbol: "arrow.left.and.right", Run: p.AutoFit},
		{},
		{Title: "Copy Rows", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(p.copyLines(lines)) }},
		{Title: "Copy Row as JSON", Symbol: "curlybraces", Run: func() { p.copyRow(app.CopyRowJSON, row) }},
		{Title: "Copy Row as Indented JSON", Symbol: "curlybraces", Run: func() { p.copyRow(app.CopyRowIndented, row) }},
		{Title: "Copy Rows as NDJSON", Symbol: "curlybraces", Run: func() { appkit.CopyToPasteboard(p.copyNDJSON(lines)) }},
	}

	if i, ok := columnIndex(column); ok && i < len(p.cols) {
		if cell, _, err := p.grid.Cell(int64(row), i); err == nil && cell.Kind == results.Value {
			value := results.FormatValue(p.cols[i].Type, cell.V)
			items = append(items, appkit.MenuItem{}, appkit.MenuItem{
				Title: "Copy Cell Value", Symbol: "doc.on.doc", Run: func() { appkit.CopyToPasteboard(value) },
			})
		}
	}

	if p.ExportMenu != nil {
		items = append(items, appkit.MenuItem{}, p.ExportMenu())
	}

	return items
}

// fetchAhead is how close (in lines) to the end of the loaded rows the grid
// asks for the next window.
const fetchAhead = 300

// nearEnd asks the run for more rows when the table draws a line close to
// the end of what is loaded (outside the drawing callback).
func (p *ResultsPane) nearEnd(line int) {
	if int64(line) >= p.lines-fetchAhead {
		p.requestMore()
	}
}

// requestMore asks the run for the next window (once at a time).
func (p *ResultsPane) requestMore() {
	if p.asking || p.run == nil || !p.snap.More || p.snap.LoadingMore {
		return
	}

	p.asking = true
	run := p.run

	p.post(func() {
		p.asking = false
		run.FetchMore(app.DefaultFetchWindow)
	})
}

// AutoFit re-sizes the columns to the header and the sampled rows, in
// place: the columns keep their order and the view its scroll position.
// Columns the user resized are fitted again too.
func (p *ResultsPane) AutoFit() {
	if p.grid != nil {
		p.Table.ResetColumnWidths()
	}
}

// LoadedRows returns loaded rows and whether more can be fetched (smoke).
func (p *ResultsPane) LoadedRows() (rows int64, more bool) {
	if p.grid == nil {
		return 0, false
	}

	rows, _, _ = p.grid.Size()

	return rows, p.snap.More
}

// ColumnWidth returns a result column's width (smoke checks).
func (p *ResultsPane) ColumnWidth(i int) float64 {
	col := objc.Msg(p.Table.View, "tableColumnWithIdentifier:", objc.String(colPrefix+strconv.Itoa(i)))
	if col == objc.Nil {
		return 0
	}

	return objc.Send[float64](col, "width")
}

// rowsText describes the loaded rows (and whether more can be fetched).
func (p *ResultsPane) rowsText() []string {
	s := p.snap

	var parts []string

	rows, _, _ := p.grid.Size()

	switch {
	case s.More || s.LoadingMore:
		text := "✓ " + app.CountInt(rows)
		if s.TotalRows > rows {
			text += " of " + app.CountInt(s.TotalRows)
		}

		text += " rows loaded"
		if s.LoadingMore {
			text += " · loading more…"
		} else {
			text += " · scroll for more"
		}

		parts = append(parts, text)
	default:
		parts = append(parts, "✓ "+app.Count(uint64(rows))+" rows") //nolint:gosec // non-negative
	}

	if s.Truncated {
		parts = append(parts, "results truncated")
	}

	if s.FetchErr != nil {
		parts = append(parts, "✕ loading more failed: "+app.Explain(s.FetchErr).Title)
	}

	return parts
}

// runPlaceholder is the empty results text naming Run's shortcut sym.
func runPlaceholder(sym string) string {
	if sym == "" {
		return "Run a query to see results here."
	}

	return "Run a query with " + sym + " to see results here."
}

// SetRunShortcut shows Run's shortcut sym ("" for none) in the empty
// results text.
func (p *ResultsPane) SetRunShortcut(sym string) {
	appkit.SetString(p.empty, runPlaceholder(sym))
}
