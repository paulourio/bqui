//go:build darwin

package smoke

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// The script tables-roles lists: a CTAS target, a MERGE target (written
// and read), a public table read twice, and a CTE that is no table.
const (
	tablesSummary     = "smoke-proj/scratch/summary"
	tablesShakespeare = "bigquery-public-data/samples/shakespeare"
	tablesNatality    = "bigquery-public-data/samples/natality"
	tablesScript      = "CREATE OR REPLACE TABLE `smoke-proj.scratch.summary` AS\n" +
		"SELECT corpus FROM `bigquery-public-data.samples.shakespeare`;\n" +
		"MERGE `smoke-proj.scratch.summary` t USING `bigquery-public-data.samples.shakespeare` s\n" +
		"ON t.corpus = s.corpus WHEN MATCHED THEN DELETE;\n" +
		"WITH cte AS (SELECT 1 AS x) SELECT x FROM cte;\n"
	tablesNatalitySQL = "SELECT year FROM `bigquery-public-data.samples.natality`;\n"
)

// docTablesResult captures the Workbooks table groups.
type docTablesResult struct {
	Roots              []string
	Dst, Ref           []string
	Inspected          string
	Menu, ExplorerMenu []string
	RevealSidebar      int
	RevealSelected     bool

	LiveRef            []string
	LiveSameID, Folded bool

	// After unfolding Referenced Tables, whose rows changed while folded:
	// its project and dataset open, the dataset folded before stays so.
	UnfoldOpen, UnfoldKept bool

	SwitchDst, SwitchRef     []string
	SwitchNotes              [2][]string
	BackRef                  []string
	SyntaxNotes, FixedRef    []string
	SyntaxRef, SyntaxDst     []string // the broken query's reference rows, destination notes
	FilterShakes, FilterNone []string
	FilterNoneNotes          []string
	UnfilteredRef            []string
	FoldAfterFilter          bool

	CutRows, CutNotes          [2]int // 257 statements: reference rows, groups with the note
	ControlRows, ControlNotes  [2]int // 256 statements
	ResetExpanded, ResetFolded bool

	// ⌘-click on the shakespeare reference row: the new query's text,
	// whether it is another query of the same workbook, the sidebar shown
	// after it; and what the row drags into the editor.
	CmdClickSQL     string
	CmdClickNew     bool
	CmdClickSidebar int
	CmdClickDrag    string

	Shot, Err string
}

// hasCutNote reports a group that ends with the 256-entry note.
func hasCutNote(notes []string) bool {
	return slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, "Only the first 256") })
}

func cutScript(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "SELECT x FROM `smoke-proj.cut.t_%03d`;\n", i)
	}

	return b.String()
}

