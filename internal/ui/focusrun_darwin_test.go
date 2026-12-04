//go:build darwin

package ui

import (
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// TestFocusAfterRun: a run keeps focus in the editor, or in the Results,
// JSON or Chart tab when it is there. The Results, JSON and Chart tabs stay
// shown regardless of kept focus; another tab, Lineage included, gives way to
// Results. When kept is nil, Results and JSON focus their grids while Chart
// leaves firstResponder unchanged (its canvas does not accept first responder).
func TestFocusAfterRun(t *testing.T) {
	s, a, _ := newPanesShell(t, &app.FakeBackend{})
	openOnMain(t, s, a)

	firstResponder := func() objc.ID { return objc.Msg(s.Window, "firstResponder") }
	describe := func(v objc.ID) string {
		if v == objc.Nil {
			return "nil"
		}

		return objc.GoString(objc.Msg(objc.Msg(v, "className"), "description"))
	}

	cases := []struct {
		name    string
		tab     int
		focus   func() objc.ID // the view focused before the run
		wantTab int
		want    func() objc.ID // the view focused after it
	}{
		{"editor", TabResults, func() objc.ID { return s.Editor.Web.View }, TabResults, func() objc.ID { return s.Editor.Web.View }},
		{"editor on history", TabHistory, func() objc.ID { return s.Editor.Web.View }, TabResults, func() objc.ID { return s.Editor.Web.View }},
		{"editor on lineage", TabLineage, func() objc.ID { return s.Editor.Web.View }, TabResults, func() objc.ID { return s.Editor.Web.View }},
		{"editor on chart", TabChart, func() objc.ID { return s.Editor.Web.View }, TabChart, func() objc.ID { return s.Editor.Web.View }},
		{"results", TabResults, func() objc.ID { return s.Results.Table.View }, TabResults, func() objc.ID { return s.Results.Table.View }},
		{"json", TabJSON, func() objc.ID { return s.JSON.Table.View }, TabJSON, func() objc.ID { return s.JSON.Table.View }},
		{"history", TabHistory, func() objc.ID { return s.History.Table.View }, TabResults, func() objc.ID { return s.Results.Table.View }},
		{"explorer on json", TabJSON, func() objc.ID { return s.Explorer.Outline.View }, TabJSON, func() objc.ID { return s.JSON.Table.View }},
		{"explorer on chart", TabChart, func() objc.ID { return s.Explorer.Outline.View }, TabChart, func() objc.ID { return s.Explorer.Outline.View }},
	}

	for _, c := range cases {
		var run *app.Run

		onMain(t, func() {
			s.SelectTab(c.tab)
			objc.Msg(s.Window, "makeFirstResponder:", c.focus())

			if firstResponder() != c.focus() {
				t.Fatalf("%s: could not focus the view before the run", c.name)
			}
		})
		time.Sleep(time.Second) // WebKit takes the focus in a round trip to its page
		onMain(t, func() {
			if firstResponder() != c.focus() {
				t.Fatalf("%s: the focus left the view before the run: %s", c.name, describe(firstResponder()))
			}

			s.RunSQL("SELECT order_id FROM orders LIMIT 100")
			run = s.Results.Current()

			if got := s.SelectedTab(); got != c.wantTab {
				t.Errorf("%s: tab %d after Run, want %d", c.name, got, c.wantTab)
			}

			if firstResponder() != c.want() {
				t.Errorf("%s: focus on %s while the run starts, want %s (hidden %v, accepts %v)", c.name,
					describe(firstResponder()), describe(c.want()),
					objc.Send[bool](c.want(), "isHiddenOrHasHiddenAncestor"), objc.Send[bool](c.want(), "acceptsFirstResponder"))
			}
		})
		waitDone(t, run)
		onMain(t, func() {
			if firstResponder() != c.want() {
				t.Errorf("%s: focus on %s after the rows arrived, want %s", c.name, describe(firstResponder()), describe(c.want()))
			}

			if objc.Send[bool](c.want(), "isHiddenOrHasHiddenAncestor") {
				t.Errorf("%s: the focused grid is still hidden after the rows arrived", c.name)
			}
		})
	}
}
