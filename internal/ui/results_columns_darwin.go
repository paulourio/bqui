//go:build darwin

package ui

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/datefmt"
	"github.com/paulourio/bqui/internal/numfmt"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// setUpColumnStyles reads the Mac's number locale, date style and time
// zone and keeps them current; every window's results share one style
// keeper. Relative cells are redrawn every relativeTick.
func (a *App) setUpColumnStyles() {
	a.columnStyles = a.opts.ColumnStyles
	if a.columnStyles == nil {
		a.columnStyles = app.NewColumnStyles(nil, nil, nil)
	}

	a.numberLocale, a.dateStyle, a.timeZone = readNumberLocale(), readDateStyle(), appkit.SystemTimeZone()
	a.columnFormatter = a.newColumnFormatter()

	onLocale := func() {
		a.numberLocale, a.dateStyle = readNumberLocale(), readDateStyle()
		a.refreshColumnFormats()
	}

	if err := appkit.OnLocaleChange(a.NSApp, onLocale); err != nil {
		slog.Default().Warn("column formats will not follow region changes", "err", err)
	}

	if err := appkit.OnTimeZoneChange(a.NSApp, func() { a.timeZone = appkit.SystemTimeZone(); a.refreshColumnFormats() }); err != nil {
		slog.Default().Warn("Time Zone › Local will not follow time zone changes", "err", err)
	}

	a.tickRelative()
}

// relativeTick is how often Relative cells ("3 min ago") are redrawn;
// the finest unit they show is a minute.
const relativeTick = time.Minute

// tickRelative redraws, every relativeTick for the app's life, the grids
// with a Relative column. One timer serves every window, and a grid
// without such a column costs one scan of its column styles.
func (a *App) tickRelative() {
	time.AfterFunc(relativeTick, func() {
		objc.Main(func() { // app-wide: every window's grids
			a.redrawRelative()
			a.tickRelative()
		})
	})
}

func (a *App) redrawRelative() {
	for _, w := range a.windows {
		w.Results.redrawRelative()

		for _, grid := range w.Inspector.dataPanes() {
			grid.redrawRelative()
		}
	}

	for _, w := range a.results {
		w.panes.Results.redrawRelative()
	}

	for _, w := range a.inspectors {
		for _, grid := range w.pane.dataPanes() {
			grid.redrawRelative()
		}
	}
}

// newColumnFormatter builds the column formatter from the Mac's number
// locale and time zone and the [ui.usage] currency symbol.
func (a *App) newColumnFormatter() colstyle.Formatter {
	symbol := colstyle.DefaultCurrencySymbol
	if a.usage != nil {
		symbol = a.usage.Pricing().Symbol
	}

	f, err := colstyle.NewFormatter(a.numberLocale, a.dateStyle, a.timeZone, symbol)
	if err != nil {
		slog.Default().Warn("column formats", "err", err)
	}

	return f
}

// refreshColumnFormats rebuilds the column formatter and redraws every
// window's formatted cells with it (the region, time zone or currency
// symbol changed).
func (a *App) refreshColumnFormats() {
	a.columnFormatter = a.newColumnFormatter()

	for _, w := range a.windows {
		w.Results.SetFormatting(a.columnFormatter)

		for _, grid := range w.Inspector.dataPanes() {
			grid.SetFormatting(a.columnFormatter)
		}
	}

	for _, w := range a.results {
		w.panes.Results.SetFormatting(a.columnFormatter)
	}

	for _, w := range a.inspectors {
		for _, grid := range w.pane.dataPanes() {
			grid.SetFormatting(a.columnFormatter)
		}
	}
}

func readNumberLocale() numfmt.Locale {
	loc, err := appkit.NumberLocale("")
	if err != nil {
		slog.Default().Warn("number formats use en-US", "err", err)
	}

	return loc
}

func readDateStyle() datefmt.Style {
	st, err := appkit.DateStyle("")
	if err != nil {
		slog.Default().Warn("Mac Style dates use en-US", "err", err)
	}

	return st
}

