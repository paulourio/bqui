//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// tipStage is a stage that reads a DATE column and compares it with its
// day number (20123 is 2025-02-04).
func tipStage() (*plan.Plan, plan.Stage) {
	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{
			Id: 0, Name: "S00: Input", Status: "COMPLETE",
			Steps: []*bigquery.ExplainQueryStep{
				{Kind: "READ", Substeps: []string{"$1:event_date", "FROM shop.sales.events", "WHERE equal($1, 20123)"}},
				{Kind: "WRITE", Substeps: []string{"$1", "TO __stage00_output"}},
			},
		}},
	}}})
	st, _ := pl.Stage(0)

	return pl, st
}

func tipTypes(table, column string) string {
	if table == "shop.sales.events" && column == "event_date" {
		return "DATE"
	}

	return ""
}

// stepTips reads the first step row's text and the tooltips at each
// substring of at (main thread).
func stepTips(s *Shell, at ...string) (string, []string) {
	o := s.Inspector.DetailsOutline()
	item := s.Inspector.StepRowItems()[0]
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String("value"))
	cell := objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, false)

	if cell == objc.Nil {
		return "", nil
	}

	as := objc.Msg(objc.Msg(objc.Msg(cell, "subviews"), "firstObject"), "textStorage")
	text := objc.GoString(objc.Msg(as, "string"))
	tips := make([]string, len(at))

	for i, sub := range at {
		if j := strings.Index(text, sub); j >= 0 {
			tips[i] = objc.GoString(objc.Msg(as, "attribute:atIndex:effectiveRange:", objc.String("NSToolTip"), uint64(j), objc.Nil))
		}
	}

	return text, tips
}

func TestStageLiteralTooltip(t *testing.T) {
	pl, st := tipStage()
	s := newStageShell(t)

	onMain(t, func() {
		layoutShell(s)
		s.Inspector.setStepNames(false)
		s.Inspector.ShowSections(st.Name, "plan stage", app.StageSections(pl, st, tipTypes))
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		// $n form: the number, its neighbours and the chip.
		// The only ")" is the one right after the number.
		text, tips := stepTips(s, "20123", ", 2", ")", "$1:")
		if !strings.HasSuffix(text, "equal($1, 20123)") {
			t.Fatalf("step text %q", text)
		}

		if tips[0] != "DATE 2025-02-04" || tips[1] != "" || tips[2] != "" || tips[3] == "" {
			t.Errorf("$n tooltips: number %q, comma %q, parenthesis %q, chip %q", tips[0], tips[1], tips[2], tips[3])
		}

		s.Inspector.setStepNames(true)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		text, tips = stepTips(s, "20123", "event_date")
		if !strings.Contains(text, "20123") || tips[0] != "DATE 2025-02-04" || tips[1] == "" {
			t.Errorf("Names form %q: number %q, chip %q", text, tips[0], tips[1])
		}
	})
}

func TestStageTypesRefresh(t *testing.T) {
	pl, st := tipStage()
	s := newStageShell(t)

	onMain(t, func() {
		layoutShell(s)
		s.Inspector.setStepNames(false)
		s.Inspector.ShowSections(st.Name, "plan stage", app.StageSections(pl, st, nil))
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		if _, tips := stepTips(s, "20123"); tips[0] != "" {
			t.Fatalf("tooltip %q without types", tips[0])
		}

		s.Inspector.onLink(0, varLink(1))

		gen, sel := s.Inspector.gen, s.Inspector.SelectedVar()
		h0, _ := s.Inspector.DetailsOutline().BodyHeights()

		s.Inspector.applyStageTypes(app.StageSections(pl, st, tipTypes))
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

		if _, tips := stepTips(s, "20123"); tips[0] != "DATE 2025-02-04" {
			t.Errorf("tooltip after the types arrived %q", tips[0])
		}

		h1, _ := s.Inspector.DetailsOutline().BodyHeights()

		// BodyHeights lists the body cells in no fixed order.
		slices.Sort(h0)
		slices.Sort(h1)

		if s.Inspector.gen != gen || s.Inspector.SelectedVar() != sel || sel != 1 || !slices.Equal(h0, h1) {
			t.Errorf("gen %d→%d, marked %d→%d, heights %v→%v", gen, s.Inspector.gen, sel, s.Inspector.SelectedVar(), h0, h1)
		}

		// Sections whose steps do not match change nothing.
		other := stagePlan(1, 1, func(_, _ int) string { return "$2 := f($1)" })
		ost, _ := other.Stage(0)
		extra := append(app.StageSections(other, ost, nil), app.StageSections(pl, st, nil)...)

		if s.Inspector.detailsSrc.replaceSteps(extra) {
			t.Error("replaceSteps took sections with more steps")
		}

		if _, tips := stepTips(s, "20123"); tips[0] != "DATE 2025-02-04" {
			t.Errorf("a refused replace changed the tooltip to %q", tips[0])
		}
	})
}
