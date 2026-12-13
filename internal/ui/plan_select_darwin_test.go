//go:build darwin

package ui

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// multiStepPlan builds a two-stage plan: S00 has s0Steps COMPUTE steps (with
// variable $2 so chip state can be checked) and S01 has s1Steps steps.
func multiStepPlan(s0Steps, s1Steps int) *plan.Plan {
	makeSteps := func(n int) []*bigquery.ExplainQueryStep {
		out := make([]*bigquery.ExplainQueryStep, n)
		for i := range out {
			out[i] = &bigquery.ExplainQueryStep{
				Kind: "COMPUTE",
				Substeps: []string{
					"$" + strconv.Itoa(i+10) + " := f($2)",
					"$" + strconv.Itoa(i+200) + " := g($" + strconv.Itoa(i+10) + ")",
				},
			}
		}

		return out
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{
			{Id: 0, Name: "S00: Input", Status: "COMPLETE", Steps: makeSteps(s0Steps)},
			{Id: 1, Name: "S01: Output", Status: "COMPLETE", InputStages: []int64{0}, Steps: makeSteps(s1Steps)},
		},
	}}})
}

// rowVisibleInOutline reports whether item's row intersects the outline's
// visible rect (after layout).
func rowVisibleInOutline(o *appkit.Outline, item uint64) bool {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	if row < 0 {
		return false
	}

	rr := objc.Send[appkit.Rect](o.View, "rectOfRow:", row)
	vr := objc.Send[appkit.Rect](o.View, "visibleRect")

	return rr.Size.Height > 0 && vr.Size.Height > 0 &&
		rr.Origin.Y+rr.Size.Height > vr.Origin.Y &&
		rr.Origin.Y < vr.Origin.Y+vr.Size.Height
}