// wireColumnStyles gives the window's results, preview and partitions grids the
// shared style keeper and column formatter.
func (s *Shell) wireColumnStyles() {
	for _, p := range append([]*ResultsPane{s.Results}, s.Inspector.dataPanes()...) {
		p.style.keeper = s.columnStyles
		p.SetFormatting(s.columnFormatter)
	}
}

// resetColumnStyles forgets the column styles of table previews (Reset
// Interface to Defaults) and shows every window's results with the
// styles saved now: a query's stay in its sidecar.
func (a *App) resetColumnStyles() {
	a.columnStyles.Reset()

	for _, w := range a.windows {
		w.Results.ReloadStyles()

		for _, grid := range w.Inspector.dataPanes() {
			grid.ReloadStyles()
		}
	}

	for _, w := range a.results {
		w.panes.Results.ReloadStyles()
	}

	for _, w := range a.inspectors {
		for _, grid := range w.pane.dataPanes() {
			grid.ReloadStyles()
		}
	}
}

// previewStyleKey is the key of a previewed table's column styles.
func previewStyleKey(ref bq.ObjectRef) string {
	return store.ColumnStylesTableKey(ref.Project, ref.Dataset, ref.Table)
}

// Column styles of a results grid (the Results tab and the inspector's
// Preview): the column-title menu, the styles saved per query file or
// previewed table, and the cell text and alignment they give. Copies,
// exports and the inspector read raw values and never come here.

// styleLoadTimeout bounds reading a key's styles from the database.
const styleLoadTimeout = 5 * time.Second

// columnStyles is a pane's column styles.
type columnStyles struct {
	keeper    *app.ColumnStyles // saved styles (nil: kept for the shown results only)
	key       string            // the key styles are saved under ("": not saved)
	styles    colstyle.Styles
	formatter colstyle.Formatter

	// gen is bumped by every key change and clear: a load started under
	// an older one is dropped. cancel stops that load.
	gen    int
	cancel context.CancelFunc
	// loaded is false while the key's saved styles are loading, and stays
	// false when loading failed: changes then apply but are not saved, so
	// a partial set never overwrites the saved record. local holds the
	// changes made while loading, merged when the load arrives.
	loaded bool
	local  []colstyle.Entry

	// perCol is each column's style for the grid perGrid at version ver
	// of styles, so drawing a cell does not search styles.
	ver, perVer int
	perGrid     *results.Grid
	perCol      []colstyle.Style
	// titles are the title looks last applied to titleGrid.
	titleGrid *results.Grid
	titles    []titleLook

	// decGrid..decCols hold the sampled maximum fractional digits of each
	// AlignDecimal column for decGrid at styles version decVer and sort
	// view decSort, scanned over the first decSampled lines (up to
	// decimalSampleRows).
	decGrid    *results.Grid
	decSort    *results.View
	decVer     int
	decSampled int64
	decCols    map[int]decimalColInfo
}

// decimalSampleRows is how many leading lines AlignDecimal samples to size
// its fractional column, matching auto-fit so later pages never shift the dot.
const decimalSampleRows = 200

type decimalColInfo struct {
	sep     string
	maxFrac int
}

// titleLook is how a column's title shows its style: its text (the
// column's new name, if renamed), the column's alignment, italics when
// its cells are in a display format, and a tooltip that names the format
// and a TIMESTAMP's zone.
type titleLook struct {
	text   string
	align  appkit.CellAlign
	italic bool
	tip    string
}

// SetFormatting changes the separators, currency layout and symbol, and
// time zone of formatted cells (the Mac's settings or the currency symbol
// changed).
func (p *ResultsPane) SetFormatting(f colstyle.Formatter) {
	p.style.formatter = f
	if p.style.styles.Len() > 0 {
		p.style.ver++
		p.applyStyles()

		if p.onStyles != nil {
			p.onStyles()
		}
	}
}

// setStyles replaces the styles shown.
func (p *ResultsPane) setStyles(s colstyle.Styles) {
	p.style.styles = s
	p.style.ver++

	if p.onStyles != nil {
		p.onStyles()
	}
}

