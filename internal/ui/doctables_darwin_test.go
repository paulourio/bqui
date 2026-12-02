//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

func newTablesShell(t *testing.T) *Shell {
	t.Helper()

	s, err := NewShell(Options{
		Deterministic: true,
		Backend:       &app.FakeBackend{},
		Queries:       &stubQueryBackend{schema: nestedTestBQSchema()},
		Jobs:          &app.FakeBackend{},
		SpillDir:      t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	s.SelectSidebar(SidebarWorkbooks)

	return s
}

func tablesView(refs ...string) app.DocTablesView {
	var res lsp.DocumentTablesResult

	for i, r := range refs {
		role := "read"
		if r[0] == '>' {
			role, r = "write", r[1:]
		}

		res.Tables = append(res.Tables, lsp.DocumentTableEntry{Ref: r, Role: role, Statement: i})
	}

	return app.DocTablesView{Status: app.DocTablesReady, Tables: app.DocTablesOf(res, nil)}
}

func TestDocTablesGroups(t *testing.T) {
	for _, id := range []uint64{tablesDstID, tablesRefID} {
		if a, b := objc.Number(id), objc.Number(id); id >= 1<<55 || a != b {
			t.Errorf("group ID %d is not a stable tagged pointer", id)
		}
	}

	onMain(t, func() {
		s := newTablesShell(t)
		defer objc.Msg(s.Window, "close")

		p := s.Workbooks
		src := workbooksSource{p}

		root := src.Children(0)
		if !slices.Contains(root, tablesDstID) || !slices.Contains(root, tablesRefID) {
			t.Fatalf("root = %v", root)
		}

		for role, id := range tableGroupIDs {
			if c := src.Cell(id); !c.Group || c.Title != [2]string{"Destination Tables", "Referenced Tables"}[role] {
				t.Errorf("group cell %+v", c)
			}
		}

		// Job History left the tree for History (negative control).
		for _, id := range root {
			if c := src.Cell(id); c.Title == app.JobHistoryTitle {
				t.Errorf("root row %d is %q", id, c.Title)
			}
		}

		p.showTablesView(tablesView(">smoke-proj.scratch.summary", "bigquery-public-data.samples.shakespeare", "smoke-proj.scratch.summary"))

		if got := p.TableGroup("destination"); !slices.Equal(got, []string{"smoke-proj/scratch/summary"}) {
			t.Errorf("destination = %q", got)
		}

		if got := p.TableGroup("reference"); !slices.Equal(got, []string{"bigquery-public-data/samples/shakespeare", "smoke-proj/scratch/summary"}) {
			t.Errorf("reference = %q", got)
		}

		id, ok := p.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare")
		if !ok || !p.TableGroupExpanded("reference") {
			t.Fatalf("shakespeare row %v, expanded %v", ok, p.TableGroupExpanded("reference"))
		}

		if c := src.Cell(id); c.Title != "shakespeare" || c.Symbol != kindSymbol(app.KindTable) {
			t.Errorf("table cell %+v", c)
		}

		// The row is visible: its project and dataset are expanded.
		if objc.Send[int64](p.Outline.View, "rowForItem:", objc.Number(id)) < 0 {
			t.Error("shakespeare row not visible")
		}

		// ⌘C copies the SQL reference; a query row copies nothing.
		if got := p.CopyRow(id); got != "`bigquery-public-data.samples.shakespeare`" {
			t.Errorf("copy = %q", got)
		}

		if q, ok := p.ID(s.Workspace.Tab().File); ok && p.CopyRow(q) != "" {
			t.Error("a query row copies text")
		}

		if p.CopyRow(tablesRefID) != "" {
			t.Error("a group header copies text")
		}
	})
}

func TestDocTablesMenus(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer objc.Msg(s.Window, "close")

		p := s.Workbooks
		p.showTablesView(tablesView("bigquery-public-data.samples.shakespeare", "d.loose"))

		id, _ := p.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare")
		info := p.tables.byID[id].Object

		want := append(menuTitles(s.objectMenu(info, objectMenuOptions{})), "-", "Show in Explorer")
		if got := menuTitles(p.TablesMenu(id)); !slices.Equal(got, want) || !slices.Contains(got, "Preview") {
			t.Errorf("table menu %q, want %q", got, want)
		}

		ds, _ := p.TableRowID("reference", "bigquery-public-data", "samples")
		if got := menuTitles(p.TablesMenu(ds)); len(got) == 0 || got[0] != "Add to Starred" {
			t.Errorf("dataset menu %q", got)
		}

		if got := menuTitles(p.TablesMenu(tablesRefID)); !slices.Equal(got, []string{"Refresh"}) {
			t.Errorf("group menu %q", got)
		}

		loose := p.tables.keyIDs[app.TableKey(app.RoleReference, "#unresolved", "d.loose")]
		if got := menuTitles(p.TablesMenu(loose)); !slices.Equal(got, []string{"Copy Name"}) {
			t.Errorf("unresolved menu %q", got)
		}
	})
}

