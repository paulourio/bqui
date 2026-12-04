//go:build darwin

package ui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
	"github.com/paulourio/bqui/internal/lineageview"
	"github.com/paulourio/bqui/internal/plan"
)

// lineageTestSQL is two statements, the second with two CTEs; daily is
// at line 2, column 6.
var lineageTestSQL = []string{
	"CREATE TEMP TABLE a AS SELECT id FROM p.d.t;",
	"WITH daily AS (SELECT id FROM a), spend AS (SELECT id FROM daily) SELECT id FROM spend;",
}

// applyLineage builds stmts and applies the result to s's tab, as the
// tables fetch does, without bqpls.
func applyLineage(t *testing.T, s *Shell, parts []string) {
	t.Helper()

	stmts := make([]lsp.StatementInfo, len(parts))
	for i, p := range parts {
		stmts[i] = lsp.StatementInfo{Range: lsp.Range{Start: lsp.Position{Line: i}}, Text: p}
	}

	var res *lineageview.Result

	onMain(t, func() { s.lineage.publish() })

	res = s.lineage.pipe.Run(context.Background(), stmts)
	if res == nil || res.Err != nil {
		t.Fatalf("no lineage result: %+v", res)
	}

	onMain(t, func() { s.lineage.apply(res) })
}

func lineageElem(t *testing.T, sc *lineageview.Scene, title string) int32 {
	t.Helper()

	for i := range int32(sc.Len()) {
		if sc.Title(i, lineageview.NameFull) == title {
			return i
		}
	}

	t.Fatalf("no element %q", title)

	return -1
}

// A click on a CTE moves the editor to its name; a double click on a box
// expands it; the Layout menu flips the direction and saves it.
func TestLineageTabClicks(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })

	if !s.lineage.visible() {
		t.Fatal("the Lineage tab is not visible")
	}

	applyLineage(t, s, lineageTestSQL)

	var box int32

	onMain(t, func() {
		p := s.Lineage()
		if p.Scene() == nil || p.Layout() == nil {
			t.Fatal("nothing drawn")
		}

		box = lineageElem(t, p.Scene(), "2 · SELECT")
		r := p.Layout().Rects[box]
		p.Click(dag.Point{X: r.X + r.W - 2, Y: r.Y + 2}, 2)
	})

	waitMain(t, "the box to expand", func() bool {
		p := s.Lineage()

		return p.Layout() != nil && p.Layout().Visible(lineageElem(t, p.Scene(), "daily"))
	})

	onMain(t, func() {
		p := s.Lineage()
		r := p.Layout().Rects[lineageElem(t, p.Scene(), "daily")]
		p.Click(dag.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, 1)

		if l, c := s.Editor.LastGoTo(); l != 2 || c != 6 {
			t.Errorf("a click on daily went to %d:%d, want 2:6", l, c)
		}

		// The canvas menu: its Layout submenu flips the direction.
		items := p.Menu(appkit.Point{X: -50, Y: -50})

		var titles []string
		for _, it := range items {
			titles = append(titles, it.Title)
		}

		if !slices.Contains(titles, "Expand All") || !slices.Contains(titles, "Zoom to Fit") {
			t.Fatalf("canvas menu %q", titles)
		}

		for _, it := range items {
			if it.Submenu != nil && it.Title == "Layout" {
				it.Submenu.Items[0].Run() // Left to Right: the default is top to bottom
			}
		}

		if s.LineageDir() != dag.LeftToRight || s.layout.UI().LineageLayout != lineageview.DirLeftToRight {
			t.Errorf("direction %v, saved %q", s.LineageDir(), s.layout.UI().LineageLayout)
		}

		// A table node's menu.
		node := p.Menu(appkit.Point{X: p.Layout().Rects[lineageElem(t, p.Scene(), "p.d.t")].X + 2, Y: p.Layout().Rects[lineageElem(t, p.Scene(), "p.d.t")].Y + 2})

		var nodeTitles []string
		for _, it := range node {
			nodeTitles = append(nodeTitles, it.Title)
		}

		if strings.Join(nodeTitles, ",") != "Copy Name,Preview,Go to Source" {
			t.Errorf("table menu %q", nodeTitles)
		}
	})

	waitMain(t, "the left-to-right layout", func() bool {
		l := s.Lineage().Layout()

		return l != nil && l.Dir == dag.LeftToRight
	})
}

