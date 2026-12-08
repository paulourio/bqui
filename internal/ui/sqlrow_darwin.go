//go:build darwin

package ui

import (
	"fmt"
	"unicode/utf8"

	"github.com/paulourio/bqlang/formatter"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// An SQL row of a details outline (a row whose Detail has a Body) offers
// Copy SQL, Format SQL / Show as Written and Open in Editor. Format SQL
// runs bqfmt off the main thread; its result is kept per row until the
// details reload (detailsSource.set).

// sqlRowState is Format SQL's state for one row.
type sqlRowState struct {
	formatted bool       // the row shows row instead of the SQL as written
	text      string     // the whole formatted SQL ("" before a format)
	row       app.Detail // the row showing text (cut and highlighted)
	busy      bool       // a format is running or pending
	err       string     // why bqfmt could not format it ("" if it could)
}

// sqlFormatReq is one Format SQL request.
type sqlFormatReq struct {
	gen, item uint64
	row       app.Detail
	sh        *Shell
	redraw    func(item uint64)
}

// sqlFormatQueue runs one format at a time per details outline; a newer
// request replaces the pending one.
type sqlFormatQueue struct {
	running bool
	pending *sqlFormatReq
}

// maxFormatReasonRunes caps the bqfmt reason shown in a menu title.
const maxFormatReasonRunes = 80

// sqlState returns item's Format SQL state, creating it.
func (s *detailsSource) sqlState(item uint64) *sqlRowState {
	if s.sqlRows == nil {
		s.sqlRows = make(map[uint64]*sqlRowState)
	}

	st := s.sqlRows[item]
	if st == nil {
		st = &sqlRowState{}
		s.sqlRows[item] = st
	}

	return st
}

// shownRow is item's row as drawn: Format SQL's result when the row shows
// it.
func (s *detailsSource) shownRow(item uint64) (app.Detail, bool) {
	r, ok := s.rows[item]
	if st := s.sqlRows[item]; ok && st != nil && st.formatted {
		return st.row, true
	}

	return r, ok
}

// wholeSQL is item's whole SQL in the form shown.
func (s *detailsSource) wholeSQL(item uint64) string {
	if st := s.sqlRows[item]; st != nil && st.formatted {
		return st.text
	}

	if r := s.rows[item]; r.Body != nil {
		return r.Body.Text
	}

	return ""
}

// sqlMenu is the context menu of an SQL row. redraw refreshes the row
// once Format SQL's result is in. Without a window (sh nil: panes built
// alone in tests) Open in Editor is left out. The items act on the rows
// the menu was built for: once the details reload (a run finishing
// refreshes the Job tab, say), they do nothing, so a new query is never
// named after one job and filled with another's SQL.
func (s *detailsSource) sqlMenu(item uint64, sh *Shell, redraw func(uint64)) []appkit.MenuItem {
	r := s.rows[item]
	st := s.sqlRows[item]
	gen := s.gen
	same := func(run func()) func() {
		return func() {
			if s.gen == gen {
				run()
			}
		}
	}

	format := s.formatItem(item, r, st, sh, redraw)
	format.Run = same(format.Run)

	items := []appkit.MenuItem{
		{Title: "Copy SQL", Symbol: "doc.on.doc", Run: same(func() { s.copySQL(item, sh) })},
		format,
	}

	if sh != nil {
		items = append(items, appkit.MenuItem{}, appkit.MenuItem{
			Title: "Open in Editor", Symbol: "square.and.pencil", Run: same(func() { sh.OpenSQLInNewQuery(r.Body.Owner, s.wholeSQL(item)) }),
		})
	}

	return items
}

// disabledItem is a menu item shown greyed out, with why in its tooltip.
func disabledItem(title, why string) appkit.MenuItem {
	return appkit.MenuItem{Title: title, ToolTip: why, Run: func() {}, Enabled: func() bool { return false }}
}

func (s *detailsSource) formatItem(item uint64, r app.Detail, st *sqlRowState, sh *Shell, redraw func(uint64)) appkit.MenuItem {
	switch {
	case st != nil && st.formatted:
		return appkit.MenuItem{Title: "Show as Written", Symbol: "arrow.uturn.backward", Run: func() {
			st.formatted = false
			redraw(item)
		}}
	case st != nil && st.busy:
		return disabledItem("Formatting…", "Format SQL is running.")
	case st != nil && st.err != "":
		return disabledItem("Can't Format: "+cutRunes(st.err, maxFormatReasonRunes), st.err)
	case len(r.Body.Text) > app.MaxFormatSQLBytes:
		kib := app.MaxFormatSQLBytes >> 10

		return disabledItem(fmt.Sprintf("Format SQL (over %d KiB)", kib), fmt.Sprintf("Format SQL takes at most %d KiB of SQL.", kib))
	case st != nil && st.text != "":
		return appkit.MenuItem{Title: "Format SQL", Symbol: "text.alignleft", Run: func() {
			st.formatted = true
			redraw(item)
		}}
	default:
		return appkit.MenuItem{Title: "Format SQL", Symbol: "text.alignleft", Run: func() { s.formatSQL(item, sh, redraw) }}
	}
}

// cutRunes is s cut to n runes, with an ellipsis when cut.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	return string([]rune(s)[:n]) + "…"
}

