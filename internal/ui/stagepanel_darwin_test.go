//go:build darwin

package ui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// stagePlan is a plan of n stages whose step text is sub repeated
// substeps times in one COMPUTE step each.
func stagePlan(n, substeps int, sub func(stage, i int) string) *plan.Plan {
	stages := make([]*bigquery.ExplainQueryStage, n)

	for s := range stages {
		subs := make([]string, substeps)
		for i := range subs {
			subs[i] = sub(s, i)
		}

		stages[s] = &bigquery.ExplainQueryStage{
			Id: int64(s), Name: "S0" + strconv.Itoa(s) + ": Stage", Status: "COMPLETE",
			Steps: []*bigquery.ExplainQueryStep{{Kind: "COMPUTE", Substeps: subs}},
		}
	}

	return plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{QueryPlan: stages}}})
}

func newStageShell(t *testing.T) *Shell {
	t.Helper()

	s := newChartShell(t)
	if s == nil {
		t.FailNow()
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s
}

// TestStageRenderQueue lowers the main-thread limit so every stage
// renders off the main thread, then asks for three stages at once: the
// first renders, the second is dropped while it waits, the third renders
// and shows. The first's late result does not show.
func TestStageRenderQueue(t *testing.T) {
	old := stageSyncBytes
	stageSyncBytes = 0

	t.Cleanup(func() { stageSyncBytes = old })

	s := newStageShell(t)
	pl := stagePlan(3, 4, func(_, i int) string { return "$" + strconv.Itoa(i+1) + " := f($9)" })

	onMain(t, func() {
		for id := range int64(3) {
			s.ShowStage(pl, id)
		}

		if s.Inspector.Current().Name == "S02: Stage" {
			t.Error("the stage showed before its render")
		}
	})

	waitChart(t, "S02 in the inspector", func() bool { return s.Inspector.Current().Name == "S02: Stage" })

	// Let any further result arrive, then check nothing replaced S02.
	time.Sleep(200 * time.Millisecond)

	onMain(t, func() {
		if got := s.Inspector.Current().Name; got != "S02: Stage" {
			t.Errorf("inspector shows %q, want the last stage asked for", got)
		}

		if n := s.Inspector.StageRenders(); n != 2 {
			t.Errorf("%d renders, want 2 (the first and the last)", n)
		}
	})
}

// TestStageChipRestyle clicks a chip: the step text view on screen keeps
// its text and the body cells their count, and the chip gets the
// selected tint in place; a second click restores it.
func TestStageChipRestyle(t *testing.T) {
	pl := stagePlan(1, 3, func(_, i int) string { return "$" + strconv.Itoa(i+10) + " := f($2), $3 := g($2)" })
	st, _ := pl.Stage(0)
	s := newStageShell(t)

	attrAt := func(attr string, v int) objc.ID {
		o := s.Inspector.DetailsOutline()
		item := s.Inspector.StepRowItems()[0]
		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))
		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, false)
		as := objc.Msg(objc.Msg(objc.Msg(cell, "subviews"), "firstObject"), "textStorage")
		i := strings.Index(objc.GoString(objc.Msg(as, "string")), "$"+strconv.Itoa(v))

		if cell == objc.Nil || i < 0 {
			return objc.Nil
		}

		return objc.Msg(as, "attribute:atIndex:effectiveRange:", objc.String(attr), uint64(i), objc.Nil)
	}

	onMain(t, func() {
		layoutShell(s)
		s.Inspector.setStepNames(false)
		s.Inspector.ShowSections(st.Name, "plan stage", app.StageSections(pl, st, nil))
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		before := attrAt("NSBackgroundColor", 2)
		tip2Before := objc.GoString(attrAt("NSToolTip", 2))
		tip3Before := objc.GoString(attrAt("NSToolTip", 3))
		h0, _ := s.Inspector.DetailsOutline().BodyHeights()

		checkLinks := func(phase string) {
			t.Helper()

			for _, v := range []int{2, 3} {
				want := varLink(v)
				if got := objc.GoString(attrAt("NSLink", v)); got != want {
					t.Errorf("%s: $%d link = %q, want %q", phase, v, got, want)
				}
			}

			if tip2 := objc.GoString(attrAt("NSToolTip", 2)); tip2 != tip2Before {
				t.Errorf("%s: $2 tooltip = %q, want %q", phase, tip2, tip2Before)
			}

			if tip3 := objc.GoString(attrAt("NSToolTip", 3)); tip3 != tip3Before {
				t.Errorf("%s: $3 tooltip = %q, want %q", phase, tip3, tip3Before)
			}
		}

		checkLinks("before")

		s.Inspector.onLink(0, varLink(2))
		checkLinks("marked")

		marked := attrAt("NSBackgroundColor", 2)
		h1, _ := s.Inspector.DetailsOutline().BodyHeights()

		s.Inspector.onLink(0, varLink(2))
		checkLinks("cleared")

		if before == objc.Nil || marked == objc.Nil || objc.Send[bool](marked, "isEqual:", before) {
			t.Errorf("the chip's tint did not change in place: before %v, marked %v", before, marked)
		}

		if after := attrAt("NSBackgroundColor", 2); after == objc.Nil || !objc.Send[bool](after, "isEqual:", before) {
			t.Error("a second click did not restore the tint")
		}

		if len(h0) == 0 || len(h0) != len(h1) {
			t.Errorf("body cells %d before, %d after the click", len(h0), len(h1))
		}
	})
}

