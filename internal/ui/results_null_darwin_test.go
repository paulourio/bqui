//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
)

// TestNestedNullCell checks a NULL leaf inside a repeated record shows as
// the italic secondary "null" a top-level NULL shows, while the
// continuation line its sibling array adds stays blank, and that Copy
// Rows writes "null" for it.
func TestNestedNullCell(t *testing.T) {
	fields := []results.Field{
		{Name: "order_id", Type: results.TypeInt64},
		{Name: "tier", Type: results.TypeString},
		{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
			{Name: "sku", Type: results.TypeString},
			{Name: "tags", Type: results.TypeString, Repeated: true},
		}},
	}
	row := []any{int64(1005), nil, []any{
		[]any{nil, []any{"x", "y"}},
		[]any{"B-7", []any{}},
	}}

	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	results.AppendRows(g, m, [][]any{row})

	onMain(t, func() {
		var notes []string

		p := gridPane(g, &notes)

		type shown struct {
			Text              string
			Secondary, Italic bool
		}

		null := shown{Text: "null", Secondary: true, Italic: true}
		plain := func(c appkit.CellText) shown { return shown{c.Text, c.Secondary, c.Italic} }

		// Columns: order_id c0, tier c1, items.sku c2, items.tags c3.
		for _, c := range []struct {
			name   string
			line   int
			column string
			want   shown
		}{
			{"top-level null (control)", 0, "c1", null},
			{"null sku in the first item", 0, "c2", null},
			{"continuation line of that item", 1, "c2", shown{}},
			{"second item's sku", 2, "c2", shown{Text: "B-7"}},
		} {
			if got := plain(p.src.FitText(c.line, c.column)); got != c.want {
				t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
			}
		}

		text, _, ok := p.CopyText("Copy Rows", 0, []int{0})
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")

		if !ok || len(lines) < 2 {
			t.Fatalf("Copy Rows %q (in the menu %v)", text, ok)
		}

		if f := strings.Split(lines[1], "\t"); len(f) < 3 || f[1] != "null" || f[2] != "null" {
			t.Errorf("Copy Rows first line %q: want null tier and sku", lines[1])
		}
	})
}