// copySQL copies item's whole SQL in the form shown, within the query
// file bound.
func (s *detailsSource) copySQL(item uint64, sh *Shell) {
	text, err := app.CheckQuerySQL(s.wholeSQL(item))
	if err != nil {
		s.reportFail(sh, "Copy SQL", err)

		return
	}

	appkit.CopyToPasteboard(text)
}

func (s *detailsSource) dispatch(sh *Shell, fn func()) {
	if s.post != nil {
		s.post(fn)

		return
	}

	sh.main(fn)
}

func (s *detailsSource) reportFail(sh *Shell, what string, err error) {
	if s.fail != nil {
		s.fail(what, err)

		return
	}

	if sh != nil {
		sh.fail(what, err)
	}
}

// formatSQL asks for item's SQL formatted (main thread).
func (s *detailsSource) formatSQL(item uint64, sh *Shell, redraw func(uint64)) {
	r, ok := s.rows[item]
	if !ok || r.Body == nil {
		return
	}

	st := s.sqlState(item)
	if st.busy || st.formatted || st.err != "" {
		return
	}

	st.busy = true
	req := &sqlFormatReq{gen: s.gen, item: item, row: r, sh: sh, redraw: redraw}

	if s.format.running {
		if old := s.format.pending; old != nil && old.gen == s.gen {
			if o := s.sqlRows[old.item]; o != nil {
				o.busy = false
			}
		}

		s.format.pending = req

		return
	}

	s.runFormat(req)
}

// runFormat formats req's SQL in a goroutine and posts the result.
func (s *detailsSource) runFormat(req *sqlFormatReq) {
	s.format.running = true

	go func() {
		out, err := app.FormatBody(*req.row.Body, req.sh.printOptions())

		var row app.Detail
		if err == nil {
			row = app.FormattedDetail(req.row, out)
		}

		s.dispatch(req.sh, func() { s.formatDone(req, out, row, err) })
	}()
}

// formatDone applies a format result, unless the details reloaded since
// it was asked for, then starts the pending request (main thread).
func (s *detailsSource) formatDone(req *sqlFormatReq, out string, row app.Detail, err error) {
	s.format.running = false

	if st := s.sqlRows[req.item]; req.gen == s.gen && st != nil {
		st.busy = false

		if err != nil {
			st.err = err.Error()
			s.reportFail(req.sh, "Format SQL", err)
		} else {
			st.formatted, st.text, st.row = true, out, row
		}

		req.redraw(req.item)
	}

	if p := s.format.pending; p != nil {
		s.format.pending = nil

		if p.gen == s.gen {
			s.runFormat(p)
		}
	}
}

// printOptions are the editor's formatter options for an unsaved query,
// from the user's bqlang configuration (nil: bqfmt's defaults). It reads
// files: call it off the main thread.
func (s *Shell) printOptions() *formatter.PrintOptions {
	if s == nil || s.Config() == nil {
		return nil
	}

	cfg, err := s.Config().ConfigFor("", true)
	if err != nil || cfg == nil {
		return nil
	}

	return cfg.PrintOptions
}

// itemOf returns the handle of the first row keyed key (0 if none).
func (s *detailsSource) itemOf(key string) uint64 {
	for item := uint64(1); item <= uint64(len(s.rows)+len(s.titles)); item++ {
		if r, ok := s.rows[item]; ok && r.Key == key {
			return item
		}
	}

	return 0
}

// redrawDetails refreshes one details row after its text changed: its
// height and the columns' fit follow.
func redrawDetails(o *appkit.Outline, fit *columnFit) func(uint64) {
	return func(item uint64) {
		o.RedrawItem(item)
		o.InvalidateRowHeights()
		fit.Soon()
	}
}

// DetailsMenu returns the inspector's Details menu of the first row keyed
// key (smoke checks).
func (p *InspectorPane) DetailsMenu(key string) []appkit.MenuItem {
	return p.detailsMenu(p.detailsSrc.itemOf(key))
}

// DetailValue returns the text the inspector's Details row keyed key
// shows ("" without it; smoke checks).
func (p *InspectorPane) DetailValue(key string) string {
	return p.detailsSrc.CellText(p.detailsSrc.itemOf(key), "value").Text
}

// SQLColorCountOf counts the distinct text colors of the Details row
// keyed key as drawn (smoke checks).
func (p *InspectorPane) SQLColorCountOf(key string) int {
	return sqlColorCount(p.details, p.detailsSrc, key)
}

// Menu returns the Job tab's menu of the first row keyed key (smoke
// checks).
func (p *JobPane) Menu(key string) []appkit.MenuItem {
	return p.menu(p.src.itemOf(key))
}