// numberFormats are the number formats of the columns styled with a
// numeric format, by column name (nil when none). It is a new map each
// call, safe to read off the main thread. O(styled columns), at most
// colstyle.MaxColumns.
func (p *ResultsPane) numberFormats() map[string]numfmt.Spec {
	var out map[string]numfmt.Spec

	for _, e := range p.style.styles.Entries() {
		if spec, ok := p.style.formatter.FormatSpec(e.Style.Format); ok {
			if out == nil {
				out = make(map[string]numfmt.Spec)
			}

			out[e.Column] = spec
		}
	}

	return out
}

// SetStyleKey shows the styles saved under key for the results now
// shown: a query file ID, store.ColumnStylesTableKey for a preview, or
// "" for results whose styles are kept only while they are shown. The
// saved styles are read off the main thread.
func (p *ResultsPane) SetStyleKey(key string) {
	p.dropLoad()
	p.style.key = key
	p.setStyles(colstyle.Styles{})
	p.applyStyles()

	keeper, gen := p.style.keeper, p.style.gen
	p.style.loaded = key == "" || keeper == nil

	if p.style.loaded {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), styleLoadTimeout)
	p.style.cancel = cancel

	go func() {
		defer cancel()

		s, err := keeper.Load(ctx, key)

		p.post(func() {
			if p.style.gen != gen {
				return
			}

			if err != nil {
				slog.Default().Warn("column styles not loaded", "key", key, "err", err)
				p.notifyError("Column styles not loaded; changes apply but are not saved: " + err.Error())

				return
			}

			p.style.loaded = true
			p.mergeLoaded(s)
		})
	}()
}

// ShowStyles shows styles kept only while the results show, as
// SetStyleKey("") does, but starting from s instead of none: a grid's
// default formats, which the Format menu can still change.
func (p *ResultsPane) ShowStyles(s colstyle.Styles) {
	p.SetStyleKey("")
	p.setStyles(s)
	p.applyStyles()
}

// mergeLoaded shows the loaded styles with the changes made while they
// loaded on top, and saves the merge if there were any.
func (p *ResultsPane) mergeLoaded(s colstyle.Styles) {
	local := p.style.local
	p.style.local = nil

	for _, e := range local {
		s, _, _ = s.With(e.Column, e.Style) // names were checked when set
	}

	p.setStyles(s)
	p.applyStyles()

	if len(local) > 0 {
		p.save()
	}
}

// dropLoad abandons the load in flight, if any.
func (p *ResultsPane) dropLoad() {
	p.style.gen++
	p.style.local = nil

	if p.style.cancel != nil {
		p.style.cancel()
		p.style.cancel = nil
	}
}

// StyleKey is the key the pane's column styles are saved under (smoke).
func (p *ResultsPane) StyleKey() string { return p.style.key }

// ColumnIndex is the index of the leaf column named name, -1 if none
// (smoke). Its table column is "c" + the index.
func (p *ResultsPane) ColumnIndex(name string) int {
	for i, c := range p.cols {
		if c.Name == name {
			return i
		}
	}

	return -1
}

// CopyStyles shows from's current column styles, as a copy kept only
// while shown (a results window): edits apply here and are not saved,
// so an older set never overwrites what the main window saved since.
func (p *ResultsPane) CopyStyles(from *ResultsPane) {
	p.dropLoad()
	p.style.keeper, p.style.key, p.style.loaded = nil, "", true
	p.setStyles(from.style.styles)
	p.applyStyles()
}

// ClearStyles forgets the shown results' column styles (the interface
// reset to its defaults); a load in flight is dropped.
func (p *ResultsPane) ClearStyles() {
	p.dropLoad()
	p.style.loaded = true
	p.setStyles(colstyle.Styles{})
	p.applyStyles()
}

// ReloadStyles shows the styles saved under the pane's key now, dropping
// those set since that are not saved.
func (p *ResultsPane) ReloadStyles() { p.SetStyleKey(p.style.key) }

// styleOf is column i's style.
func (p *ResultsPane) styleOf(i int) colstyle.Style {
	if i < 0 || i >= len(p.cols) {
		return colstyle.Style{}
	}

	st := &p.style
	if st.perGrid != p.grid || st.perVer != st.ver || len(st.perCol) != len(p.cols) {
		st.perCol = st.perCol[:0]
		for _, c := range p.cols {
			st.perCol = append(st.perCol, st.styles.Get(c.Name))
		}

		st.perGrid, st.perVer = p.grid, st.ver
	}

	return st.perCol[i]
}

