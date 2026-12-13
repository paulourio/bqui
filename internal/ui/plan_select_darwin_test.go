//go:build darwin

package ui

import (
	"strconv"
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
