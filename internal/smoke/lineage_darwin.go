//go:build darwin

package smoke

import (
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/ui"
)

// lineageScript is the control-flow picture of docs/lineage.md: an IF
// with two CREATE TEMP TABLE src lanes, a WHILE that reads and rewrites
// agg, a statement with three CTEs, a literal EXECUTE IMMEDIATE (parsed)
// and one bqui cannot read (dynamic).
const lineageScript = "IF is_full THEN\n" +
	"  CREATE TEMP TABLE src AS SELECT id FROM prod.events;\n" +
	"ELSE\n" +
	"  CREATE TEMP TABLE src AS SELECT id FROM prod.recent;\n" +
	"END IF;\n" +
	"WHILE i < 3 DO\n" +
	"  INSERT INTO agg SELECT id FROM agg JOIN src USING (id);\n" +
	"END WHILE;\n" +
	"WITH daily AS (SELECT id FROM agg), spend AS (SELECT id FROM billing.invoices),\n" +
	"joined AS (SELECT id FROM daily JOIN spend USING (id)) SELECT id FROM joined;\n" +
	"EXECUTE IMMEDIATE 'SELECT id FROM d.t';\n" +
	"EXECUTE IMMEDIATE sql_var;\n"

// lineageBox is the statement box with the three CTEs.
const lineageBox = "6 · SELECT"

// lineageResult captures the Lineage tab.
type lineageResult struct {
	Labels  []string
	Titles  []string // every element's title
	Dynamic bool     // a node with the "dynamic" badge
	Banners []string
	// GraphTop and BannersBottom, in points from the pane's top: the
	// graph starts below the banners.
	GraphTop, BannersBottom float64
	Expanded                []string // titles visible after expanding lineageBox
	ExpandedOK              bool
	Applies                 int
	TabOnScreen             bool
	// Clicks on daily and on the ELSE lane's title: where the editor went
	// and where it should have.
	DailyGoTo, DailyWant [2]int
	ElseGoTo, ElseWant   [2]int
	Canvas               lineageCanvasResult
	Switch               lineageSwitchResult
	Err                  string
}

// lineageWaitTitle waits until the tab's scene holds title.
func lineageWaitTitle(s *ui.Shell, title string) bool {
	return waitMain(loadTimeout, func() bool {
		sc := s.Lineage().Scene()

		return sc != nil && slices.Contains(sceneTitles(sc), title)
	})
}

// sceneTitles are the element titles with table names as the script
// writes them ("prod.events", "agg").
func sceneTitles(sc *lineageview.Scene) []string { return sceneTitlesIn(sc, lineageview.NameDataset) }

// sceneTitlesIn are the element titles with table names in detail nm.
func sceneTitlesIn(sc *lineageview.Scene, nm lineageview.Names) []string {
	out := make([]string, 0, sc.Len())
	for i := range int32(sc.Len()) { //nolint:gosec // G115: at most dag.MaxNodes
		out = append(out, sc.Title(i, nm))
	}

	return out
}

// sceneElem is the element titled title, or -1.
func sceneElem(sc *lineageview.Scene, title string) int32 {
	for i := range int32(sc.Len()) { //nolint:gosec // G115: at most dag.MaxNodes
		if sc.Title(i, lineageview.NameDataset) == title {
			return i
		}
	}

	return -1
}

// lineageFlow opens lineageScript, shows the Lineage tab and expands the
// box with CTEs. It ends on the query that was open, on Results.
func lineageFlow(s *ui.Shell, dir string) lineageResult {
	var r lineageResult

	orig, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	q, err := s.Workspace.Library().CreateQuery(orig.Workbook, lineageScript)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer onMain(func() {
		s.SelectTab(ui.TabResults)
		s.OpenLibraryQuery(orig.Path)
	})

	onMain(func() {
		s.OpenLibraryQuery(q.Path)
		s.ShowBottomTab(ui.TabLineage)

		for i := range s.Tabs().SegmentCount() {
			r.Labels = append(r.Labels, s.Tabs().SegmentLabel(i))
		}
	})

	if !lineageWaitTitle(s, lineageBox) {
		r.Err = "no lineage graph"
	}

	onMain(func() { lineageRead(s, &r) })
	lineageExpand(s, &r)
	onMain(func() { lineageClicks(s, &r) })
	lineageCanvas(s, &r.Canvas)
	lineageStale(s, &r.Switch)
	lineageSwitch(s, dir, &r.Switch)

	return r
}

// lineageRead reads the drawn graph and clicks the ▸ of lineageBox.
func lineageRead(s *ui.Shell, r *lineageResult) {
	p := s.Lineage()
	r.TabOnScreen = s.SelectedTab() == ui.TabLineage
	r.Applies = s.LineageStats().Applies
	r.Banners = p.Banners()
	r.GraphTop, r.BannersBottom = p.GraphTop(), p.BannersBottom()

	sc := p.Scene()
	if sc == nil {
		return
	}

	r.Titles = sceneTitles(sc)

	for i := range int32(sc.Len()) { //nolint:gosec // G115: at most dag.MaxNodes
		if n := sc.Node(i); n != nil && n.Flags&lineage.FlagDynamic != 0 {
			r.Dynamic = true
		}
	}

	if box := sceneElem(sc, lineageBox); box >= 0 && p.Layout() != nil {
		rect := p.Layout().Rects[box]
		p.Click(dag.Point{X: rect.X + 3, Y: rect.Y + 3}, 1)
	}
}

