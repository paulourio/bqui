//go:build darwin

package smoke

import (
	"context"
	"strings"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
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

	return &bq.QueryResult{Statement: "SELECT", Schema: schema, TotalRows: uint64(len(rows)), Rows: rows}, nil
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
}