// forgetStyleCaches drops the per-grid caches: they would keep the last
// grid reachable after the pane moved to another run (or to none).
func (p *ResultsPane) forgetStyleCaches() {
	st := &p.style
	st.perGrid, st.perCol, st.titleGrid, st.titles = nil, nil, nil, nil
	st.decGrid, st.decSort, st.decCols, st.decSampled = nil, nil, nil, 0

	p.stopScan()
	p.scales.grid, p.scales.anchors, p.scales.wantCols = nil, nil, nil
}

// syncDecimalAlign updates the sampled maximum fractional digits for every
// AlignDecimal column over the first decimalSampleRows lines, reporting
// whether any column's maximum grew.
func (p *ResultsPane) syncDecimalAlign() bool {
	st := &p.style
	if p.grid == nil {
		st.decGrid, st.decSort, st.decCols, st.decSampled = nil, nil, nil, 0

		return false
	}

	if st.decGrid != p.grid || st.decVer != st.ver || st.decSort != p.sort.view {
		p.resetDecimalCols()
	}

	want := min(p.lines, int64(decimalSampleRows))
	if len(st.decCols) == 0 || st.decSampled >= want {
		st.decSampled = want

		return false
	}

	changed := false
	for line := st.decSampled; line < want; line++ {
		if p.scanDecimalLine(line) {
			changed = true
		}
	}

	st.decSampled = want

	return changed
}

func (p *ResultsPane) resetDecimalCols() {
	st := &p.style

	var cols map[int]decimalColInfo

	for i, c := range p.cols {
		cs := p.styleOf(i)
		if cs.Align != colstyle.AlignDecimal {
			continue
		}

		if sep, ok := st.formatter.DecimalSeparator(cs.Format, c.Type); ok {
			if cols == nil {
				cols = make(map[int]decimalColInfo)
			}

			cols[i] = decimalColInfo{sep: sep}
		}
	}

	st.decGrid, st.decSort, st.decVer, st.decCols, st.decSampled = p.grid, p.sort.view, st.ver, cols, 0
}

func (p *ResultsPane) scanDecimalLine(line int64) bool {
	cells, ok := p.src.lineCells(p.grid, p.gridLine(line))
	if !ok {
		return false
	}

	changed := false

	for i, info := range p.style.decCols {
		if i >= len(cells) || cells[i].Kind != results.Value {
			continue
		}

		text := p.cellText(i, cells[i].V)
		if frac, _, ok := p.style.formatter.DecimalFraction(text, info.sep); ok && frac > info.maxFrac {
			info.maxFrac = frac
			p.style.decCols[i] = info
			changed = true
		}
	}

	return changed
}

// cellTrailingPad returns the extra trailing inset in points needed to
// align text's decimal separator in column i (0 when not decimal-aligned
// or when text does not align).
func (p *ResultsPane) cellTrailingPad(i int, text string) float64 {
	info, ok := p.style.decCols[i]
	if !ok || info.maxFrac <= 0 {
		return 0
	}

	digits, needSep := colstyle.DecimalPad(text, info.sep, info.maxFrac)
	if digits == 0 && !needSep {
		return 0
	}

	digitW, sepW, ok := p.Table.DecimalMetrics(info.sep)
	if !ok {
		return 0
	}

	pad := float64(digits) * digitW
	if needSep {
		pad += sepW
	}

	return pad
}

// cellText is what column i shows for value v: its style's display text,
// or the raw text when it has none or the value does not suit it.
func (p *ResultsPane) cellText(i int, v any) string {
	typ := p.cols[i].Type
	if st := p.styleOf(i); st.Format != (colstyle.Format{}) || st.Align == colstyle.AlignDecimal {
		if text, ok := p.style.formatter.CellText(st, typ, v); ok {
			return text
		}
	}

	return results.FormatCell(typ, v)
}

// copyFormattedTitle is the grid menu item that copies a cell's text in
// its column's format.
const copyFormattedTitle = "Copy Formatted Value"

