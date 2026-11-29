//go:build darwin

package ui

import (
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

func tableColumnIDs(tv objc.ID) (ids []string, cols []objc.ID) {
	for _, c := range objc.ArrayItems(objc.Msg(tv, "tableColumns")) {
		ids = append(ids, objc.GoString(objc.Msg(c, "identifier")))
		cols = append(cols, c)
	}

	return ids, cols
}

// TestAutoFitResizesColumnsInPlace checks that auto-fit keeps the table's
// columns (identity and the user's order) and sets each to its fitted width.
func TestAutoFitResizesColumnsInPlace(t *testing.T) {
	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER"},
		{Name: "name", Type: "STRING"},
		{Name: "note", Type: "STRING"},
	}}

	var rows []*bigquery.TableRow
	for i := range 50 {
		rows = append(rows, &bigquery.TableRow{F: []*bigquery.TableCell{
			{V: strconv.Itoa(i * 1001)},
			{V: "name-" + strings.Repeat("x", i%7)},
			{V: strings.Repeat("note ", i%11)},
		}})
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: schema, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT * FROM t"})
	<-run.Done()

	defer run.Close()

	onMain(t, func() {
		p := newResultsPane(objc.Main)
		win := appkit.NewWindow("ui-autofit", appkit.MakeRect(0, 0, 960, 480))
		defer objc.Msg(win, "close")

		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)

		p.Show(run)
		tv := p.Table.View

		// The user drags "note" first and narrows "name".
		objc.Msg(tv, "moveColumn:toColumn:", int64(3), int64(0))
		p.Table.SetColumnWidth("c1", 30)

		idsBefore, colsBefore := tableColumnIDs(tv)

		p.AutoFit()

		idsAfter, colsAfter := tableColumnIDs(tv)
		if strings.Join(idsAfter, ",") != strings.Join(idsBefore, ",") {
			// Errorf, not Fatalf: Goexit on the main thread hangs the suite.
			t.Errorf("column order after auto-fit = %v, want %v", idsAfter, idsBefore)

			return
		}

		for i := range colsBefore {
			if colsAfter[i] != colsBefore[i] {
				t.Errorf("column %s was replaced by auto-fit", idsBefore[i])
			}
		}

		for _, c := range p.columns() {
			want := c.Width
			if !c.Fixed {
				want = p.Table.FitWidth(c.ID)
			}

			if got := p.Table.ColumnWidth(c.ID); got != want {
				t.Errorf("column %s width = %v, want %v", c.ID, got, want)
			}
		}

		if p.Table.ColumnWidth("c1") == 30 {
			t.Error("auto-fit left c1 at the width set by hand")
		}
	})
}