// TestStagePanelBudgetTiming shows a stage at the step text budget
// (MaxStageBytes, as many variables as MaxStagePieces links) and times
// the main-thread work: showing it, switching Names | $n, and a chip
// click. It reports the times (F2 of the review); it fails only past
// generous limits.
func TestStagePanelBudgetTiming(t *testing.T) {
	// About 4 KiB per substep of "$k := f($k-1), " items.
	sub := func(_, i int) string {
		var b strings.Builder

		for k := 0; b.Len() < 4<<10-24; k++ {
			v := i*300 + k + 2
			b.WriteString("$" + strconv.Itoa(v) + " := f($" + strconv.Itoa(v-1) + "), ")
		}

		return b.String()
	}

	pl := stagePlan(1, plan.MaxStageBytes/(4<<10), sub)
	st, _ := pl.Stage(0)

	if st.TextCut || pl.StepBytes() < plan.MaxStageBytes*9/10 {
		t.Fatalf("stage of %d bytes, cut %v", pl.StepBytes(), st.TextCut)
	}

	secs := app.StageSections(pl, st, nil) // off the main thread, as showStage does

	s := newStageShell(t)

	var show, toVars, toNames, click time.Duration

	onMain(t, func() { layoutShell(s) })

	measure := func(fn func()) time.Duration {
		var d time.Duration

		onMain(t, func() {
			t0 := time.Now()
			fn()
			objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
			objc.Msg(s.Inspector.View, "displayIfNeeded")
			d = time.Since(t0)
		})

		return d
	}

	show = measure(func() { s.Inspector.ShowSections(st.Name, "plan stage", secs) })
	toVars = measure(func() { s.Inspector.setStepNames(false) })
	toNames = measure(func() { s.Inspector.setStepNames(true) })
	click = measure(func() { s.Inspector.onLink(0, varLink(2)) })

	var chips int

	for _, sec := range secs {
		for _, r := range sec.Rows {
			if r.Step != nil {
				for _, l := range r.Step.Names {
					for _, sg := range l {
						if sg.Var != plan.NoVar {
							chips++
						}
					}
				}
			}
		}
	}

	t.Logf("stage at the budget: %d bytes, %d Names chips; main thread: show %v, Names→$n %v, $n→Names %v, chip click %v",
		pl.StepBytes(), chips, show, toVars, toNames, click)

	const limit = 30 * time.Second
	if show > limit || toVars > limit || toNames > limit || click > limit {
		t.Errorf("main thread past %v", limit)
	}
}