// TestPlanStepSelectRevealsAndHighlights checks that selecting a child step
// node in the Plan table reveals a collapsed inspector, shows the parent stage,
// scrolls to and highlights the matching step row with persistent selection,
// updates in place when picking another step of the same stage, expands a
// collapsed Steps section, clears the highlight when selecting the stage row,
// switches stages when picking a child of another stage, and re-reveals on
// re-click.
func TestPlanStepSelectRevealsAndHighlights(t *testing.T) {
	pl := multiStepPlan(12, 3)
	s := newStageShell(t)

	onMain(t, func() {
		objc.Msg(s.Window, "setFrame:display:", appkit.MakeRect(0, 0, 1200, 480), false)
		s.SelectTab(TabPlan)
		s.Plan.SetPlan(pl)
		s.setPaneCollapsed(inspectorItem, true)
		layoutShell(s)

		s.Plan.Outline.Expand(stageItem(0), false)
		s.Plan.Outline.Focus()
		s.Plan.Outline.Select(stepItem(0, 9))
	})

	waitChart(t, "S00 in inspector after clicking child step 9", func() bool {
		return !s.InspectorCollapsed() && s.Inspector.Current().Name == "S00: Input"
	})
	settle(t)

	var genAfterFirst uint64

	onMain(t, func() {
		layoutContent(s)
		o := s.Inspector.DetailsOutline()
		items := s.Inspector.StepRowItems()

		if len(items) != 12 {
			t.Fatalf("got %d step rows in inspector, want 12", len(items))
		}

		if got := s.Inspector.Segment(); got != segDetails {
			t.Errorf("inspector segment = %d, want Details (%d)", got, segDetails)
		}

		wantItem := items[9]
		if got := o.Selected(); got != wantItem {
			t.Errorf("inspector selected item = %d, want step 9 (%d)", got, wantItem)
		}

		if !rowVisibleInOutline(o, wantItem) {
			t.Error("selected step 9 row is not scrolled into the inspector's visible rect")
		}

		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(wantItem))
		rv := objc.Msg(o.View, "rowViewAtRow:makeIfNecessary:", row, false)
		if rv == objc.Nil {
			t.Fatal("step 9 row view is nil")
		}

		if cls := objc.GoString(objc.Msg(rv, "className")); cls != "BQUISelectionRowView" {
			t.Errorf("details row view class = %q, want BQUISelectionRowView for persistent highlight", cls)
		}

		genAfterFirst = s.Inspector.Generation()

		// Mark variable $2, then pick another step of the same stage: the
		// inspector should move the highlight in place without reloading.
		s.Inspector.onLink(0, varLink(2))
		s.Plan.Outline.Select(stepItem(0, 2))
	})

	settle(t)

	onMain(t, func() {
		layoutContent(s)
		o := s.Inspector.DetailsOutline()
		items := s.Inspector.StepRowItems()

		if got := s.Inspector.Generation(); got != genAfterFirst {
			t.Errorf("picking another step of the same stage bumped generation %d -> %d", genAfterFirst, got)
		}

		if got := s.Inspector.SelectedVar(); got != 2 {
			t.Errorf("selected variable = %d, want 2 (preserved across same-stage step picks)", got)
		}

		if got := o.Selected(); got != items[2] {
			t.Errorf("inspector selected item = %d, want step 2 (%d)", got, items[2])
		}

		if !rowVisibleInOutline(o, items[2]) {
			t.Error("selected step 2 row is not visible after same-stage pick")
		}

		// Collapsing the Steps section in the inspector and picking step 5 in
		// the Plan table must re-expand Steps and select step 5.
		sec, _, ok := s.Inspector.detailsSrc.stepItem(5)
		if !ok {
			t.Fatal("stepItem(5) not found")
		}

		o.Collapse(sec, false)
		s.Plan.Outline.Select(stepItem(0, 5))
	})

	settle(t)

	onMain(t, func() {
		layoutContent(s)
		o := s.Inspector.DetailsOutline()
		items := s.Inspector.StepRowItems()

		if got := o.Selected(); got != items[5] {
			t.Errorf("after collapsing Steps and picking step 5: selected = %d, want %d", got, items[5])
		}

		// Picking the parent stage row clears the step highlight.
		s.Plan.Outline.Select(stageItem(0))
	})

	settle(t)

	onMain(t, func() {
		if got := s.Inspector.DetailsOutline().Selected(); got != 0 {
			t.Errorf("picking parent stage row left inspector item %d selected, want 0", got)
		}

		// Expanding S01 and picking child step 1 switches the inspector to S01
		// and highlights its step 1.
		s.Plan.Outline.Expand(stageItem(1), false)
		s.Plan.Outline.Select(stepItem(1, 1))
	})

	waitChart(t, "S01 in inspector after clicking child step 1", func() bool {
		return s.Inspector.Current().Name == "S01: Output"
	})
	settle(t)

	onMain(t, func() {
		items := s.Inspector.StepRowItems()
		if len(items) != 3 {
			t.Fatalf("S01 step rows = %d, want 3", len(items))
		}

		if got := s.Inspector.DetailsOutline().Selected(); got != items[1] {
			t.Errorf("S01 selected item = %d, want step 1 (%d)", got, items[1])
		}

		// Leaving the stage (e.g. inspecting another object and collapsing the
		// inspector) then re-clicking the already-selected Plan step row must
		// re-reveal the inspector, show S01 again, and re-highlight step 1.
		s.Inspector.Show(app.ObjectInfo{Kind: app.KindProject, Project: "p", Name: "p"})
		s.setPaneCollapsed(inspectorItem, true)
		s.Plan.selectItem(stepItem(1, 1))
	})

	waitChart(t, "S01 back in inspector after re-click", func() bool {
		return !s.InspectorCollapsed() && s.Inspector.Current().Name == "S01: Output"
	})
	settle(t)

	onMain(t, func() {
		items := s.Inspector.StepRowItems()
		if got := s.Inspector.DetailsOutline().Selected(); got != items[1] {
			t.Errorf("after re-click: selected item = %d, want step 1 (%d)", got, items[1])
		}
	})
}

// TestPlanStepSelectAsyncRender checks that picking a child step of a large
// plan (rendered off the main thread) focuses and highlights that step once
// the render lands.
func TestPlanStepSelectAsyncRender(t *testing.T) {
	old := stageSyncBytes
	stageSyncBytes = 0

	t.Cleanup(func() { stageSyncBytes = old })

	pl := multiStepPlan(4, 3)
	s := newStageShell(t)

	onMain(t, func() {
		objc.Msg(s.Window, "setFrame:display:", appkit.MakeRect(0, 0, 1200, 480), false)
		s.SelectTab(TabPlan)
		s.Plan.SetPlan(pl)
		s.setPaneCollapsed(inspectorItem, true)
		layoutShell(s)

		s.Plan.Outline.Expand(stageItem(1), false)
		s.Plan.Outline.Select(stepItem(1, 2))
	})

	waitChart(t, "S01 rendered off-thread", func() bool {
		return s.Inspector.Current().Name == "S01: Output"
	})
	settle(t)

	onMain(t, func() {
		if s.InspectorCollapsed() {
			t.Error("inspector stayed collapsed on async step select")
		}

		items := s.Inspector.StepRowItems()
		if len(items) != 3 {
			t.Fatalf("S01 step rows = %d, want 3", len(items))
		}

		if got := s.Inspector.DetailsOutline().Selected(); got != items[2] {
			t.Errorf("async step select: inspector selected = %d, want step 2 (%d)", got, items[2])
		}
	})
}

