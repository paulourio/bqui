//go:build darwin

package ui

import (
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// reclickShell is a shell with an inspector and a JSON view in a window,
// showing a grid of rows with ids from first.
func reclickShell(t *testing.T, first int64) (*Shell, objc.ID) {
	t.Helper()

	s := &Shell{}

	var win objc.ID

	onMain(t, func() {
		s.Inspector = newInspectorPane(nil, &app.FakeBackend{})
		s.JSON = newJSONPane(nil, nil, s.Inspector, nil)
		keepView(s.Inspector.View)

		win = appkit.NewWindow("ui-json-reclick", appkit.MakeRect(0, 0, 960, 480))
		appkit.AddFilling(objc.Msg(win, "contentView"), s.JSON.View, 0)
		s.JSON.Update(app.RunSnapshot{Grid: reclickGrid(first)})
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
	})

	return s, win
}

func reclickGrid(first int64) *results.Grid {
	rows := make([][]any, 8)
	for i := range rows {
		rows[i] = jsonRow(first + int64(i))
	}

	m := &results.MemoryStore{}
	g := results.NewGrid(jsonRowFields, m)
	results.AppendRows(g, m, rows)

	return g
}

// showsID reports whether the inspector shows the row with id as JSON.
func showsID(s *Shell, id int64) func() bool {
	return func() bool {
		return s.Inspector.ShowsRowJSON() &&
			strings.Contains(strings.Join(strings.Fields(s.Inspector.RowJSONText()), ""), `"id":"`+strconv.FormatInt(id, 10)+`"`)
	}
}

// Clicking the selected row again shows it in the inspector after the
// inspector showed something else; clicking it while the inspector still
// shows it rebuilds nothing.
func TestJSONReclickInspectsAgain(t *testing.T) {
	s, win := reclickShell(t, 1)
	defer onMain(t, func() { objc.Msg(win, "close") })

	onMain(t, func() { s.JSON.Table.SelectRows(3, 3) }) // OnSelect inspects
	waitMain(t, "row 4 after selecting it", showsID(s, 4))

	onMain(t, func() {
		if got := s.Inspector.Current().Name; got != "Row 4" {
			t.Errorf("selected row 3: inspector title %q, want Row 4", got)
		}

		s.Inspector.Show(app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"})
	})
	onMain(t, func() { appkit.ClickRow(s.JSON.Table, 3, "json", 1, 0) })
	waitMain(t, "row 4 after clicking it again", showsID(s, 4))

	var gen uint64

	onMain(t, func() {
		if got := s.Inspector.Current().Name; got != "Row 4" {
			t.Errorf("clicked row 3 again: inspector title %q, want Row 4", got)
		}

		gen = s.Inspector.gen
		appkit.ClickRow(s.JSON.Table, 3, "json", 1, 0)
	})
	onMain(t, func() {
		if s.Inspector.gen != gen {
			t.Errorf("a click on the row the inspector shows rebuilt it (gen %d → %d)", gen, s.Inspector.gen)
		}
	})
}

// After a new result, a click on the still-selected index inspects the
// new result's row.
func TestJSONReclickAfterNewGrid(t *testing.T) {
	s, win := reclickShell(t, 1)
	defer onMain(t, func() { objc.Msg(win, "close") })

	onMain(t, func() { s.JSON.Table.SelectRows(3, 3) })
	waitMain(t, "row 4", showsID(s, 4))

	onMain(t, func() {
		s.JSON.Update(app.RunSnapshot{Grid: reclickGrid(101)})
		s.JSON.Table.SelectRows(3, 3)
	})
	onMain(t, func() {
		// The precondition: row 3 stayed selected, so no selection
		// change inspected the new row.
		if showsID(s, 104)() || s.Inspector.Current().Name != "Row 4" {
			t.Fatalf("the new result's row was inspected before the click (title %q)", s.Inspector.Current().Name)
		}

		appkit.ClickRow(s.JSON.Table, 3, "json", 1, 0)
	})
	waitMain(t, "the new result's row 3 (id 104)", showsID(s, 104))
}