// docTablesFlow opens a query of its own and follows its tables through
// edits, a switch, a syntax error, the filter and bqpls' entry cap.
func docTablesFlow(s *ui.Shell, dir string) docTablesResult {
	var r docTablesResult

	w := s.Workbooks

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	lib := s.Workspace.Library()

	q, err := lib.CreateQuery(orig.Workbook, tablesScript)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	// Each text is a query of its own: replacing a model's whole text
	// races Monaco's semantic tokens, which logs console errors.
	queries := map[string]string{}

	for name, text := range map[string]string{
		"other": "SELECT 1;\n", "syntax": "SELEC x FROM `smoke-proj.scratch.summary`;\n",
		"cut256": cutScript(256), "cut257": cutScript(257),
	} {
		nq, err := lib.CreateQuery(orig.Workbook, text)
		if err != nil {
			r.Err = err.Error()

			return r
		}

		queries[name] = nq.Path
	}

	defer onMain(func() { s.OpenLibraryQuery(orig.Path) })

	refHas := func(want ...string) func() bool {
		return func() bool {
			got := w.TableGroup("reference")

			return !slices.ContainsFunc(want, func(t string) bool { return !slices.Contains(got, t) })
		}
	}

	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.OpenLibraryQuery(q.Path)
	})
	waitMain(loadTimeout, func() bool { return len(w.TableGroup("destination")) > 0 && refHas(tablesShakespeare, tablesSummary)() })
	onMain(func() {
		r.Roots, r.Dst, r.Ref = w.RootTitles(), w.TableGroup("destination"), w.TableGroup("reference")
		r.Shot = "doc-tables.png"

		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})

	shakes, _ := w.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare")
	docTablesInspect(s, &r, shakes)

	// Live edit: fold a dataset, then add a statement.
	var scratch uint64

	onMain(func() {
		scratch, _ = w.TableRowID("reference", "smoke-proj", "scratch")
		w.Outline.Collapse(scratch, false)
		s.Editor.AppendText(tablesNatalitySQL)
	})
	waitMain(loadTimeout, refHas(tablesNatality))
	// The edit is saved before the switch below, so it comes back.
	waitMain(loadTimeout, func() bool { return strings.Contains(s.Workspace.Tab().SQL, "natality") })
	onMain(func() {
		r.LiveRef = w.TableGroup("reference")
		id, _ := w.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare")
		r.LiveSameID, r.Folded = id == shakes, !w.Outline.IsExpanded(scratch)
	})

	// Another query: none of these tables remain; back again lists them.
	// Referenced Tables is folded meanwhile, so its rows come back under a
	// folded group (tables-unfold).
	onMain(func() {
		w.CollapseTableGroup("reference")
		s.OpenLibraryQuery(queries["other"])
	})
	waitMain(loadTimeout, func() bool {
		return slices.Contains(w.TableNotes("reference"), "This query reads no tables")
	})
	onMain(func() {
		r.SwitchDst, r.SwitchRef = w.TableGroup("destination"), w.TableGroup("reference")
		r.SwitchNotes = [2][]string{w.TableNotes("destination"), w.TableNotes("reference")}
		s.OpenLibraryQuery(q.Path)
	})
	waitMain(loadTimeout, refHas(tablesNatality, tablesShakespeare))
	onMain(func() {
		r.BackRef = w.TableGroup("reference")
		w.ExpandTableGroup("reference")
	})

	// Opening the group opens its rows, except the dataset folded above.
	open := func(path ...string) bool {
		id, ok := w.TableRowID("reference", path...)

		return ok && w.Outline.IsExpanded(id)
	}

	r.UnfoldOpen = waitMain(loadTimeout, func() bool { return open("bigquery-public-data") && open("bigquery-public-data", "samples") })
	onMain(func() { r.UnfoldKept = !open("smoke-proj", "scratch") && open("smoke-proj") })

	docTablesSyntaxAndFilter(s, &r, q.Path, queries["syntax"])
	docTablesCut(s, &r, queries["cut256"], queries["cut257"])
	docTablesCommandClick(s, &r, q.Path)
	docTablesReset(s, &r)

	return r
}

// docTablesCommandClick reopens the tables query, drags and ⌘-clicks its
// shakespeare reference row, and leaves the new query open.
func docTablesCommandClick(s *ui.Shell, r *docTablesResult, path string) {
	w := s.Workbooks

	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.OpenLibraryQuery(path)
	})

	var shakes uint64

	waitMain(loadTimeout, func() bool {
		id, ok := w.TableRowID("reference", "bigquery-public-data", "samples", "shakespeare")
		shakes = id

		return ok && objc.Send[int64](w.Outline.View, "rowForItem:", objc.Number(id)) >= 0
	})
	onMain(func() {
		r.CmdClickDrag = appkit.DragString(w.Outline, shakes)
		appkit.ClickItem(w.Outline, shakes, 1, appkit.ModCommand)
	})
	waitMain(loadTimeout, func() bool {
		q, _ := s.Workspace.CurrentQuery()

		return q.Path != path && strings.Contains(s.Workspace.Tab().SQL, "shakespeare")
	})
	onMain(func() {
		q, _ := s.Workspace.CurrentQuery()
		r.CmdClickSQL = strings.TrimSpace(s.Workspace.Tab().SQL)
		r.CmdClickNew = q.Path != path && filepath.Dir(q.Path) == filepath.Dir(path)
		r.CmdClickSidebar = s.SidebarSection()
	})
}

// docTablesInspect selects a table row and runs Show in Explorer from its
// menu, comparing the menu with the explorer's for the same table.
func docTablesInspect(s *ui.Shell, r *docTablesResult, shakes uint64) {
	w := s.Workbooks

	onMain(func() {
		w.Outline.Focus()
		w.Outline.Select(shakes)
	})
	waitMain(loadTimeout, func() bool { return s.Inspector.Current().FullID() == "bigquery-public-data.samples.shakespeare" })
	onMain(func() {
		r.Inspected = s.Inspector.Current().FullID()
		r.Menu = menuTitles(w.TablesMenu(shakes))
	})

	// The explorer's node for the same table (its dataset may need loading).
	m := s.Explorer.Model

	var node uint64

	waitMain(loadTimeout, func() bool {
		if id, ok := m.Find("bigquery-public-data", "samples", "shakespeare"); ok {
			node = id

			return true
		}

		for _, k := range [][2]string{{"bigquery-public-data", ""}, {"bigquery-public-data", "samples"}} {
			if id, ok := m.Find(k[0], k[1], ""); ok && !m.Loaded(id) {
				m.Expand(id)
			}
		}

		return false
	})

	onMain(func() {
		if node != 0 {
			r.ExplorerMenu = menuTitles(s.Explorer.Menu(node))
		}

		for _, it := range w.TablesMenu(shakes) {
			if it.Title == "Show in Explorer" {
				it.Run()
			}
		}
	})
	// Show in Explorer selects the table in the unified sidebar.
	r.RevealSelected = waitMain(loadTimeout, func() bool {
		if node == 0 {
			return false
		}

		row, ok := s.SidebarRowForNode(node)

		return ok && s.SidebarOutline().Selected() == row
	})
	onMain(func() {
		r.RevealSidebar = s.SidebarSection()
		s.SelectSidebar(ui.SidebarWorkbooks)
	})
}

