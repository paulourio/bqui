//go:build darwin

package ui

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// usersQuery is the Query template of the fake users table.
const usersQuery = "SELECT *\nFROM `" + app.FakeProject + ".analytics.users`\nLIMIT 1000;" //nolint:unqueryvet // the template under test

// revealUsers shows the fake users table in the explorer and returns its
// row's item and its dataset's.
func revealUsers(t *testing.T, s *Shell) (table, dataset uint64) {
	t.Helper()

	onMain(t, func() { s.RevealObject(app.FakeProject + ".analytics.users") })
	waitMain(t, "the users row", func() bool {
		id, ok := s.Explorer.Model.Find(app.FakeProject, "analytics", "users")
		table = id

		return ok && objc.Send[int64](s.Explorer.Outline.View, "rowForItem:", objc.Number(id)) >= 0
	})
	onMain(t, func() { dataset, _ = s.Explorer.Model.Find(app.FakeProject, "analytics", "") })

	return table, dataset
}

// libraryState is the open query, its text and the number of queries in
// its workbook.
type libraryState struct {
	path, sql string
	queries   int
}

func readLibraryState(t *testing.T, s *Shell) libraryState {
	t.Helper()

	var st libraryState

	onMain(t, func() {
		q, _ := s.Workspace.CurrentQuery()
		qs, _, err := s.Workspace.Library().Queries(q.Workbook)
		if err != nil {
			t.Fatal(err)
		}

		st = libraryState{path: q.Path, sql: strings.TrimSpace(s.Workspace.Tab().SQL), queries: len(qs)}
	})

	return st
}

// TestCommandClickExplorerTable ⌘-clicks a table in the explorer: a new
// query in the open query's workbook holds its Query template, the
// explorer stays shown, and a ⌘-double-click makes one query, not two.
// Controls: a plain click and a ⌘-click on a dataset make none.
func TestCommandClickExplorerTable(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() {
		s.revealGen++
		objc.Msg(s.Window, "close")
	})

	table, dataset := revealUsers(t, s)
	before := readLibraryState(t, s)

	// Each onMain runs after the work the click before it deferred.
	onMain(t, func() { appkit.ClickItem(s.Explorer.Outline, table, 1, 0) })
	onMain(t, func() { appkit.ClickItem(s.Explorer.Outline, dataset, 1, appkit.ModCommand) })

	if got := readLibraryState(t, s); got != before {
		t.Fatalf("plain click and ⌘-click on a dataset changed the library: %+v, was %+v", got, before)
	}

	onMain(t, func() { appkit.ClickItem(s.Explorer.Outline, table, 1, appkit.ModCommand) })
	onMain(t, func() { appkit.ClickItem(s.Explorer.Outline, table, 2, appkit.ModCommand) })

	after := readLibraryState(t, s)
	if after.queries != before.queries+1 || after.path == before.path ||
		filepath.Dir(after.path) != filepath.Dir(before.path) || after.sql != usersQuery {
		t.Errorf("⌘-double-click on users: %+v, was %+v; want one new query in the same workbook holding %q",
			after, before, usersQuery)
	}

	onMain(t, func() {
		if objc.Send[bool](s.Explorer.View, "isHidden") {
			t.Error("⌘-click switched the sidebar away from the explorer")
		}
	})
}

