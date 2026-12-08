//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

func listingScript() app.Script {
	return app.Script{Statements: []app.Statement{
		{
			Number: 1, Ref: bq.JobRef{JobID: "c0"}, State: app.StatementDone, Pos: app.SQLPos{Line: 1, Column: 1},
			Text: "CREATE TEMP TABLE a AS\nSELECT 1", Processed: 1 << 20, Stages: app.StageCount{Done: 2, Total: 2, Known: true},
		},
		{
			Number: 2, Ref: bq.JobRef{JobID: "c1"}, State: app.StatementRunning, Pos: app.SQLPos{Line: 4, Column: 3},
			Text: "SELECT 2", Stages: app.StageCount{Done: 1, Total: 3, Known: true},
		},
		{Number: 3, Ref: bq.JobRef{JobID: "c2"}, State: app.StatementDone, Text: "SELECT 3", CacheHit: true},
	}}
}

// TestStatementStatusCellFitsColumn: an Expression row's status is wider
// than the 110 pt Status column. Its cell must keep the column's width and
// truncate, not grow over the Line column (macOS 26 and 27 both did).
func TestStatementStatusCellFitsColumn(t *testing.T) {
	script := app.Script{Statements: []app.Statement{
		{
			Number: 1, Ref: bq.JobRef{JobID: "e1"}, State: app.StatementDone, Expression: true,
			Pos: app.SQLPos{Line: 3, Column: 5}, Text: "(\n  SELECT n > 0 FROM t\n)",
		},
		{Number: 2, Ref: bq.JobRef{JobID: "c2"}, State: app.StatementDone, Text: "SELECT 2"},
	}}

	onMain(t, func() {
		rows := &statementRows{script: script, pricing: app.DefaultPricing()}
		host := &listingHost{pick: func(int) {}, viewResults: func(int) {}}
		p := newStatementsPane(rows, host, "")
		win := appkit.NewWindow("status", appkit.MakeRect(100, 100, 900, 300))
		defer objc.Msg(win, "close")
		objc.Msg(win, "setContentView:", p.View)
		objc.Msg(win, "orderFront:", objc.Nil)
		keepView(p.View)
		p.reload()

		ov := p.Outline.View
		objc.Msg(ov, "layoutSubtreeIfNeeded")

		col := objc.Send[int64](ov, "columnWithIdentifier:", objc.String("status"))
		colWidth := objc.Send[float64](objc.Msg(ov, "tableColumnWithIdentifier:", objc.String("status")), "width")

		for row := range p.Outline.Rows() {
			cell := objc.Msg(ov, "viewAtColumn:row:makeIfNecessary:", col, row, true)
			objc.Msg(cell, "layoutSubtreeIfNeeded")

			if w := objc.Send[appkit.Rect](cell, "frame").Size.Width; w > colWidth+0.5 {
				t.Errorf("row %d status cell is %.1f pt wide in a %.1f pt column", row, w, colWidth)
			}
		}
	})
}

func TestStatementsPaneCells(t *testing.T) {
	var picked []int

	onMain(t, func() {
		rows := &statementRows{script: listingScript(), pricing: app.DefaultPricing()}
		host := &listingHost{pick: func(i int) { picked = append(picked, i) }, viewResults: func(int) {}}
		p := newStatementsPane(rows, host, scriptPlanHint)
		keepView(p.View)
		p.reload()

		if p.Rows() != 3 || p.Outline.Rows() != 3 {
			t.Fatalf("%d statements, %d outline rows", p.Rows(), p.Outline.Rows())
		}

		for i, want := range [][2]string{{"1:1", "2"}, {"4:3", "1 of 3"}, {"", "—"}} {
			if got := p.CellText(i, "pos").Text; got != want[0] {
				t.Errorf("row %d pos %q, want %q", i, got, want[0])
			}

			if got := p.CellText(i, "stages").Text; got != want[1] {
				t.Errorf("row %d stages %q, want %q", i, got, want[1])
			}
		}

		if got := p.CellText(0, "bytes").Text; got != "1.00 MiB" {
			t.Errorf("bytes %q", got)
		}

		if got := p.CellText(2, "bytes").Text; got != "cached" {
			t.Errorf("cache hit bytes %q", got)
		}

		// View Results only for a finished statement.
		if len(p.CellText(0, "results").Buttons) != 1 || len(p.CellText(1, "results").Buttons) != 0 {
			t.Error("View Results on the wrong rows")
		}

		if !strings.Contains(p.Summary(), "3 statements") || p.Hint() != scriptPlanHint || !p.CostShown() {
			t.Errorf("summary %q, hint %q, cost shown %v", p.Summary(), p.Hint(), p.CostShown())
		}

		// The triangle's child is the whole statement, in a body cell.
		body := statementSource{p}.CellText(listingBody(0), "sql")
		if !body.Body || body.Text != "CREATE TEMP TABLE a AS\nSELECT 1" {
			t.Errorf("body cell %+v", body)
		}

		p.Outline.Select(p.Item(1))
	})

	waitMain(t, "the row pick", func() bool { return len(picked) == 1 })

	if picked[0] != 1 {
		t.Errorf("picked %v", picked)
	}
}