// docTablesSyntaxAndFilter opens a query that does not parse, then the
// script again, whose dataset fold must survive filtering.
func docTablesSyntaxAndFilter(s *ui.Shell, r *docTablesResult, script, broken string) {
	w := s.Workbooks

	onMain(func() { s.OpenLibraryQuery(broken) })
	waitMain(loadTimeout, func() bool { return slices.Contains(w.TableNotes("reference"), app.SyntaxReadNote) })
	onMain(func() {
		r.SyntaxNotes, r.SyntaxRef, r.SyntaxDst = w.TableNotes("reference"), w.TableGroup("reference"), w.TableNotes("destination")
		s.OpenLibraryQuery(script)
	})
	waitMain(loadTimeout, func() bool { return len(w.TableGroup("reference")) == 3 })
	onMain(func() {
		r.FixedRef = w.TableGroup("reference")
		scratch, _ := w.TableRowID("reference", "smoke-proj", "scratch")

		w.SetFilter("shakes")
		r.FilterShakes = w.TableGroup("reference")
		w.SetFilter("zzz")
		r.FilterNone, r.FilterNoneNotes = w.TableGroup("reference"), w.TableNotes("reference")
		w.SetFilter("")
		r.UnfilteredRef = w.TableGroup("reference")
		r.FoldAfterFilter = !w.Outline.IsExpanded(scratch)
	})
}

// docTablesCut crosses bqpls' 256-entry cap, with a control at it.
func docTablesCut(s *ui.Shell, r *docTablesResult, control, cut string) {
	w := s.Workbooks

	for i, n := range []int{256, 257} {
		onMain(func() { s.OpenLibraryQuery([]string{control, cut}[i]) })
		waitMain(loadTimeout, func() bool {
			rows := len(w.TableGroup("reference"))

			return rows == 256 && (n == 256 || hasCutNote(w.TableNotes("reference")))
		})
		onMain(func() {
			rows, notes := &r.ControlRows, &r.ControlNotes
			if i == 1 {
				rows, notes = &r.CutRows, &r.CutNotes
			}

			rows[0], rows[1] = len(w.TableGroup("destination")), len(w.TableGroup("reference"))

			for role, name := range []string{"destination", "reference"} {
				if hasCutNote(w.TableNotes(name)) {
					notes[role]++
				}
			}
		})
	}
}

// docTablesReset checks that Reset Layout unfolds a folded group.
func docTablesReset(s *ui.Shell, r *docTablesResult) {
	w := s.Workbooks

	onMain(func() {
		w.CollapseTableGroup("reference")
		r.ResetFolded = !w.TableGroupExpanded("reference")
		s.ResetLayout()
		s.SelectSidebar(ui.SidebarWorkbooks)
		r.ResetExpanded = w.TableGroupExpanded("reference")
		s.SelectSidebar(ui.SidebarExplorer) // where Reset Layout leaves it
	})
}