// TestCommandClickInspectorQuery clicks the inspector's Query button: a
// plain click appends the template to the open query, a ⌘-click puts it
// in a new query.
func TestCommandClickInspectorQuery(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() {
		s.revealGen++
		objc.Msg(s.Window, "close")
	})

	table, _ := revealUsers(t, s)

	onMain(t, func() {
		info, _ := s.Explorer.Model.Info(table)
		s.Inspector.Show(info)
	})

	before := readLibraryState(t, s)

	onMain(t, func() { appkit.ClickView(s.Inspector.queryButton, 0) })
	waitMain(t, "the template appended", func() bool {
		return strings.Contains(s.Workspace.Tab().SQL, usersQuery)
	})

	if got := readLibraryState(t, s); got.path != before.path || got.queries != before.queries {
		t.Fatalf("plain click on Query: %+v, was %+v; want the same query", got, before)
	}

	onMain(t, func() { appkit.ClickView(s.Inspector.queryButton, appkit.ModCommand) })

	after := readLibraryState(t, s)
	if after.queries != before.queries+1 || after.path == before.path || after.sql != usersQuery {
		t.Errorf("⌘-click on Query: %+v, was %+v; want a new query holding %q", after, before, usersQuery)
	}

	// A plain click on a job's read-only SQL opens a new query too: the
	// read-only document is not appended to, and the tooltip says so.
	var (
		tips  [2]string
		wasRO bool
	)

	onMain(t, func() {
		tips[0] = objc.GoString(objc.Msg(s.Inspector.queryButton, "toolTip"))
		s.OpenJobDoc(app.JobRow{Ref: bq.JobRef{Project: app.FakeProject, JobID: "job_ro"}, SQL: "SELECT 1"})

		info, _ := s.Explorer.Model.Info(table)
		s.Inspector.Show(info)
		tips[1], wasRO = objc.GoString(objc.Msg(s.Inspector.queryButton, "toolTip")), s.readOnly
	})
	onMain(t, func() { appkit.ClickView(s.Inspector.queryButton, 0) })

	ro := readLibraryState(t, s)

	if !wasRO || ro.queries != after.queries+1 || ro.sql != usersQuery {
		t.Errorf("plain click on read-only SQL (read-only %v): %+v, was %+v; want a new query holding %q", wasRO, ro, after, usersQuery)
	}

	if tips[0] != queryButtonTip || tips[1] != queryButtonTipReadOnly {
		t.Errorf("tooltips %q, want %q then %q", tips, queryButtonTip, queryButtonTipReadOnly)
	}
}

// TestTreeDragText checks what tree rows drag into the editor: an
// object's SQL reference, as ⌘C copies it; a query row drags nothing.
func TestTreeDragText(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() {
		s.revealGen++
		objc.Msg(s.Window, "close")
	})

	table, dataset := revealUsers(t, s)

	onMain(t, func() {
		for _, c := range []struct {
			item uint64
			want string
		}{
			{table, "`" + app.FakeProject + ".analytics.users`"},
			{dataset, "`" + app.FakeProject + ".analytics`"},
		} {
			if got := appkit.DragString(s.Explorer.Outline, c.item); got != c.want {
				t.Errorf("explorer item %d drags %q, want %q", c.item, got, c.want)
			}
		}

		s.SelectSidebar(SidebarWorkbooks)

		id, ok := s.Workbooks.ID(qs[0].Path)
		if !ok {
			t.Fatalf("no Workbooks row for %s", qs[0].Path)
		}

		if got := appkit.DragString(s.Workbooks.Outline, id); got != "" {
			t.Errorf("query row drags %q", got)
		}
	})
}

// TestEditorDrop drops text on the editor page as the trees' drags
// deliver it (plain text): a table reference lands at the drop point and
// nothing else, text up to the drop limit lands and text past it does
// not, and a drop without text (a file) changes nothing but is still
// taken, so the page never navigates to it.
func TestEditorDrop(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	const limit = 16

	ref := "`p.d.t`"
	atLimit := strings.Repeat("x", limit)
	drops := []string{ref, atLimit, atLimit + "x", ""}

	raw, err := s.Editor.ProbeDrop(limit, drops, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	var got struct {
		Drops []struct {
			Text, Target, Error string
			Taken               bool
		}
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}

	if len(got.Drops) != len(drops) {
		t.Fatalf("probe made %d drops, want %d: %s", len(got.Drops), len(drops), raw)
	}

	query := func(from string) string { return "SELECT *\nFROM " + from + "\nLIMIT 1" } //nolint:unqueryvet // the probe's fixed query

	for i, want := range []string{query(ref), query(atLimit), query(""), query("")} {
		if d := got.Drops[i]; d.Text != want || !d.Taken || d.Error != "" {
			t.Errorf("drop %d (%d chars) on %q: text %q, taken %v, error %q; want %q, taken",
				i, len(drops[i]), d.Target, d.Text, d.Taken, d.Error, want)
		}
	}
}