func TestDocTablesStability(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer objc.Msg(s.Window, "close")

		p := s.Workbooks
		v := tablesView("bigquery-public-data.samples.shakespeare", "smoke-proj.scratch.summary")
		p.showTablesView(v)

		id, _ := p.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare")
		scratch, _ := p.TableRowID("reference", "smoke-proj", "scratch")

		p.Outline.Collapse(scratch, false)
		p.Outline.Focus()
		p.Outline.Select(id)

		reloads, reads := p.TableReloads(), p.libraryReads

		// An identical view reloads nothing and reads no library.
		p.showTablesView(tablesView("bigquery-public-data.samples.shakespeare", "smoke-proj.scratch.summary"))

		if p.TableReloads() != reloads || p.libraryReads != reads {
			t.Errorf("identical view: %d reloads, %d library reads", p.TableReloads()-reloads, p.libraryReads-reads)
		}

		// Another table keeps the selected row, its ID and the fold.
		p.showTablesView(tablesView("bigquery-public-data.samples.shakespeare", "smoke-proj.scratch.summary", "bigquery-public-data.samples.natality"))

		if again, _ := p.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare"); again != id {
			t.Errorf("shakespeare ID %d → %d", id, again)
		}

		if p.Outline.Selected() != id {
			t.Errorf("selection moved to %d", p.Outline.Selected())
		}

		if p.Outline.IsExpanded(scratch) {
			t.Error("folded dataset opened")
		}

		if p.TableReloads() != reloads+1 || p.libraryReads != reads {
			t.Errorf("one-group change: %d reloads, %d library reads", p.TableReloads()-reloads, p.libraryReads-reads)
		}

		// A filter goes through rebuild and shows matches only; clearing it
		// keeps the fold.
		p.filter = "shakes"
		p.rebuild()

		if got := p.TableGroup("reference"); !slices.Equal(got, []string{"bigquery-public-data/samples/shakespeare"}) {
			t.Errorf("filtered = %q", got)
		}

		p.filter = ""
		p.rebuild()

		if p.Outline.IsExpanded(scratch) {
			t.Error("fold lost after filtering")
		}
	})
}

func TestDocTablesGroupFoldSaved(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer objc.Msg(s.Window, "close")

		p := s.Workbooks
		p.CollapseTableGroup("reference")

		if p.TableGroupExpanded("reference") || !p.TableGroupExpanded("destination") {
			t.Fatal("collapse folded the wrong group")
		}

		if got := p.collapsedTableGroups(); !slices.Equal(got, []string{"reference"}) {
			t.Errorf("saved folds %q", got)
		}

		p.rebuild()

		if p.TableGroupExpanded("reference") {
			t.Error("rebuild reopened a folded group")
		}

		p.resetTableFolds()
		p.rebuild()

		if !p.TableGroupExpanded("reference") {
			t.Error("reset kept the fold")
		}
	})
}
