//go:build darwin

package ui

import (
	"math"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// Wider than the old fixed Property column (130 pt) on one line, and
// narrow enough to fit a 440 pt pane next to Value.
const longKey = "Customer-managed encryption key name"

// inspectorWindow builds an inspector in a 440 pt window.
func inspectorWindow(t *testing.T, name string) *InspectorPane {
	t.Helper()

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		win := appkit.NewWindow("colfit-"+name, appkit.MakeRect(0, 0, 440, 640))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
		appkit.WindowResize(win, 440, 640)
	})

	return p
}

// filled reports whether the shown columns of o span its clip view.
func filled(o *appkit.Outline, ids ...string) (sum, avail float64) {
	spacing := objc.Send[appkit.Size](o.View, "intercellSpacing").Width
	for _, id := range ids {
		sum += o.ColumnWidth(id) + spacing
	}

	return sum, appkit.ViewBounds(objc.Msg(o.Scroll, "contentView")).Size.Width
}

func TestDetailsColumnsFitContent(t *testing.T) {
	p := inspectorWindow(t, "details")

	onMain(t, func() {
		p.ShowSections("Stage S00", "plan stage", []app.Section{{Title: "Storage", Rows: []app.Detail{
			{Key: "Rows", Value: "12"},
			{Key: longKey, Value: "projects/p/locations/us/keyRings/r/cryptoKeys/k"},
		}}})
	})
	settleSchema(t)

	onMain(t, func() {
		want := p.details.ContentWidths()["key"]
		if w := p.details.ColumnWidth("key"); w < want-0.5 || w <= 130 {
			t.Errorf("Property = %.0f, want its content %.0f", w, want)
		}

		if sum, avail := filled(p.details, "key", "value"); math.Abs(sum-avail) > 1 {
			t.Errorf("columns span %.0f of %.0f", sum, avail)
		}

		// A hand-sized column keeps its width; Value still fills.
		p.details.SetUserWidth("key", 90)
		p.detailsFit.Fit(true)

		if w := p.details.ColumnWidth("key"); math.Abs(w-90) > 0.5 {
			t.Errorf("hand-sized Property = %.0f, want 90", w)
		}

		if sum, avail := filled(p.details, "key", "value"); math.Abs(sum-avail) > 1 {
			t.Errorf("after a hand size: columns span %.0f of %.0f", sum, avail)
		}

		// Reset Interface fits it to its content again.
		p.resetColumnFits()

		if w := p.details.ColumnWidth("key"); math.Abs(w-90) <= 0.5 {
			t.Error("the hand size survived resetColumnFits")
		}
	})
}

func TestValueColumnsFitContent(t *testing.T) {
	p := inspectorWindow(t, "values")
	fields := []results.Field{{Name: "a_long_column_name_for_the_tree", Type: results.TypeString}, {Name: "n", Type: results.TypeInt64}}

	onMain(t, func() { p.ShowRow(fields, []any{"v", int64(1)}, 0, "") })
	settleSchema(t)

	onMain(t, func() {
		want := p.rows.values.ContentWidths()["name"]
		if w := p.rows.values.ColumnWidth("name"); w < want-0.5 || w <= 100 {
			t.Errorf("Name = %.0f, want its content %.0f", w, want)
		}

		if sum, avail := filled(p.rows.values, "name", "type", "value"); math.Abs(sum-avail) > 1 {
			t.Errorf("columns span %.0f of %.0f", sum, avail)
		}
	})
}

// fitSource is a flat outline of rows with three text columns.
type fitSource struct{ rows [][3]string }

func (s *fitSource) Children(parent uint64) []uint64 {
	if parent != 0 {
		return nil
	}

	out := make([]uint64, len(s.rows))
	for i := range out {
		out[i] = uint64(i + 1)
	}

	return out
}

func (s *fitSource) Expandable(uint64) bool { return false }

func (s *fitSource) Cell(item uint64) appkit.OutlineCell {
	return appkit.OutlineCell{Title: s.rows[item-1][0]}
}

func (s *fitSource) CellText(item uint64, column string) appkit.CellText {
	switch column {
	case "b":
		return appkit.CellText{Text: s.rows[item-1][1]}
	case "c":
		return appkit.CellText{Text: s.rows[item-1][2]}
	}

	return appkit.CellText{}
}

// Overflow keeps every column at its content, past the pane; Max caps a
// column's want, and the fill column takes spare width when there is
// some.
func TestColumnFitOverflow(t *testing.T) {
	src := &fitSource{rows: [][3]string{{"stage", strings.Repeat("substep; ", 40), strings.Repeat("flag ", 40)}}}

	var (
		o   *appkit.Outline
		fit *columnFit
	)

	onMain(t, func() {
		o = appkit.NewOutline(src, appkit.OutlineOptions{Columns: []appkit.Column{
			{ID: "a", Title: "A", Width: 40}, {ID: "b", Title: "B", Width: 40}, {ID: "c", Title: "C", Width: 40},
		}})
		win := appkit.NewWindow("colfit-overflow", appkit.MakeRect(0, 0, 300, 300))
		appkit.AddFilling(objc.Msg(win, "contentView"), o.Scroll, 0)
		appkit.WindowResize(win, 300, 300)
		o.Reload(0)

		fit = newColumnFit(o, objc.Main, columnFitOptions{Fill: []string{"c"}, Max: map[string]float64{"b": 120}, Overflow: true})
		fit.Fit(true)

		want := o.ContentWidths()
		if w := o.ColumnWidth("b"); math.Abs(w-120) > 0.5 {
			t.Errorf("capped B = %.0f, want 120", w)
		}

		if w := o.ColumnWidth("c"); w < want["c"]-0.5 {
			t.Errorf("C = %.0f, want at least its content %.0f", w, want["c"])
		}

		// Control: short rows leave room, and the fill column takes it.
		src.rows = [][3]string{{"s", "b", "c"}}
		o.Reload(0)
		fit.Fit(true)

		if sum, avail := filled(o, "a", "b", "c"); math.Abs(sum-avail) > 1 {
			t.Errorf("short rows: columns span %.0f of %.0f", sum, avail)
		}
	})
}
