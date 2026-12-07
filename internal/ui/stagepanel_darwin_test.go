//go:build darwin

package ui

import (
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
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

	bgAt := func(v int) objc.ID {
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

		return objc.Msg(as, "attribute:atIndex:effectiveRange:", objc.String("NSBackgroundColor"), uint64(i), objc.Nil)
	}

	onMain(t, func() {
		layoutShell(s)
		s.Inspector.setStepNames(false)
		s.Inspector.ShowSections(st.Name, "plan stage", app.StageSections(pl, st))
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		before := bgAt(2)
		h0, _ := s.Inspector.DetailsOutline().BodyHeights()

		s.Inspector.onLink(0, varLink(2))

		marked := bgAt(2)
		h1, _ := s.Inspector.DetailsOutline().BodyHeights()

		s.Inspector.onLink(0, varLink(2))

		if before == objc.Nil || marked == objc.Nil || objc.Send[bool](marked, "isEqual:", before) {
			t.Errorf("the chip's tint did not change in place: before %v, marked %v", before, marked)
		}

		if after := bgAt(2); after == objc.Nil || !objc.Send[bool](after, "isEqual:", before) {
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

	secs := app.StageSections(pl, st) // off the main thread, as showStage does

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
