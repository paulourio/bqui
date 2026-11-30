//go:build darwin

package smoke

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// jsonLineCap is the JSON view's cut: it shows this many characters of a
// row, then "… N more characters".
const jsonLineCap = 4096

// smokeLongLineBackend returns four rows for the JSON view's long lines:
// a short one, a 10,000-character ASCII payload, 1,500 CJK characters
// (not ASCII, under the cut) and a line of exactly jsonLineCap runes.
type smokeLongLineBackend struct{}

// longLineRows are the payloads of smokeLongLineBackend's rows.
func longLineRows() []string {
	frame := utf8.RuneCountInString(`{"id":"4","payload":""}`)

	return []string{
		"short",
		strings.Repeat("0123456789", 1000),
		strings.Repeat("日本語", 500),
		strings.Repeat("x", jsonLineCap-frame),
	}
}

func (*smokeLongLineBackend) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER", Mode: "REQUIRED"},
		{Name: "payload", Type: "STRING"},
	}}

	payloads := longLineRows()
	rows := make([]*bigquery.TableRow, len(payloads))

	for i, p := range payloads {
		rows[i] = &bigquery.TableRow{F: []*bigquery.TableCell{{V: string(rune('1' + i))}, {V: p}}}
	}

	raw, err := bq.EncodeRows(rows) // the first page as jobs.query sends it
	if err != nil {
		return nil, err
	}

	return &bq.QueryResult{Statement: "SELECT", Schema: schema, TotalRows: uint64(len(rows)), RawRows: raw}, nil
}