// hasFormat reports whether column i shows its values in a format of
// its own (Copy Formatted Value would copy the raw value otherwise).
func (p *ResultsPane) hasFormat(i int) bool {
	return colstyle.Shows(p.styleOf(i).Format, p.cols[i].Type)
}

// formattedValue is the text column i shows for value v, whole: cellText
// without the grid's cut and line-break marks. Formats apply to numbers,
// booleans and times only, so the text is short.
func (p *ResultsPane) formattedValue(i int, v any) string {
	typ := p.cols[i].Type
	if text, ok := p.style.formatter.CellText(p.styleOf(i), typ, v); ok {
		return text
	}

	return results.FormatValue(typ, v)
}

// copyFormatted copies the cell at (line, column index) as the grid
// shows it in the column's format (Copy Formatted Value).
func (p *ResultsPane) copyFormatted(line, col int) {
	if p.grid == nil || col >= len(p.cols) {
		return
	}

	if cell, _, err := p.grid.Cell(p.gridLine(int64(line)), col); err == nil && cell.Kind == results.Value {
		appkit.CopyToPasteboard(p.formattedValue(col, cell.V))
	}
}

// cellAlign is column i's alignment for the grid cells and its title.
func (p *ResultsPane) cellAlign(i int) appkit.CellAlign {
	switch p.styleOf(i).Align {
	case colstyle.AlignLeft:
		return appkit.AlignLeft
	case colstyle.AlignCenter:
		return appkit.AlignCenter
	case colstyle.AlignRight:
		return appkit.AlignRight
	case colstyle.AlignDecimal:
		if i >= 0 && i < len(p.cols) && colstyle.AlignEnabled(colstyle.AlignDecimal, p.cols[i].Type) {
			return appkit.AlignRight
		}

		return appkit.AlignAuto
	default:
		return appkit.AlignAuto
	}
}

// formatted reports whether column i's cells are in a display format:
// it has one that suits the column's type (a saved format that no longer
// suits it leaves the raw values), or it is a TIMESTAMP shown outside
// UTC.
func (p *ResultsPane) formatted(i int) bool {
	return colstyle.Shows(p.styleOf(i).Format, p.cols[i].Type)
}

func (p *ResultsPane) titleLook(i int) titleLook {
	return titleLook{text: p.columnTitle(i), align: p.cellAlign(i), italic: p.formatted(i), tip: p.titleTip(i)}
}

// titleTip is column i's title tooltip: its name and type, then the
// format it is shown in and, for a TIMESTAMP, the zone, which the
// date-only forms do not write: "created · TIMESTAMP · Brazilian (Date),
// in America/Sao_Paulo".
func (p *ResultsPane) titleTip(i int) string {
	c := p.cols[i]

	tip := c.Name + " · " + c.Type
	if !p.formatted(i) {
		return tip
	}

	f := p.styleOf(i).Format

	title := p.style.formatter.Title(f.Kind)
	if !colstyle.Enabled(f.Kind, c.Type) {
		title = colstyle.Title(colstyle.FormatDefault)
	}

	tip += " · " + title
	if colstyle.HasZone(c.Type) {
		tip += ", in " + colstyle.ZoneTitle(f.Zone)
	}

	if dec, ok := f.Precision.Decimals(); ok && colstyle.PrecisionEnabled(f.Kind, c.Type) {
		unit := " decimals"
		if dec == 1 {
			unit = " decimal"
		}

		tip += ", " + strconv.Itoa(dec) + unit
	}

	return tip
}

// redrawRelative redraws the grid when a column shows Relative times,
// which change as time passes.
func (p *ResultsPane) redrawRelative() {
	if p.grid == nil {
		return
	}

	for i := range p.cols {
		if f := p.styleOf(i).Format; f.Kind == colstyle.FormatRelative && colstyle.Shows(f, p.cols[i].Type) {
			p.Table.Redraw()

			return
		}
	}
}

// columnTitle is what column i is called: its new name when renamed,
// else its name.
func (p *ResultsPane) columnTitle(i int) string {
	if t := p.styleOf(i).Title; t != "" {
		return t
	}

	return p.cols[i].Name
}

