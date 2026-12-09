//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/sqlorder"
)

// A picked statement's sorts plan on its span in the run's newest text,
// in that text's offsets: statement 2 takes the order twice and the
// statements around it stay byte for byte; the edits' chain finds
// statement 3 in the result. Control: with no statement, the whole text.
func TestStatementSortSpans(t *testing.T) {
	head, mid, tail := "CREATE TEMP TABLE a AS SELECT 1 AS x;\n", "SELECT order_id, total\nFROM orders LIMIT 40", ";\nSELECT 3 AS y;\n"
	sql := head + mid + tail
	er := &editorRun{sql: sql}
	st2 := app.Statement{Text: mid, Pos: app.SQLPos{Line: 2, Column: 1}}
	st3 := app.Statement{Text: "SELECT 3 AS y", Pos: app.SQLPos{Line: 4, Column: 1}}

	if all := sortSpans(er, nil); len(all) != 1 || all[0].start != 0 || all[0].end != len(sql) {
		t.Fatalf("whole run spans %+v", all)
	}

	for _, desc := range []bool{false, true} {
		plans, err := planSortEdits(sortSpans(er, &st2), []string{"total"}, 2, desc)
		if err != nil || len(plans) == 0 {
			t.Fatalf("plan: %v", err)
		}

		pl := plans[0]
		noteRunText(er, sqlorder.Apply(pl.text, pl.edits), pl.text, pl.edits)
	}

	text := runTexts(er)[0]
	if want := head + mid + "\n|> ORDER BY total DESC" + tail; text != want {
		t.Errorf("text %q, want %q", text, want)
	}

	if start, end, ok := app.StatementSpan(sql, er.steps[text], text, st3); !ok || text[start:end] != st3.Text {
		t.Errorf("statement 3 not found after the edits (%v)", ok)
	}

	// A statement whose text the run's SQL does not hold: nothing to edit.
	moved := app.Statement{Text: "SELECT 9", Pos: app.SQLPos{Line: 4, Column: 1}}
	if spans := sortSpans(er, &moved); len(spans) != 0 {
		t.Errorf("moved statement spans %+v", spans)
	}
}