// TestDecodePlanItemBounds checks stage and step handle round-trips and
// invalid handles (negative controls).
func TestDecodePlanItemBounds(t *testing.T) {
	if id, step, ok := decodePlanItem(0); ok || id != 0 || step != -1 {
		t.Errorf("decodePlanItem(0) = (%d, %d, %v), want (0, -1, false)", id, step, ok)
	}

	if id, step, ok := decodePlanItem(stepBase + 3); ok || id != 0 || step != -1 {
		t.Errorf("decodePlanItem(stepBase+3) = (%d, %d, %v), want (0, -1, false)", id, step, ok)
	}

	if id, step, ok := decodePlanItem(stageItem(7)); !ok || id != 7 || step != -1 {
		t.Errorf("decodePlanItem(stageItem(7)) = (%d, %d, %v), want (7, -1, true)", id, step, ok)
	}

	if id, step, ok := decodePlanItem(stepItem(7, 255)); !ok || id != 7 || step != 255 {
		t.Errorf("decodePlanItem(stepItem(7, 255)) = (%d, %d, %v), want (7, 255, true)", id, step, ok)
	}

	// Out-of-range step index or unknown stage must not invoke onStage.
	called := false
	p := &PlanPane{
		plan:    multiStepPlan(2, 1),
		onStage: func(*plan.Plan, int64, int) { called = true },
	}
	p.selectItem(0)
	p.selectItem(stageItem(99))
	p.selectItem(stepItem(0, 2))
	p.selectItem(stepItem(99, 0))

	if called {
		t.Error("selectItem invoked onStage for invalid/out-of-range handle")
	}
}

func menuItemByTitle(items []appkit.MenuItem, title string) (appkit.MenuItem, bool) {
	for _, it := range items {
		if it.Title == title {
			return it, true
		}
	}

	return appkit.MenuItem{}, false
}