func docTablesChecks(rep *Report, r docTablesResult) {
	hasGroups := slices.Contains(r.Roots, "Destination Tables") && slices.Contains(r.Roots, "Referenced Tables")
	rep.check("tables-groups", r.Err == "" && hasGroups && !slices.Contains(r.Roots, "Job History"),
		"top-level rows %q (no Job History) %s", r.Roots, r.Err)

	noCTE := !slices.ContainsFunc(r.Ref, func(t string) bool { return strings.HasSuffix(t, "/cte") })
	rep.check("tables-roles",
		slices.Equal(r.Dst, []string{tablesSummary}) && slices.Equal(r.Ref, []string{tablesShakespeare, tablesSummary}) && noCTE,
		"destination %q, reference %q (the MERGE target in both, no cte)", r.Dst, r.Ref)
	rep.check("tables-inspector", r.Inspected == "bigquery-public-data.samples.shakespeare",
		"selecting the shakespeare row inspects %q", r.Inspected)

	// Both trees share the object's menu; each ends with its own item: the
	// explorer's Collapse All, the tables tree's Show in Explorer.
	shared, explorerTail := r.ExplorerMenu, []string{"-", "Collapse All"}
	if len(shared) >= len(explorerTail) && slices.Equal(shared[len(shared)-len(explorerTail):], explorerTail) {
		shared = shared[:len(shared)-len(explorerTail)]
	} else {
		shared = nil // the explorer's menu lost its own item
	}

	want := append(slices.Clone(shared), "-", "Show in Explorer")
	rep.check("tables-menu", len(shared) > 0 && slices.Equal(r.Menu, want) && r.RevealSidebar == ui.SidebarExplorer && r.RevealSelected,
		"menu %q, explorer's %q; Show in Explorer: sidebar %d, node selected %v", r.Menu, r.ExplorerMenu, r.RevealSidebar, r.RevealSelected)
	rep.check("tables-live-edit", slices.Contains(r.LiveRef, tablesNatality) && r.LiveSameID && r.Folded,
		"after appending a statement: %q, shakespeare keeps its row %v, folded dataset stays folded %v", r.LiveRef, r.LiveSameID, r.Folded)

	switched := len(r.SwitchDst) == 0 && len(r.SwitchRef) == 0 &&
		slices.Equal(r.SwitchNotes[0], []string{"This query writes no tables"}) && slices.Equal(r.SwitchNotes[1], []string{"This query reads no tables"})
	rep.check("tables-switch", switched && slices.Contains(r.BackRef, tablesNatality),
		"SELECT 1: destination %q %q, reference %q %q; back: %q", r.SwitchDst, r.SwitchNotes[0], r.SwitchRef, r.SwitchNotes[1], r.BackRef)
	rep.check("tables-unfold", r.UnfoldOpen && r.UnfoldKept,
		"rows that changed under the folded group open with it: %v; the folded dataset stays folded: %v", r.UnfoldOpen, r.UnfoldKept)
	rep.check("tables-syntax",
		slices.Equal(r.SyntaxNotes, []string{app.SyntaxReadNote}) && slices.Equal(r.SyntaxRef, []string{tablesSummary}) &&
			slices.Equal(r.SyntaxDst, []string{"No tables found", app.SyntaxWriteNote}) && len(r.FixedRef) == 3,
		"broken: reference %q, notes %q, destination notes %q; fixed: %q", r.SyntaxRef, r.SyntaxNotes, r.SyntaxDst, r.FixedRef)
	rep.check("tables-filter",
		slices.Equal(r.FilterShakes, []string{tablesShakespeare}) && len(r.FilterNone) == 0 && slices.Contains(r.FilterNoneNotes, "No matches") &&
			len(r.UnfilteredRef) == 3 && r.FoldAfterFilter,
		"shakes %q; zzz %q %q; cleared %q, fold kept %v", r.FilterShakes, r.FilterNone, r.FilterNoneNotes, r.UnfilteredRef, r.FoldAfterFilter)
	rep.check("tables-cut", r.CutRows[1] == 256 && r.CutNotes == [2]int{1, 1} && r.ControlRows[1] == 256 && r.ControlNotes == [2]int{},
		"257 statements: %d reference rows, note in %v groups; 256 (control): %d rows, note in %v", r.CutRows[1], r.CutNotes, r.ControlRows[1], r.ControlNotes)
	rep.check("tables-reset-layout", r.ResetFolded && r.ResetExpanded,
		"folded %v, open after Reset Layout %v", r.ResetFolded, r.ResetExpanded)
	const shakesQuery = "SELECT *\nFROM `bigquery-public-data.samples.shakespeare`\nLIMIT 1000;" //nolint:unqueryvet // the Query template

	rep.check("tables-cmd-click", r.CmdClickNew && r.CmdClickSQL == shakesQuery && r.CmdClickSidebar == ui.SidebarWorkbooks,
		"⌘-click on shakespeare: new query in the workbook %v holding %q (sidebar %d)", r.CmdClickNew, r.CmdClickSQL, r.CmdClickSidebar)
	rep.check("tables-drag", r.CmdClickDrag == "`bigquery-public-data.samples.shakespeare`",
		"the shakespeare row drags %q", r.CmdClickDrag)
	rep.check("tables-screenshot", r.Shot != "" && !strings.HasPrefix(r.Shot, "✕"), "%s", r.Shot)
}

// menuTitles lists a menu's titles, "-" for separators.
func menuTitles(items []appkit.MenuItem) []string {
	var out []string

	for _, it := range items {
		t := it.Title
		if t == "" {
			t = "-"
		}

		out = append(out, t)
	}

	return out
}
