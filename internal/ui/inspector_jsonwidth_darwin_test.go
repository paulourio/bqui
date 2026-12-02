//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// pairRow is a 76-character row: on one line at the default width, over
// several at 40 columns.
func pairRow() ([]results.Field, []any) {
	return []results.Field{
		{Name: "id", Type: results.TypeInt64},
		{Name: "pair", Type: results.TypeStruct, Fields: []results.Field{
			{Name: "first", Type: results.TypeString},
			{Name: "second", Type: results.TypeString},
		}},
	}, []any{int64(1), []any{strings.Repeat("f", 12), strings.Repeat("s", 12)}}
}

// The row is laid out at json_width and shown without wrapping; a new
// width lays the shown row out again, and copies follow it.
func TestInspectorRowJSONWidthSetting(t *testing.T) {
	fields, row := pairRow()

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
		p.ShowRowJSON(fields, row, 0)
	})

	waitMain(t, "row JSON", p.ShowsRowJSON)

	onMain(t, func() {
		if p.rows.rj.text.Wraps() || !objc.Send[bool](p.rows.rj.text.Scroll, "hasHorizontalScroller") {
			t.Errorf("wraps %v, horizontal scroller %v", p.rows.rj.text.Wraps(), objc.Send[bool](p.rows.rj.text.Scroll, "hasHorizontalScroller"))
		}

		if got := p.RowJSONText(); strings.Contains(got, "\n") { // the 76-character row fits on one line
			t.Errorf("at %d columns the row is not on one line:\n%s", p.RowJSONColumns(), got)
		}

		p.SetJSONColumns(results.MinColumns)
	})

	waitMain(t, "relayout", func() bool { return p.RowJSONColumns() == results.MinColumns })

	onMain(t, func() {
		if got, want := p.RowJSONText(), string(results.IndentRowJSON(fields, row, results.MinColumns)); got != want || strings.Count(got, "\n") < 3 {
			t.Errorf("at %d columns:\n%s\nwant\n%s", results.MinColumns, got, want)
		}

		if p.Current().Name != "Row 1" || p.JSONColumns() != results.MinColumns || p.preview.jsonCols != results.MinColumns {
			t.Errorf("title %q, columns %d, preview copies at %d", p.Current().Name, p.JSONColumns(), p.preview.jsonCols)
		}
	})
}