// TestStagePanelVisibleOnlyRestyleAndRedraw verifies that a stage with
// many step rows builds, restyles, and reloads only visible/prepared
// rows rather than eagerly materializing offscreen step rows, and
// renders offscreen rows with the updated form and chip selection when
// scrolled into view.
func TestStagePanelVisibleOnlyRestyleAndRedraw(t *testing.T) {
	const stepCount = 120

	steps := make([]*bigquery.ExplainQueryStep, stepCount)
	for i := range steps {
		v := i*6 + 10
		steps[i] = &bigquery.ExplainQueryStep{
			Kind: "COMPUTE",
			Substeps: []string{
				"$" + strconv.Itoa(v) + " := f($2)",
				"$" + strconv.Itoa(v+1) + " := g($2)",
				"$" + strconv.Itoa(v+2) + " := h($2)",
				"$" + strconv.Itoa(v+3) + " := p($2)",
				"$" + strconv.Itoa(v+4) + " := q($2)",
				"$3 := r($2)",
			},
		}
	}

	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{Id: 0, Name: "S00: Many", Status: "COMPLETE", Steps: steps}},
	}}})
	st, _ := pl.Stage(0)
	secs := app.StageSections(pl, st, nil)

	s := newStageShell(t)

	var (
		gotItems, h0Len, h1Len, h2Len int
		rows                          int64
		visibleItems                  int
		collapsed                     bool
		viewBounds                    appkit.Rect
		scrolledText                  string
	)

	onMain(t, func() {
		s.setPaneCollapsed(inspectorItem, false)
		objc.Msg(s.Window, "setFrame:display:", appkit.MakeRect(0, 0, 1200, 520), false)
		layoutShell(s)
		s.Inspector.ShowSections(st.Name, "plan stage", secs)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		o := s.Inspector.DetailsOutline()
		items := s.Inspector.StepRowItems()
		gotItems = len(items)

		// StageSections has 14 metadata/header rows before the first step;
		// scroll the first step rows into view while keeping ~100+ offscreen.
		if len(items) > 2 {
			stepRow := objc.Send[int64](o.View, "rowForItem:", objc.Number(items[2]))
			objc.Msg(o.View, "scrollRowToVisible:", stepRow)
		}

		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(s.Inspector.View, "displayIfNeeded")
		renderView(s.Inspector.View)

		rows = o.Rows()
		visibleItems = len(o.VisibleItems())
		collapsed = s.InspectorCollapsed()
		viewBounds = appkit.ViewBounds(o.View)

		h0, _ := o.BodyHeights()
		h0Len = len(h0)

		if gotItems == 0 || h0Len == 0 {
			return
		}

		// Chip click restyles only visible rows without building offscreen cells.
		s.Inspector.onLink(0, varLink(2))
		h1, _ := o.BodyHeights()
		h1Len = len(h1)

		// Switching Names -> $n reloads only visible rows without materializing all rows.
		s.Inspector.setStepNames(false)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(s.Inspector.View, "displayIfNeeded")
		renderView(s.Inspector.View)
		h2, _ := o.BodyHeights()
		h2Len = len(h2)

		// Scrolling the last step row into view renders it with $n form.
		lastItem := items[len(items)-1]
		row := objc.Send[int64](o.View, "rowForItem:", objc.Number(lastItem))
		col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))
		objc.Msg(o.View, "scrollRowToVisible:", row)
		cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)

		if as := appkit.CellAttributedString(cell); as != objc.Nil {
			scrolledText = objc.GoString(objc.Msg(as, "string"))
		}
	})

	if gotItems != stepCount {
		t.Fatalf("got %d step items, want %d", gotItems, stepCount)
	}

	if h0Len == 0 || h0Len >= stepCount {
		t.Fatalf("expected only visible/prepared body cells (< %d), got %d (rows=%d visibleItems=%d collapsed=%v bounds=%+v)",
			stepCount, h0Len, rows, visibleItems, collapsed, viewBounds)
	}

	if h1Len != h0Len {
		t.Errorf("chip click materialized extra body cells: %d -> %d", h0Len, h1Len)
	}

	if h2Len >= stepCount {
		t.Errorf("Names -> $n materialized all %d step rows (got %d body cells)", stepCount, h2Len)
	}

	if !strings.Contains(scrolledText, "$2") {
		t.Errorf("scrolled offscreen row did not render in $n form: %q", scrolledText)
	}
}
