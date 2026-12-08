//go:build darwin

package ui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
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
	for _, id := range tableGroupIDs {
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
		if !slices.Contains(root, tablesDstID) || !slices.Contains(root, tablesRefID) || !slices.Contains(root, tablesTmpID) {
			t.Fatalf("root = %v", root)
		}

		for role, id := range tableGroupIDs {
			if c := src.Cell(id); !c.Group || c.Title != [3]string{"Destination Tables", "Referenced Tables", "Temp Tables"}[role] {
				t.Errorf("group cell %+v", c)
			}
		}

		// Job History left the tree for History (negative control).
		for _, id := range root {
			if c := src.Cell(id); c.Title == "Job History" {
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
		if got := menuTitles(p.TablesMenu(id)); !slices.Equal(got, want) || !slices.Contains(got, "Show Schema") || !slices.Contains(got, "Preview") {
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

func TestTempTablesRows(t *testing.T) {
	var (
		s              *Shell
		stage, result  uint64
		shakespeareRef = "bigquery-public-data.samples.shakespeare"
	)

	onMain(t, func() {
		s = newTablesShell(t)
		isolateTables(s)
	})
	pumpMain(t) // reloads the shell posted before isolateTables

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	p := s.Workbooks

	onMain(t, func() {
		s.Inspector.Show(app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "shakespeare"})

		v := tablesView(shakespeareRef)
		v.Temps = app.DocTemps{
			Tables: []app.DocTemp{{Name: "Stage", Statement: 0, Line: 3, Column: 5, Statements: []int{0}}},
			Result: &app.TempRef{Statement: 2, Line: 9, Column: 1},
		}
		p.showTablesView(v)

		if got := p.TableGroup("temp"); !slices.Equal(got, []string{"Stage", app.ResultTitle}) {
			t.Fatalf("temp rows %q", got)
		}

		var ok, ok2 bool

		stage, ok = p.TableRowID("temp", "Stage") // names are case-sensitive
		result, ok2 = p.TableRowID("temp", app.ResultTitle)

		if !ok || !ok2 || !p.TableGroupExpanded("temp") {
			t.Fatalf("rows %v %v, expanded %v", ok, ok2, p.TableGroupExpanded("temp"))
		}

		if c := (workbooksSource{p}).Cell(stage); c.Title != "Stage" || c.Symbol != kindSymbol(app.KindTable) {
			t.Errorf("stage cell %+v", c)
		}

		if got := menuTitles(p.TablesMenu(stage)); !slices.Equal(got, []string{"Show Schema", "Preview", "Go to Statement", "Copy Name"}) {
			t.Errorf("stage menu %q", got)
		}

		if got := menuTitles(p.TablesMenu(result)); !slices.Equal(got, []string{"Show Schema", "Preview", "Go to Statement"}) {
			t.Errorf("result menu %q", got)
		}

		if p.CopyRow(stage) != "Stage" || p.CopyRow(result) != "" {
			t.Errorf("copy %q / %q", p.CopyRow(stage), p.CopyRow(result))
		}
	})

	// Selecting a row sends the editor to its statement (on the next
	// main-loop turn, as the outline posts selections); the inspector
	// keeps its object.
	for _, tc := range []struct {
		row       *uint64
		line, col int
	}{{&stage, 3, 5}, {&result, 9, 1}} {
		onMain(t, func() {
			p.Outline.Focus()

			if !p.Outline.Select(*tc.row) {
				t.Errorf("row %d not selectable", *tc.row)
			}
		})

		if !pumpUntil(t, func() bool {
			l, c := s.Editor.LastGoTo()

			return l == tc.line && c == tc.col
		}) {
			l, c := s.Editor.LastGoTo()
			t.Errorf("row %d went to %d:%d, want %d:%d", *tc.row, l, c, tc.line, tc.col)
		}
	}

	onMain(t, func() {
		if got := s.Inspector.Current().FullID(); got != shakespeareRef {
			t.Errorf("selecting a temp row inspected %q", got)
		}

		// ⌘-click on a temp row opens no query: the click selects it.
		if p.tableCommandClick(stage) {
			t.Error("⌘-click on a temp table opened a query")
		}

		// The group's fold is saved like the others'.
		p.CollapseTableGroup("temp")

		if got := p.collapsedTableGroups(); !slices.Equal(got, []string{"temp"}) {
			t.Errorf("saved folds %q", got)
		}
	})
}

// TestDocTablesShowSchema verifies Show Schema from the Destination Tables,
// Referenced Tables and Temp Tables (temp table and <Result>) context menus:
// each opens a collapsed inspector on the Schema tab without changing the
// remembered tab or starting a preview.
func TestDocTablesShowSchema(t *testing.T) {
	const (
		destRef   = app.FakeProject + ".analytics.orders"
		refRef    = app.FakeProject + ".analytics.events"
		scriptSQL = "CREATE TEMP TABLE stage AS SELECT 1 AS x;\nSELECT x FROM stage;\n"
	)

	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	q, err := lib.CreateQuery(wb.Name, scriptSQL)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			Workspace:     w,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
		})
		if serr != nil {
			t.Fatal(serr)
		}

		s.SelectSidebar(SidebarWorkbooks)
		s.OpenLibraryQuery(q.Path)
		isolateTables(s)
	})
	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	pumpMain(t)

	var dstID, refID, stageID, resultID uint64

	onMain(t, func() {
		v := tablesView(">"+destRef, refRef)
		v.Temps = app.DocTemps{
			Tables: []app.DocTemp{{Name: "stage", Statement: 0, Line: 1, Column: 1, Statements: []int{0}}},
			Result: &app.TempRef{Statement: 1, Line: 2, Column: 1},
		}
		s.Workbooks.showTablesView(v)

		var ok1, ok2, ok3, ok4 bool

		dstID, ok1 = s.Workbooks.TableRowID("destination", app.FakeProject, "analytics", "orders")
		refID, ok2 = s.Workbooks.TableRowID("reference", app.FakeProject, "analytics", "events")
		stageID, ok3 = s.Workbooks.TableRowID("temp", "stage")
		resultID, ok4 = s.Workbooks.TableRowID("temp", app.ResultTitle)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			t.Fatalf("rows present: dst=%v ref=%v stage=%v result=%v", ok1, ok2, ok3, ok4)
		}
	})

	// Show Schema on Destination and Referenced rows opens a collapsed
	// inspector on the Schema tab even when the remembered tab is Preview,
	// without starting a preview or changing wantSeg.
	for _, tc := range []struct {
		name string
		row  uint64
		want string
	}{
		{"destination", dstID, destRef},
		{"reference", refID, refRef},
	} {
		onMain(t, func() {
			s.Inspector.wantSeg = segPreview
			s.setPaneCollapsed(inspectorItem, true)
			menuItem(t, s.Workbooks.TablesMenu(tc.row), "Show Schema").Run()
		})

		waitMain(t, tc.name+" schema in inspector", func() bool {
			return s.Inspector.Current().FullID() == tc.want && s.Inspector.TableLoaded() && s.Inspector.Segment() == segSchema
		})

		onMain(t, func() {
			if inspectorCollapsed(s) {
				t.Errorf("%s: inspector still collapsed after Show Schema", tc.name)
			}

			if s.Inspector.PreviewPane().Current() != nil {
				t.Errorf("%s: Show Schema started a preview", tc.name)
			}

			if s.Inspector.wantSeg != segPreview {
				t.Errorf("%s: Show Schema changed remembered tab to %d, want %d", tc.name, s.Inspector.wantSeg, segPreview)
			}
		})
	}

	// Show Schema on a temp table before any run warns to run the query first.
	onMain(t, func() {
		menuItem(t, s.Workbooks.TablesMenu(stageID), "Show Schema").Run()
	})
	waitMain(t, "no-run warning", func() bool {
		return strings.HasPrefix(s.Message().Text, "Run the query first")
	})

	// Run the script, then Show Schema on stage and <Result>.
	refs := runToEnd(t, s, scriptSQL)
	job := refs.run.Value().Snapshot().Job.JobID
	wantStage := app.FakeProject + "._script" + job + ".stage"
	wantAnon := app.FakeProject + "._script" + job + ".anon1"

	waitMain(t, "script run recorded", func() bool {
		runs, _, _ := s.Workspace.FileRuns(context.Background(), "")
		j, err := app.TempRunJob(runs)

		return err == nil && j.JobID == job
	})

	for _, tc := range []struct {
		name string
		row  uint64
		want string
	}{
		{"temp", stageID, wantStage},
		{"result", resultID, wantAnon},
	} {
		onMain(t, func() {
			s.Inspector.wantSeg = segPreview
			s.setPaneCollapsed(inspectorItem, true)
			menuItem(t, s.Workbooks.TablesMenu(tc.row), "Show Schema").Run()
		})

		waitMain(t, tc.name+" schema in inspector", func() bool {
			return s.Inspector.Current().FullID() == tc.want && s.Inspector.TableLoaded() && s.Inspector.Segment() == segSchema
		})

		onMain(t, func() {
			if inspectorCollapsed(s) {
				t.Errorf("%s: inspector still collapsed after Show Schema", tc.name)
			}

			if s.Inspector.SchemaFields() == 0 {
				t.Errorf("%s: Show Schema loaded 0 schema fields", tc.name)
			}

			if s.Inspector.PreviewPane().Current() != nil {
				t.Errorf("%s: Show Schema started a preview", tc.name)
			}

			if s.Inspector.wantSeg != segPreview {
				t.Errorf("%s: Show Schema changed remembered tab to %d, want %d", tc.name, s.Inspector.wantSeg, segPreview)
			}
		})
	}
}
