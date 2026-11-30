//go:build darwin

package smoke

import (
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// isOrderJSON reports whether text is the laid-out JSON of order id. The
// layout may align values, so whitespace is ignored.
func isOrderJSON(text, id string) bool {
	return strings.HasPrefix(strings.Join(strings.Fields(text), ""), `{"order_id":"`+id+`"`)
}

// jsonRowResult captures a JSON view row shown in the inspector.
type jsonRowResult struct {
	Shown, Want string // clicked row: inspector JSON and the row's indent
	Displayed   string // what the NSTextView shows for it
	Title       string
	KeyText     string // after the down arrow
	KeyTitle    string
	TreeShown   bool // after switching to Results
	TreeRows    int64
	TreeTitle   string
	BackJSON    string  // after switching back to JSON
	KeyColor    objc.ID // inspector color at the first key
	WantColor   objc.ID // the JSON view's key color
	HasColors   bool
}

// jsonRowFlow selects order 4 (row 3) in the JSON view, moves down with
// the keyboard, and switches between Results and JSON. It runs after
// valueFlow, with the 5,000-order grid loaded.
func jsonRowFlow(s *ui.Shell) jsonRowResult {
	var r jsonRowResult

	onMain(func() {
		s.SelectTab(ui.TabJSON)
		s.JSON.Table.SelectRows(3, 3)
	})

	isOrder := func(id string) func() bool {
		return func() bool {
			return isOrderJSON(s.Inspector.RowJSONText(), id)
		}
	}

	waitMain(loadTimeout, isOrder("4"))
	onMain(func() {
		r.Shown, r.Title = s.Inspector.RowJSONText(), s.Inspector.Current().Name
		r.Displayed = s.Inspector.RowJSONView().String()

		g := s.Results.Current().Snapshot().Grid
		if row, err := g.Row(3); err == nil {
			r.Want = string(results.IndentRowJSON(g.Fields(), row, s.Inspector.RowJSONColumns()))
		}

		r.HasColors = s.JSON.KeyColor() != objc.Nil
		r.KeyColor, r.WantColor = s.Inspector.RowJSONView().ColorAt(4), s.JSON.KeyColor()
	})

	onMain(func() {
		objc.Msg(s.Window, "makeFirstResponder:", s.JSON.Table.View)
		appkit.SendKey(s.Window, keyDownArrow, downArrowChars)
	})
	waitMain(loadTimeout, isOrder("5"))
	onMain(func() { r.KeyText, r.KeyTitle = s.Inspector.RowJSONText(), s.Inspector.Current().Name })

	onMain(func() { s.SelectTab(ui.TabResults) })
	waitMain(loadTimeout, func() bool { n, _ := s.Inspector.ValueRows(); return !s.Inspector.ShowsRowJSON() && n > 0 })
	onMain(func() {
		r.TreeShown = !s.Inspector.ShowsRowJSON()
		r.TreeRows, _ = s.Inspector.ValueRows()
		r.TreeTitle = s.Inspector.Current().Name
	})

	onMain(func() { s.SelectTab(ui.TabJSON) })
	waitMain(loadTimeout, isOrder("5"))
	onMain(func() { r.BackJSON = s.Inspector.RowJSONText() })

	return r
}

func jsonRowChecks(rep *Report, r jsonRowResult) {
	rep.check("inspector-json-row", r.Want != "" && r.Shown == r.Want && strings.HasPrefix(r.Displayed, r.Want) && r.Title == "Row 4",
		"title %q; inspector %.40q, displayed %.40q, want %.40q", r.Title, r.Shown, r.Displayed, r.Want)
	rep.check("inspector-json-row-keyboard", isOrderJSON(r.KeyText, "5") && r.KeyTitle == "Row 5",
		"after the down arrow: title %q, %.30q", r.KeyTitle, r.KeyText)
	rep.check("inspector-json-row-view-switch", r.TreeShown && r.TreeRows > 0 && r.TreeTitle == "Row 5" &&
		isOrderJSON(r.BackJSON, "5"),
		"Results: tree %v (%d rows, %q); JSON again: %.30q", r.TreeShown, r.TreeRows, r.TreeTitle, r.BackJSON)
	rep.check("inspector-json-row-colors", !r.HasColors || r.KeyColor == r.WantColor,
		"first key colored %v, want %v (theme colors %v)", r.KeyColor, r.WantColor, r.HasColors)
}