// TestPlanContextMenuAndCopy checks right-click copy menus and Cmd-C copy text
// on Plan stage and child step rows (including big-plan gating of Names), on
// Execution Graph stage nodes vs background, and on Inspector step rows.
func TestPlanContextMenuAndCopy(t *testing.T) {
	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{
			{
				Id: 0, Name: "S00: Input", Status: "COMPLETE",
				Steps: []*bigquery.ExplainQueryStep{
					{Kind: "READ", Substeps: []string{"$1:user_id, $2:day", "FROM demo.analytics.events"}},
					{Kind: "COMPUTE", Substeps: []string{"$3 := CAST($2 AS STRING)"}},
				},
			},
			{
				Id: 1, Name: "S01: Output", Status: "COMPLETE", InputStages: []int64{0},
				Steps: []*bigquery.ExplainQueryStep{
					{Kind: "LIMIT", Substeps: []string{"100"}},
				},
			},
		},
	}}})

	st0, _ := pl.Stage(0)
	wantStageRaw := app.FormatStageSteps(st0)
	wantStepRaw := app.FormatPlanStep(st0.Steps[1])

	s := newStageShell(t)

	onMain(t, func() {
		s.SelectTab(TabPlan)
		s.Plan.SetPlan(pl)
		s.Graph.SetPlan(pl)
		layoutShell(s)

		// Blank area has no menu.
		if got := s.Plan.Menu(0); len(got) != 0 {
			t.Errorf("Plan.Menu(0) = %d items, want 0", len(got))
		}

		// Stage row menu: Copy Stage Steps (raw + Names) and Copy Stage Name.
		stageMenu := s.Plan.Menu(stageItem(0))

		it, ok := menuItemByTitle(stageMenu, "Copy Stage Steps")
		if !ok || it.Run == nil {
			t.Fatalf("stage menu missing Copy Stage Steps: %+v", stageMenu)
		}

		it.Run()
		if got := appkit.PasteboardString(); got != wantStageRaw {
			t.Errorf("Copy Stage Steps pasted %q, want %q", got, wantStageRaw)
		}

		itNamed, ok := menuItemByTitle(stageMenu, "Copy Stage Steps (Names)")
		if !ok || itNamed.Run == nil {
			t.Fatalf("stage menu missing Copy Stage Steps (Names): %+v", stageMenu)
		}

		itNamed.Run()
		if got := appkit.PasteboardString(); !strings.Contains(got, "CAST(day AS STRING)") {
			t.Errorf("Copy Stage Steps (Names) pasted %q, want resolved day column", got)
		}

		itName, ok := menuItemByTitle(stageMenu, "Copy Stage Name")
		if !ok || itName.Run == nil {
			t.Fatalf("stage menu missing Copy Stage Name: %+v", stageMenu)
		}

		itName.Run()
		if got := appkit.PasteboardString(); got != "S00: Input" {
			t.Errorf("Copy Stage Name pasted %q, want S00: Input", got)
		}

		// Step child row menu: Copy Step (raw + Names) and Copy Stage Steps.
		stepMenu := s.Plan.Menu(stepItem(0, 1))

		itStep, ok := menuItemByTitle(stepMenu, "Copy Step")
		if !ok || itStep.Run == nil {
			t.Fatalf("step menu missing Copy Step: %+v", stepMenu)
		}

		itStep.Run()
		if got := appkit.PasteboardString(); got != wantStepRaw {
			t.Errorf("Copy Step pasted %q, want %q", got, wantStepRaw)
		}

		itStepNamed, ok := menuItemByTitle(stepMenu, "Copy Step (Names)")
		if !ok || itStepNamed.Run == nil {
			t.Fatalf("step menu missing Copy Step (Names): %+v", stepMenu)
		}

		itStepNamed.Run()
		if got := appkit.PasteboardString(); got != "COMPUTE\nCAST(day AS STRING)" {
			t.Errorf("Copy Step (Names) pasted %q, want COMPUTE with resolved day", got)
		}

		if _, found := menuItemByTitle(stepMenu, "Copy Stage Steps"); !found {
			t.Errorf("multi-step child menu missing Copy Stage Steps: %+v", stepMenu)
		}

		// A step without $n variables does not offer a duplicate (Names) item.
		if _, found := menuItemByTitle(s.Plan.Menu(stepItem(1, 0)), "Copy Step (Names)"); found {
			t.Error("LIMIT step without variables should not offer Copy Step (Names)")
		}

		// Cmd-C copyText matches raw step / stage steps.
		if got := s.Plan.copyText(stageItem(0)); got != wantStageRaw {
			t.Errorf("copyText(stage 0) = %q, want %q", got, wantStageRaw)
		}

		if got := s.Plan.copyText(stepItem(0, 1)); got != wantStepRaw {
			t.Errorf("copyText(stage 0, step 1) = %q, want %q", got, wantStepRaw)
		}

		// Big plan: Names variant is omitted to avoid resolving on the main thread.
		s.Plan.big = true
		if _, found := menuItemByTitle(s.Plan.Menu(stepItem(0, 1)), "Copy Step (Names)"); found {
			t.Error("big plan should not build Copy Step (Names) on the main thread")
		}

		s.Plan.big = false

		// Execution Graph: background offers only Copy Image; stage node adds
		// Copy Stage Steps and Copy Stage Name before Copy Image.
		bgMenu := s.Graph.Menu(appkit.Point{X: 5, Y: 5})
		if len(bgMenu) != 1 || bgMenu[0].Title != graphCopyTitle {
			t.Errorf("Graph background menu = %+v, want only %q", bgMenu, graphCopyTitle)
		}

		n := s.Graph.Layout().Nodes[0]
		nodeMenu := s.Graph.Menu(appkit.Point{X: n.X + 4, Y: n.Y + 4})

		var titles []string
		for _, m := range nodeMenu {
			if m.Title != "" {
				titles = append(titles, m.Title)
			}
		}

		if !slices.Equal(titles, []string{"Copy Stage Steps", "Copy Stage Name", graphCopyTitle}) {
			t.Errorf("Graph stage node menu titles = %q, want [Copy Stage Steps, Copy Stage Name, %s]", titles, graphCopyTitle)
		}

		nodeMenu[0].Run()
		if got := appkit.PasteboardString(); got != wantStageRaw {
			t.Errorf("Graph Copy Stage Steps pasted %q, want %q", got, wantStageRaw)
		}

		// Inspector stage step row context menu offers Copy Step and Copy Step (Names).
		s.ShowStageStep(pl, 0, 1)
		inspItems := s.Inspector.StepRowItems()
		inspMenu := s.Inspector.detailsMenu(inspItems[1])

		itInsp, ok := menuItemByTitle(inspMenu, "Copy Step")
		if !ok || itInsp.Run == nil {
			t.Fatalf("inspector step menu missing Copy Step: %+v", inspMenu)
		}

		itInsp.Run()
		if got := appkit.PasteboardString(); got != wantStepRaw {
			t.Errorf("Inspector Copy Step pasted %q, want %q", got, wantStepRaw)
		}

		itInspNamed, ok := menuItemByTitle(inspMenu, "Copy Step (Names)")
		if !ok || itInspNamed.Run == nil {
			t.Fatalf("inspector step menu missing Copy Step (Names): %+v", inspMenu)
		}

		itInspNamed.Run()
		if got := appkit.PasteboardString(); got != "COMPUTE\nCAST(day AS STRING)" {
			t.Errorf("Inspector Copy Step (Names) pasted %q", got)
		}
	})
}
