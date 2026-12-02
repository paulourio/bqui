//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// wideRow is a row whose JSON is about 130 characters on one line, so
// the layout differs between a narrow and a wide inspector.
func wideRow() ([]results.Field, []any) {
	fields := []results.Field{{Name: "id", Type: results.TypeInt64}}
	row := []any{int64(1)}

	for _, name := range []string{"alpha", "bravo", "charlie", "delta"} {
		fields = append(fields, results.Field{Name: name, Type: results.TypeString})
		row = append(row, strings.Repeat(name[:1], 20))
	}

	return fields, row
}

// The inspector lays a row out at 105% of the characters it shows, at
// most json_width, and again when its width changes.
func TestInspectorRowJSONFollowsWidth(t *testing.T) {
	fields, row := wideRow()

	var (
		p   *InspectorPane
		win objc.ID
	)

	resize := func(w float64) {
		objc.Msg(win, "setContentSize:", appkit.Size{Width: w, Height: 480})
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
	}

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		keepView(p.View)
		win = appkit.NewWindow("ui-inspector-json-width", appkit.MakeRect(0, 0, 440, 480))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
		resize(440)
		p.ShowRowJSON(fields, row, 0)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	check := func(what string, wantLess int) int {
		t.Helper()

		var fit int

		waitMain(t, what, func() bool {
			fit = p.RowFitColumns()

			return p.ShowsRowJSON() && p.RowJSONColumns() == fit
		})

		onMain(t, func() {
			visible := p.rows.rj.text.VisibleColumns()
			if want := jsonFitColumns(visible, results.DefaultColumns); fit != want || visible <= 0 {
				t.Errorf("%s: %.1f columns show, laid out at %d, want %d", what, visible, fit, want)
			}

			if fit >= wantLess || fit < results.MinColumns {
				t.Errorf("%s: laid out at %d columns, want under %d", what, fit, wantLess)
			}

			if got, want := p.RowJSONText(), string(results.IndentRowJSON(fields, row, fit)); got != want {
				t.Errorf("%s: text\n%s\nwant\n%s", what, got, want)
			}

			// json_width stays what Copy Row as Indented JSON lays out at.
			if p.JSONColumns() != results.DefaultColumns {
				t.Errorf("%s: JSONColumns %d, want the setting", what, p.JSONColumns())
			}
		})

		return fit
	}

	narrow := check("narrow inspector", 100)

	var narrowText string

	onMain(t, func() {
		narrowText = p.RowJSONText()
		resize(1000)
	})

	wide := check("wide inspector", results.DefaultColumns)
	if wide <= narrow {
		t.Errorf("widening the inspector kept %d columns (was %d)", wide, narrow)
	}

	onMain(t, func() {
		if p.RowJSONText() == narrowText {
			t.Error("the row was not laid out again at the new width")
		}

		// A setting under the view's width caps the layout.
		p.SetJSONColumns(results.MinColumns)
	})

	waitMain(t, "capped", func() bool { return p.RowJSONColumns() == results.MinColumns })
}
