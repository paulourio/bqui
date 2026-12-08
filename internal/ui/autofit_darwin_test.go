//go:build darwin

package ui

import (
	"math"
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

// TestResultsAndPreviewDividerDoubleClickAutoFit checks double-clicking a
// column divider in both Results and Inspector Preview grids.
func TestResultsAndPreviewDividerDoubleClickAutoFit(t *testing.T) {
	wideVal := strings.Repeat("long_payload_", 6) // > 360 pt cap, < 1200 pt explicit cap
	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER"},
		{Name: "payload", Type: "STRING"},
	}}
	rows := []*bigquery.TableRow{
		{F: []*bigquery.TableCell{{V: "1001"}, {V: wideVal}}},
		{F: []*bigquery.TableCell{{V: "1002"}, {V: "short"}}},
	}

	runner := app.NewRunner(app.RunnerOptions{
		Backend:  &stubQueryBackend{schema: schema, rows: rows},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT * FROM t"})
	<-run.Done()
	defer run.Close()

	checkGrid := func(label string, p *ResultsPane, win objc.ID) {
		p.Show(run)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		idFit := p.Table.ColumnWidth("c0")
		payloadCapped := p.Table.ColumnWidth("c1")
		gutterBefore := p.Table.ColumnWidth(gutterID)

		// Narrow c0 by hand, then double-click its right edge -> fits back to content.
		p.Table.SetColumnWidth("c0", 30)
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

		if !appkit.DoubleClickHeaderDivider(p.Table.View, "c0") {
			t.Errorf("%s: DoubleClickHeaderDivider(c0) returned false", label)

			return
		}

		if got := p.Table.ColumnWidth("c0"); math.Abs(got-idFit) > 1 {
			t.Errorf("%s: c0 after divider double-click = %.1f, want %.1f", label, got, idFit)
		}

		// Double-click capped c1's right edge -> expands past 360 cap without changing c0.
		if !appkit.DoubleClickHeaderDivider(p.Table.View, "c1") {
			t.Errorf("%s: DoubleClickHeaderDivider(c1) returned false", label)

			return
		}

		if got := p.Table.ColumnWidth("c1"); got <= payloadCapped+20 {
			t.Errorf("%s: c1 after divider double-click = %.1f, want > %.1f", label, got, payloadCapped)
		}

		if got := p.Table.ColumnWidth("c0"); math.Abs(got-idFit) > 1 {
			t.Errorf("%s: c0 changed to %.1f when double-clicking c1 divider", label, got)
		}

		// Fixed gutter ignores divider double-click.
		if !appkit.DoubleClickHeaderDivider(p.Table.View, gutterID) {
			t.Errorf("%s: DoubleClickHeaderDivider(gutter) returned false", label)

			return
		}

		if got := p.Table.ColumnWidth(gutterID); got != gutterBefore {
			t.Errorf("%s: gutter changed from %.1f to %.1f", label, gutterBefore, got)
		}
	}

	onMain(t, func() {
		// 1. Results pane.
		res := newResultsPane(objc.Main)
		resWin := appkit.NewWindow("results-divider-dblclick", appkit.MakeRect(0, 0, 960, 480))
		defer objc.Msg(resWin, "close")
		appkit.AddFilling(objc.Msg(resWin, "contentView"), res.View, 0)
		checkGrid("Results", res, resWin)

		// 2. Inspector Preview pane.
		insp := newInspectorPane(nil, &app.FakeBackend{})
		inspWin := appkit.NewWindow("preview-divider-dblclick", appkit.MakeRect(0, 0, 960, 480))
		defer objc.Msg(inspWin, "close")
		appkit.AddFilling(objc.Msg(inspWin, "contentView"), insp.View, 0)
		insp.SelectSegment(segPreview)
		checkGrid("Preview", insp.preview, inspWin)
	})
}