// columnTitles is what each column is called, by name (a renamed
// column's new name), for the chart: its axis titles, legend and hover.
// The function it returns reads the styles shown when it was made, so
// it is safe off the main thread.
func (p *ResultsPane) columnTitles() func(column string) string {
	s := p.style.styles

	return s.Title
}

// applyStyles shows the current styles: the titles whose alignment or
// italics changed, then the cells (columns fit to the new text unless
// sized by hand). The first call for a grid sets every title once; later
// calls touch only the changed ones.
func (p *ResultsPane) applyStyles() {
	if p.grid == nil {
		return
	}

	st := &p.style
	if st.titleGrid != p.grid || len(st.titles) != len(p.cols) {
		st.titleGrid, st.titles = p.grid, nil
	}

	for i := range p.cols {
		look := p.titleLook(i)
		if st.titles != nil && st.titles[i] == look {
			continue
		}

		id := colPrefix + strconv.Itoa(i)
		p.Table.SetColumnTitle(id, look.text)
		p.Table.SetColumnAlign(id, look.align)
		p.Table.SetColumnItalic(id, look.italic)
		p.Table.SetColumnToolTip(id, look.tip)
	}

	p.syncDecimalAlign()
	p.syncScales()

	if st.titles == nil {
		st.titles = make([]titleLook, len(p.cols))
	}

	for i := range p.cols {
		st.titles[i] = p.titleLook(i)
	}

	p.Table.Redraw()
}

// setStyle changes column i's style, shows it and saves it.
func (p *ResultsPane) setStyle(i int, st colstyle.Style) {
	if i < 0 || i >= len(p.cols) {
		return
	}

	p.setStyleByName(p.cols[i].Name, st)
}

// setStyleByName changes the named column's style, shows it and saves it.
func (p *ResultsPane) setStyleByName(name string, st colstyle.Style) {
	s, dropped, err := p.style.styles.With(name, st)
	if err != nil {
		p.fail("Column style not set", err)

		return
	}

	for _, d := range dropped {
		slog.Default().Warn("column style dropped to stay within the saved limits", "column", d)
	}

	p.setStyles(s)
	p.applyStyles()

	if !p.style.loaded {
		// Saving now would replace the saved record with this change alone.
		p.style.local = append(p.style.local, colstyle.Entry{Column: name, Style: st})

		return
	}

	p.save()
}

// save writes the styles under the pane's key, when it has one.
func (p *ResultsPane) save() {
	if p.style.key == "" || p.style.keeper == nil {
		return
	}

	if err := p.style.keeper.Save(p.style.key, p.style.styles); err != nil {
		// The style still applies while these results are shown.
		if errors.Is(err, app.ErrColumnStylesBacklog) {
			p.notify("Column style not saved: " + strings.TrimPrefix(err.Error(), "column style not saved: "))
		} else {
			p.fail("Column style not saved", err)
		}
	}
}

func (p *ResultsPane) notify(msg string) {
	if p.Notify != nil {
		p.Notify(msg)
	}
}

func (p *ResultsPane) notifyError(msg string) {
	if p.NotifyError != nil {
		p.NotifyError(msg)

		return
	}

	p.notify(msg)
}

// fail shows an error through Fail, else as an error message.
func (p *ResultsPane) fail(what string, err error) {
	if p.Fail != nil {
		p.Fail(what, err)

		return
	}

	p.notifyError(what + ": " + err.Error())
}

// headerMenu is the menu of column's title: the sort items, then
// Rename, Format, Precision, Align, Background and Reset Column. The
// gutter has none.
func (p *ResultsPane) headerMenu(column string) []appkit.MenuItem {
	i, ok := columnIndex(column)
	if !ok || p.grid == nil || i < 0 || i >= len(p.cols) {
		return nil
	}

	st := p.styleOf(i)
	items := append(p.sortItems(i), appkit.MenuItem{})
	items = append(items, p.addColumnMenuItem(i), appkit.MenuItem{})

	return append(items,
		appkit.MenuItem{Title: renameColumnTitle, Symbol: "pencil", Run: func() { p.promptRename(i) }},
		p.formatMenuItem(i, st),
		p.precisionMenuItem(i, st),
		appkit.MenuItem{Title: "Align", Symbol: "text.alignleft", Submenu: &appkit.Menu{Items: p.alignItems(i, st)}},
		appkit.MenuItem{Title: "Background", Symbol: "paintpalette", Submenu: &appkit.Menu{Items: p.backgroundItems(i, st)}},
		appkit.MenuItem{},
		p.resetColumnItem(i, st),
	)
}

