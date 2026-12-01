//go:build darwin

package ui

import (
	"strconv"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

func TestWidestCount(t *testing.T) {
	for rows, want := range map[int64]string{0: "8", 9: "8", 10: "88", 999: "888", 1000: "8,888", 12_345_678: "88,888,888"} {
		if got := widestCount(rows); got != want {
			t.Errorf("widestCount(%d) = %q, want %q", rows, got, want)
		}
	}
}

// The Row column fits the widest row number of the result, not a fixed
// width: a few rows leave it at its title's width, more digits widen it,
// and a larger font widens it again.
func TestRowGutterFitsTheRowCount(t *testing.T) {
	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "n", Type: "INTEGER"}}}

	rows := make([]*bigquery.TableRow, 120)
	for i := range rows {
		rows[i] = &bigquery.TableRow{F: []*bigquery.TableCell{{V: strconv.Itoa(i)}}}
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: schema, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT n FROM t"})
	<-run.Done()

	defer run.Close()

	var (
		p      *ResultsPane
		win    objc.ID
		before float64
	)

	onMain(t, func() {
		p = newResultsPane(objc.Main)
		win = appkit.NewWindow("ui-gutter-test", appkit.MakeRect(0, 0, 800, 400))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)

		title := appkit.TextWidth(gutterTitle, appkit.FontHeader) + colPadding
		few, many := rowGutterWidth(p.Table, 9), rowGutterWidth(p.Table, 12_345_678)

		if few < title || few > title+1 {
			t.Errorf("9 rows: gutter %.1f, want the title's %.1f", few, title)
		}

		if many <= few {
			t.Errorf("12,345,678 rows: gutter %.1f, not wider than %.1f", many, few)
		}

		p.Show(run)

		if got, want := p.Table.ColumnWidth(gutterID), rowGutterWidth(p.Table, 120); got != want {
			t.Errorf("120 rows: column %.1f, want %.1f", got, want)
		}

		before = p.Table.ColumnWidth(gutterID)
		p.SetFontSize(24)
	})

	// The reload in SetFontSize notices the new size first and resizes the
	// gutter on the next main-loop turn.
	onMain(t, func() {
		defer objc.Msg(win, "close")

		if got := p.Table.ColumnWidth(gutterID); got <= before || got != rowGutterWidth(p.Table, 120) {
			t.Errorf("24 pt: column %.1f (was %.1f), want %.1f", got, before, rowGutterWidth(p.Table, 120))
		}
	})
}

// A preview's Row column fits the rows it shows, not its table's total
// (a sample of a 900,000,000-row table had a gutter for "888,888,888");
// a query result keeps fitting its total.
func TestPreviewGutterFitsTheSample(t *testing.T) {
	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "n", Type: "INTEGER"}}}

	rows := make([]*bigquery.TableRow, 120)
	for i := range rows {
		rows[i] = &bigquery.TableRow{F: []*bigquery.TableCell{{V: strconv.Itoa(i)}}}
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: schema, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT n FROM t"})
	<-run.Done()

	defer run.Close()

	onMain(t, func() {
		p := newResultsPane(objc.Main)
		win := appkit.NewWindow("ui-gutter-preview", appkit.MakeRect(0, 0, 800, 400))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)

		defer objc.Msg(win, "close")

		p.Show(run)

		sample, table := rowGutterWidth(p.Table, 120), rowGutterWidth(p.Table, 900_000_000)

		for _, c := range []struct {
			kind string
			want float64
		}{{app.RunKindPreview, sample}, {app.RunKindQuery, table}} {
			p.snap.Kind, p.snap.TotalRows = c.kind, 900_000_000
			p.syncGutter()

			if got := p.Table.ColumnWidth(gutterID); got != c.want {
				t.Errorf("%s of 120 rows, 900,000,000 in total: gutter %.1f, want %.1f", c.kind, got, c.want)
			}
		}

		if sample >= table {
			t.Errorf("the sample's gutter %.1f is not narrower than the table's %.1f", sample, table)
		}
	})
}