// lineageExpand waits for the CTEs of lineageBox to show.
func lineageExpand(s *ui.Shell, r *lineageResult) {
	r.ExpandedOK = waitMain(loadTimeout, func() bool {
		p := s.Lineage()
		sc, lay := p.Scene(), p.Layout()

		if sc == nil || lay == nil {
			return false
		}

		for _, name := range []string{"daily", "spend", "joined"} {
			if i := sceneElem(sc, name); i < 0 || !lay.Visible(i) {
				return false
			}
		}

		return true
	})

	onMain(func() {
		p := s.Lineage()
		if sc, lay := p.Scene(), p.Layout(); sc != nil && lay != nil {
			for i := range int32(sc.Len()) { //nolint:gosec // G115: at most dag.MaxNodes
				if lay.Visible(i) {
					r.Expanded = append(r.Expanded, sc.Title(i, lineageview.NameDataset))
				}
			}
		}
	})
}

// textPos is the 1-based line and column of the first word after
// prefix in text (ASCII, so UTF-16 columns are byte columns).
func textPos(text, prefix string) [2]int {
	i := strings.Index(text, prefix)
	if i < 0 {
		return [2]int{}
	}

	i += len(prefix)
	line := strings.Count(text[:i], "\n") + 1
	col := i - strings.LastIndex(text[:i], "\n")

	return [2]int{line, col}
}

// lineageClicks clicks daily and the ELSE lane's title bar and records
// where the editor went.
func lineageClicks(s *ui.Shell, r *lineageResult) {
	p := s.Lineage()
	sc, lay := p.Scene(), p.Layout()

	if sc == nil || lay == nil {
		return
	}

	// The ELSE keyword starts the line after the first lane's statement.
	r.DailyWant, r.ElseWant = textPos(lineageScript, "WITH "), textPos(lineageScript, "prod.events;\n")

	if i := sceneElem(sc, "daily"); i >= 0 {
		rect := lay.Rects[i]
		p.Click(dag.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}, 1)
		r.DailyGoTo[0], r.DailyGoTo[1] = s.Editor.LastGoTo()
	}

	if i := sceneElem(sc, "ELSE"); i >= 0 {
		rect := lay.Rects[i]
		p.Click(dag.Point{X: rect.X + rect.W - 4, Y: rect.Y + 4}, 1)
		r.ElseGoTo[0], r.ElseGoTo[1] = s.Editor.LastGoTo()
	}
}

func lineageChecks(rep *Report, r lineageResult) {
	// The compact labels count too: with the job tree unfolded beside the
	// tabs (a script ran before), the tab bar may need them.
	rep.check("lineage-tab-order",
		(slices.Equal(r.Labels, []string{"Results", "JSON", "Chart", "Lineage", "Exec Details", "Exec Graph", "Job info", "History"}) ||
			slices.Equal(r.Labels, []string{"Results", "JSON", "Chart", "Lineage", "Plan", "Graph", "Job", "History"})) && r.TabOnScreen,
		"tabs %q, Lineage selected %v", r.Labels, r.TabOnScreen)

	want := []string{"temp src", "agg #2", "<Result>", "prod.events", "IF is_full", "ELSE", lineageBox}
	missing := slices.DeleteFunc(slices.Clone(want), func(t string) bool { return slices.Contains(r.Titles, t) })
	rep.check("lineage-drawn", r.Err == "" && len(missing) == 0 && r.Dynamic &&
		len(r.Banners) > 0 && r.Banners[0] == "Partial lineage: 1 dynamic statement",
		"missing %q of %q; dynamic badge %v; banners %q; %d applies %s", missing, r.Titles, r.Dynamic, r.Banners, r.Applies, r.Err)
	rep.check("lineage-banners-clear", r.BannersBottom > 0 && r.GraphTop >= r.BannersBottom,
		"with banners %q, the graph starts %.1f pt from the top, the banners end at %.1f", r.Banners, r.GraphTop, r.BannersBottom)
	rep.check("lineage-expand", r.ExpandedOK,
		"after a click on the ▸ of %s, shown %s", lineageBox, strings.Join(r.Expanded, ", "))
	rep.check("lineage-click", r.DailyGoTo == r.DailyWant && r.ElseGoTo == r.ElseWant && r.DailyWant[0] > 0,
		"daily went to %v (want %v), the ELSE lane to %v (want %v)", r.DailyGoTo, r.DailyWant, r.ElseGoTo, r.ElseWant)
	lineageCanvasChecks(rep, r.Canvas)
	lineageSwitchChecks(rep, r.Switch)
}