// renameColumnTitle is the column-title menu's item that renames a
// column.
const renameColumnTitle = "Rename…"

// promptRename asks for column i's new name. An empty name gives the
// column its own name back.
func (p *ResultsPane) promptRename(i int) {
	if i < 0 || i >= len(p.cols) {
		return
	}

	name := p.cols[i].Name
	ask := p.prompt
	if ask == nil {
		ask = appkit.Prompt
	}

	title, ok := ask("Rename Column", "Shown in the results and in the chart's axes, legend and hover. Leave it empty to show “"+name+"”.", p.columnTitle(i))
	if ok {
		p.RenameColumn(name, title)
	}
}

// RenameColumn gives the column named name a new title in the grid and
// in the chart, saved with the column's style ("" or name itself: its
// own name back). Copies and exports keep the column's name.
func (p *ResultsPane) RenameColumn(name, title string) {
	i := p.ColumnIndex(name)
	if i < 0 {
		return
	}

	t, err := colstyle.CleanTitle(name, title)
	if err != nil {
		p.fail("Column not renamed", err)

		return
	}

	next := p.styleOf(i)
	next.Title = t
	p.setStyle(i, next)
}

// formatMenuItem is the Format submenu: Default, then only the formats
// that suit the column's type, in sections (the numbers, or the four
// Date & Time sections), and for TIMESTAMP a Time Zone submenu. Picking a
// format keeps the zone, and the precision when both formats can use it
// (colstyle.Format.WithKind).
// Picking a zone keeps the format. It is
// disabled on a column no format suits (STRING, BYTES, JSON, …).
func (p *ResultsPane) formatMenuItem(i int, st colstyle.Style) appkit.MenuItem {
	it := appkit.MenuItem{Title: formatTitle, Symbol: "textformat.123"}
	typ := p.cols[i].Type

	sections := colstyle.Sections(typ)
	if len(sections) == 0 && !colstyle.HasZone(typ) {
		return it // no Submenu or Run: shown disabled
	}

	item := func(k colstyle.FormatKind) appkit.MenuItem {
		return appkit.MenuItem{
			Title: p.style.formatter.Title(k),
			Run: func() {
				next := p.styleOf(i)
				next.Format = next.Format.WithKind(k, typ)
				p.setStyle(i, next)
			},
			Checked: func() bool { return st.Format.Kind == k },
		}
	}

	items := []appkit.MenuItem{item(colstyle.FormatDefault)}

	for _, sec := range sections {
		items = append(items, appkit.MenuItem{})
		for _, k := range sec {
			items = append(items, item(k))
		}
	}

	if colstyle.HasZone(typ) {
		items = append(items, appkit.MenuItem{},
			appkit.MenuItem{Title: timeZoneTitle, Symbol: "globe", Submenu: &appkit.Menu{Items: p.zoneItems(i, st)}})
	}

	it.Submenu = &appkit.Menu{Items: items}

	return it
}

// precisionMenuItem is the Precision submenu: Auto, then 0–6 decimals.
// It is disabled on non-numeric columns and on Yes/No.
func (p *ResultsPane) precisionMenuItem(i int, st colstyle.Style) appkit.MenuItem {
	it := appkit.MenuItem{Title: precisionTitle, Symbol: "number"}
	if !colstyle.PrecisionEnabled(st.Format.Kind, p.cols[i].Type) {
		return it // no Submenu or Run: shown disabled
	}

	it.Submenu = &appkit.Menu{Items: precisionItems(st.Format.Precision, func(prec colstyle.Precision) {
		next := p.styleOf(i)
		next.Format.Precision = prec
		p.setStyle(i, next)
	})}

	return it
}

