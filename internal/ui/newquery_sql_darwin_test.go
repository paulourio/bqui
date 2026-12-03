//go:build darwin

package ui

import (
	"os"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

// Open in Editor on an SQL row opens its whole SQL in a new query named
// after the object, leaving the open query's file alone.
func TestDetailsOpenInEditorNewQuery(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 'mine'")

	before, err := os.ReadFile(qs[0].Path)
	if err != nil || !strings.Contains(string(before), "SELECT 'mine'") {
		t.Fatalf("open query's file: %q %v", before, err)
	}

	big := strings.Repeat("select 1 as x;\n", 70<<10/15)
	base := len(mustQueries(t, lib, qs[0].Workbook))

	var (
		name, text string
		side       int
	)

	onMain(t, func() {
		s.SelectSidebar(SidebarExplorer)

		src := s.Inspector.detailsSrc
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("View query", big, "p.d.v")}}})
		menuItem(t, s.Inspector.DetailsMenu("View query"), "Open in Editor").Run()

		q, _ := s.Workspace.CurrentQuery()
		name, text = q.Name, strings.TrimSpace(s.Workspace.Tab().SQL)
		side = s.sideTabs.Selected()
	})

	// The sidebar stays on Explorer (⌘N would switch to Workbooks).
	if side != SidebarExplorer {
		t.Errorf("sidebar switched to %d", side)
	}

	if name != "Query of p.d.v" || text != strings.TrimSpace(big) {
		t.Errorf("first: %q holding %d bytes (want %d)", name, len(text), len(strings.TrimSpace(big)))
	}

	// Again, formatted: a -2 query holding the formatted text.
	onMain(t, func() {
		src := s.Inspector.detailsSrc
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("View query", sqlRowView, "p.d.v")}}})
		st := src.sqlState(2)
		st.formatted, st.text, st.row = true, "SELECT\n  user_id", app.FormattedDetail(src.rows[2], "SELECT\n  user_id")
		menuItem(t, s.Inspector.DetailsMenu("View query"), "Open in Editor").Run()

		q, _ := s.Workspace.CurrentQuery()
		name, text = q.Name, strings.TrimSpace(s.Workspace.Tab().SQL)
	})

	if name != "Query of p.d.v-2" || text != "SELECT\n  user_id" {
		t.Errorf("second: %q holding %q", name, text)
	}

	if after, _ := os.ReadFile(qs[0].Path); string(after) != string(before) {
		t.Errorf("open query's file changed: %q", after)
	}

	if n := len(mustQueries(t, lib, qs[0].Workbook)); n != base+2 {
		t.Errorf("%d queries in the workbook, want %d", n, base+2)
	}
}

// Past the new query bound nothing is created and the status names it;
// at the bound the new query is created and opened (control).
func TestOpenSQLInNewQueryBound(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 'mine'")
	at := strings.Repeat("x", store.MaxNewQueryTextBytes)
	base := len(mustQueries(t, lib, qs[0].Workbook))

	var (
		msg        string
		open       store.Query
		openLength int
	)

	onMain(t, func() {
		s.OpenSQLInNewQuery("p.d.v", at+"x")
		msg = s.Message().Text
		open, _ = s.Workspace.CurrentQuery()
	})

	if !strings.Contains(msg, "Open in Editor") || !strings.Contains(msg, "16 MiB") || open.Path != qs[0].Path {
		t.Errorf("over the bound: status %q, open %s", msg, open.Name)
	}

	if n := len(mustQueries(t, lib, qs[0].Workbook)); n != base {
		t.Errorf("%d queries after the refused open, want %d", n, base)
	}

	onMain(t, func() {
		s.OpenSQLInNewQuery("p.d.v", at)
		open, _ = s.Workspace.CurrentQuery()
		openLength = len(strings.TrimSpace(s.Workspace.Tab().SQL))
	})

	if open.Name != "Query of p.d.v" || openLength != len(at) {
		t.Errorf("at the bound: open %q holding %d bytes, want %d", open.Name, openLength, len(at))
	}

	if n := len(mustQueries(t, lib, qs[0].Workbook)); n != base+1 {
		t.Errorf("%d queries after an open at the bound, want %d", n, base+1)
	}
}

func mustQueries(t *testing.T, lib *store.Library, wb string) []store.Query {
	t.Helper()

	qs, _, err := lib.Queries(wb)
	if err != nil {
		t.Fatal(err)
	}

	return qs
}