// A script variable draws as a capsule node whose menu offers Copy Name
// (its name) and Go to Source, never Preview, and whose outgoing edge
// draws.
func TestLineageVariableNode(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })
	applyLineage(t, s, []string{
		"DECLARE keys ARRAY<STRING> DEFAULT (SELECT ARRAY_AGG(cd) FROM p.d.src);",
		"SELECT cd FROM p.d.big WHERE cd IN UNNEST(keys);",
	})

	onMain(t, func() {
		p := s.Lineage()
		if p.Scene() == nil || p.Layout() == nil {
			t.Fatal("nothing drawn")
		}

		v := lineageElem(t, p.Scene(), "keys")
		if n := p.Scene().Node(v); n == nil || n.Kind != lineage.KindVar {
			t.Fatalf("keys is %+v, want a variable", n)
		}

		r := p.Layout().Rects[v]

		var titles []string
		for _, it := range p.Menu(appkit.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}) {
			titles = append(titles, it.Title)
		}

		if strings.Join(titles, ",") != "Copy Name,Go to Source" {
			t.Errorf("variable menu %q", titles)
		}

		// Drawing the whole canvas paints the capsule and its dashed edge.
		p.Draw(appkit.Rect{Size: appkit.Size{Width: p.Layout().Width, Height: p.Layout().Height}})
	})
}

// Hiding the tab after a frame was drawn releases every scene reference,
// the CTE counts the drawing caches included.
func TestLineageHiddenReleases(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })
	applyLineage(t, s, lineageTestSQL)

	onMain(t, func() {
		p := s.Lineage()
		p.Draw(appkit.Rect{Size: appkit.Size{Width: p.Layout().Width, Height: p.Layout().Height}})
		p.drawOverview(plan.NewMinimap(p.Layout().Width, p.Layout().Height, 100, 100, 2))

		if p.cteScene == nil {
			t.Fatal("drawing cached no CTE counts: the check below would prove nothing")
		}

		s.SelectTab(TabResults)

		if s.LineageRetained() {
			t.Error("the hidden tab still holds a scene, a layout or a buffer")
		}
	})
}

// A banner click moves the editor, but not while the graph is stale.
func TestLineageStaleBannerClick(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })
	applyLineage(t, s, append(slices.Clone(lineageTestSQL), "EXECUTE IMMEDIATE sql_var;"))

	onMain(t, func() {
		p := s.Lineage()

		i := slices.IndexFunc(p.list, func(b lineageview.Banner) bool { return b.Pos != nil })
		if i < 0 {
			t.Fatalf("no banner with a position: %q", p.Banners())
		}

		p.bannerClicked(i)

		if l, _ := s.Editor.LastGoTo(); l != 3 {
			t.Fatalf("a banner click went to line %d, want the dynamic statement's 3", l)
		}

		s.Editor.GoTo(1, 1)
		p.chrome(lineageview.Shown{Scene: p.Scene(), Stale: true, Since: time.Now()})
		p.list = append(p.list, lineageview.Banner{Text: "dynamic", Pos: &lineage.Pos{Line: 3, Column: 1}})
		p.bannerClicked(len(p.list) - 1)

		if l, _ := s.Editor.LastGoTo(); l != 1 {
			t.Errorf("a banner click on a stale graph moved the editor to line %d", l)
		}
	})
}

// A stale graph ignores clicks that would go to the source.
func TestLineageStaleClick(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() { s.ShowBottomTab(TabLineage) })
	applyLineage(t, s, lineageTestSQL)

	onMain(t, func() {
		p := s.Lineage()
		p.chrome(lineageview.Shown{Scene: p.Scene(), Stale: true, Since: time.Now()})

		before, _ := s.Editor.LastGoTo()
		r := p.Layout().Rects[lineageElem(t, p.Scene(), "p.d.t")]
		p.Click(dag.Point{X: r.X + 2, Y: r.Y + 2}, 1)

		if after, _ := s.Editor.LastGoTo(); after != before || p.Alpha() > 0.5 {
			t.Errorf("stale click moved the editor to line %d (was %d); alpha %v", after, before, p.Alpha())
		}
	})
}