// Titles of the Format and Precision menus and the Time Zone submenu.
const (
	formatTitle    = "Format"
	timeZoneTitle  = "Time Zone"
	precisionTitle = "Precision"
)

// precisionItems are a Precision submenu's items: Auto, then 0–6
// decimals, with cur checked and set run on a pick. The column menu and
// the chart's Number Format menu share them.
func precisionItems(cur colstyle.Precision, set func(colstyle.Precision)) []appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, len(colstyle.Precisions)+1)

	for j, prec := range colstyle.Precisions {
		items = append(items, appkit.MenuItem{
			Title:   colstyle.PrecisionTitle(prec),
			Run:     func() { set(prec) },
			Checked: func() bool { return cur == prec },
		})

		if j == 0 {
			items = append(items, appkit.MenuItem{}) // Auto apart from 0–6
		}
	}

	return items
}

func (p *ResultsPane) zoneItems(i int, st colstyle.Style) []appkit.MenuItem {
	items := make([]appkit.MenuItem, 0, len(colstyle.Zones))

	for _, z := range colstyle.Zones {
		items = append(items, appkit.MenuItem{
			Title: colstyle.ZoneTitle(z),
			Run: func() {
				next := p.styleOf(i)
				next.Format.Zone = z
				p.setStyle(i, next)
			},
			Checked: func() bool { return st.Format.Zone == z },
		})
	}

	return items
}

func (p *ResultsPane) alignItems(i int, st colstyle.Style) []appkit.MenuItem {
	typ := p.cols[i].Type
	effective := st.Align
	if !colstyle.AlignEnabled(effective, typ) {
		effective = colstyle.AlignAuto
	}

	items := make([]appkit.MenuItem, 0, len(colstyle.Aligns)+1)

	for j, a := range colstyle.Aligns {
		it := appkit.MenuItem{
			Title:   colstyle.AlignTitle(a),
			Checked: func() bool { return effective == a },
		}
		if colstyle.AlignEnabled(a, typ) {
			it.Run = func() {
				next := p.styleOf(i)
				next.Align = a
				p.setStyle(i, next)
			}
		}

		items = append(items, it)

		if j == 0 {
			items = append(items, appkit.MenuItem{}) // Automatic apart from the fixed sides
		}
	}

	return items
}

func (p *ResultsPane) resetColumnItem(i int, st colstyle.Style) appkit.MenuItem {
	it := appkit.MenuItem{Title: "Reset Column", Symbol: "arrow.counterclockwise"}
	if !st.IsZero() {
		it.Run = func() { p.setStyle(i, colstyle.Style{}) }
	}

	return it
}

// HeaderMenuTitles lists the column-title menu of column i as text, one
// line per item: submenus indented, disabled items in brackets and
// checked ones with a ✓ (smoke and tests).
func (p *ResultsPane) HeaderMenuTitles(i int) []string {
	var out []string

	var walk func(items []appkit.MenuItem, indent string)

	walk = func(items []appkit.MenuItem, indent string) {
		for _, it := range items {
			title := it.Title

			switch {
			case title == "":
				title = "—"
			case it.Submenu == nil && it.Run == nil:
				title = "[" + title + "]"
			case it.Checked != nil && it.Checked():
				title = "✓ " + title
			}

			out = append(out, indent+title)

			if it.Submenu != nil {
				walk(it.Submenu.Items, indent+"  ")
			}
		}
	}

	walk(p.headerMenu(colPrefix+strconv.Itoa(i)), "")

	return out
}

// RunHeaderMenuItem runs the item at path (titles from the top) of column
// i's title menu, as a click would; false when it is missing or disabled
// (smoke and tests).
func (p *ResultsPane) RunHeaderMenuItem(i int, path ...string) bool {
	items := p.headerMenu(colPrefix + strconv.Itoa(i))

	for d, title := range path {
		found := false

		for _, it := range items {
			if it.Title != title {
				continue
			}

			if d == len(path)-1 {
				if it.Run == nil {
					return false
				}

				it.Run()

				return true
			}

			if it.Submenu == nil {
				return false
			}

			items, found = it.Submenu.Items, true

			break
		}

		if !found {
			return false
		}
	}

	return false
}