func (*smokeLongLineBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

func (*smokeLongLineBackend) ResultPage(context.Context, bq.JobRef, string, int64) (*bigquery.GetQueryResultsResponse, error) {
	return &bigquery.GetQueryResultsResponse{}, nil
}

// jsonLinesResult captures the JSON view's long lines.
type jsonLinesResult struct {
	Err          string
	Line1, Want1 string // the 10,000-character row as shown, and as expected
	Line3, Want3 string // the row of exactly jsonLineCap runes

	// Scrolled to the right end at Actual Size, and at the largest zoom.
	Base, Zoomed longLineView
	ZoomFont     float64
	// The column width back at Actual Size.
	BackWidth float64
}

// longLineView is row 1's long line scrolled to its end.
type longLineView struct {
	Need, Width float64 // the column width row 1 needs, and has
	TextEnd     float64 // where row 1's text ends (table coordinates)
	VisibleMaxX float64 // the right edge of the visible rect
	Ink         bool    // the window draws something in the last 120 pt of row 1's text
	NullInk     bool    // ... and in the same rect on row 0 (short: must be empty)
	InkErr      string
}

func (v longLineView) ok() bool {
	return v.Width >= v.Need-0.5 && v.VisibleMaxX >= v.TextEnd && v.Ink && !v.NullInk && v.InkErr == ""
}

// endInk is the width of the rect at the end of row 1's text that must
// have ink.
const endInk = 120.0

// longLineScroll waits until the JSON column fits row 1's line, scrolls
// to the right end and samples the composited window there.
func longLineScroll(s *ui.Shell) longLineView {
	var (
		v         longLineView
		ink, null appkit.Rect
	)

	waitMain(loadTimeout, func() bool {
		v.Need, v.Width = s.JSON.LineWidth(1), s.JSON.Table.ColumnWidth("json")

		return v.Width >= v.Need-0.5
	})

	onMain(func() {
		tv := s.JSON.Table.View
		layoutWindow(s.Window)
		forceTableCell(s.JSON.Table, 1, "json")

		clip := objc.Msg(s.JSON.Table.Scroll, "contentView")
		docW := objc.Send[appkit.Rect](tv, "frame").Size.Width
		cb := objc.Send[appkit.Rect](clip, "bounds")
		objc.Msg(clip, "scrollToPoint:", appkit.Point{X: max(docW-cb.Size.Width, 0), Y: cb.Origin.Y})
		objc.Msg(s.JSON.Table.Scroll, "reflectScrolledClipView:", clip)

		cb = objc.Send[appkit.Rect](clip, "bounds")
		v.VisibleMaxX = cb.Origin.X + cb.Size.Width

		col := objc.Send[int64](tv, "columnWithIdentifier:", objc.String("json"))
		tf := objc.Msg(objc.Msg(tv, "viewAtColumn:row:makeIfNecessary:", col, int64(1), true), "textField")
		start := objc.Send[appkit.Rect](tf, "convertRect:toView:", objc.Send[appkit.Rect](tf, "bounds"), tv).Origin.X
		v.TextEnd = start + s.JSON.Table.MeasureTextWidth(s.JSON.Line(1), true)

		band := func(row int) appkit.Rect {
			rr := objc.Send[appkit.Rect](tv, "rectOfRow:", int64(row))
			r := appkit.MakeRect(v.TextEnd-endInk, rr.Origin.Y+3, endInk-4, rr.Size.Height-6)

			return objc.Send[appkit.Rect](tv, "convertRect:toView:", r, objc.Nil)
		}

		ink, null = band(1), band(0)
		objc.Msg(s.Window, "display")
	})
	time.Sleep(settleDelay)
	onMain(func() {
		var err error

		v.Ink, err = appkit.WindowInk(s.Window, ink)
		if err == nil {
			v.NullInk, err = appkit.WindowInk(s.Window, null)
		}

		if err != nil {
			v.InkErr = err.Error()
		}
	})

	return v
}

// longLineZoom zooms the JSON view to the largest size, checks the long
// line there, and returns to Actual Size.
func longLineZoom(s *ui.Shell, r *jsonLinesResult) {
	onMain(func() {
		objc.Msg(s.Window, "makeFirstResponder:", s.JSON.Table.View)

		for range 64 {
			if s.JSON.Table.FontSize() >= app.MaxZoomFont {
				break
			}

			s.ZoomIn()
		}

		r.ZoomFont = s.JSON.Table.FontSize()
	})

	r.Zoomed = longLineScroll(s)

	onMain(func() {
		objc.Msg(s.Window, "makeFirstResponder:", s.JSON.Table.View)
		s.ActualSize()
	})
	waitMain(loadTimeout, func() bool {
		r.BackWidth = s.JSON.Table.ColumnWidth("json")

		return math.Abs(r.BackWidth-r.Base.Width) <= 1
	})
}

// cutLine is a row's compact JSON as the JSON view shows it.
func cutLine(g *results.Grid, i int64) string {
	row, err := g.Row(i)
	if err != nil {
		return ""
	}

	full := string(results.AppendRowJSON(nil, g.Fields(), row))
	n := 0

	for at := range full {
		if n == jsonLineCap {
			return full[:at] + app.LineCutNote(int64(utf8.RuneCountInString(full[at:])))
		}

		n++
	}

	return full
}

// jsonLinesFlow shows smokeLongLineBackend's rows in the JSON view. The
// layout flow, which runs next, shows its own run and then restores the
// orders run.
func jsonLinesFlow(s *ui.Shell, dir string) jsonLinesResult {
	var r jsonLinesResult

	rn := app.NewRunner(app.RunnerOptions{Backend: &smokeLongLineBackend{}, Post: objc.Main, SpillDir: dir})
	run := rn.Start(bq.QueryRequest{SQL: "SELECT id, payload FROM long_lines"})
	<-run.Done()

	rows := int64(len(longLineRows()))

	onMain(func() {
		s.ShowRun(run)
		s.SelectTab(ui.TabJSON)
	})

	if !waitMain(loadTimeout, func() bool { return s.JSON.Rows() == rows }) {
		r.Err = "the long-line rows did not reach the JSON view"

		return r
	}

	onMain(func() {
		g := run.Snapshot().Grid
		r.Line1, r.Want1 = s.JSON.Line(1), cutLine(g, 1)
		r.Line3, r.Want3 = s.JSON.Line(3), cutLine(g, 3)
	})

	// The zoom steps focus the JSON rows; the later flows expect the
	// focus they had.
	var focus objc.ID

	onMain(func() { focus = objc.Msg(s.Window, "firstResponder") })

	r.Base = longLineScroll(s)
	longLineZoom(s, &r)

	onMain(func() { objc.Msg(s.Window, "makeFirstResponder:", focus) })

	return r
}

func jsonLinesChecks(rep *Report, r jsonLinesResult) {
	tail := func(s string) string {
		if rs := []rune(s); len(rs) > 40 {
			return string(rs[len(rs)-40:])
		}

		return s
	}

	rep.check("json-long-line-cut", r.Err == "" && r.Want1 != "" && r.Line1 == r.Want1 &&
		strings.Contains(r.Want1, " more characters") && r.Line3 == r.Want3 &&
		utf8.RuneCountInString(r.Line3) == jsonLineCap && !strings.Contains(r.Line3, "…"),
		"%s; row 1: %d runes ending %q, want ending %q; row 3: %d runes ending %q",
		r.Err, utf8.RuneCountInString(r.Line1), tail(r.Line1), tail(r.Want1),
		utf8.RuneCountInString(r.Line3), tail(r.Line3))
	rep.check("json-long-line-scroll", r.Err == "" && r.Base.ok(),
		"%s; %+v", r.Err, r.Base)
	rep.check("json-long-line-zoom", r.Err == "" && r.ZoomFont == app.MaxZoomFont && r.Zoomed.ok() &&
		r.Zoomed.Width > r.Base.Width && math.Abs(r.BackWidth-r.Base.Width) <= 1,
		"%s; at %v pt: %+v; back at Actual Size: width %v, want %v", r.Err, r.ZoomFont, r.Zoomed, r.BackWidth, r.Base.Width)
	rep.check("json-long-line-null-ink", r.Err == "" && r.Base.InkErr == "" && !r.Base.NullInk && !r.Zoomed.NullInk,
		"the rect past row 0's short text: ink %v at Actual Size, %v zoomed (%s)", r.Base.NullInk, r.Zoomed.NullInk, r.Base.InkErr)
}
