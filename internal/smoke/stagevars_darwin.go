//go:build darwin

package smoke

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/ui"
)

// stageVarsResult is what the stage panel showed for the fake plan
// (internal/app/fixtures/plan.job.json).
type stageVarsResult struct {
	Err string
	// Revealed: selecting a stage with the inspector collapsed showed it.
	Revealed bool
	// Steps is S09's step rows; KeyTip the AGGREGATE key's tooltip.
	Steps  int
	KeyTip string
	// Tips are the tooltips over a chip: S09 $302, S02 $20, S0D $420.
	Tip302, Tip20, Tip420 string
	// Marked: after a click on $302, every $302 chip has one background
	// that no $1 chip has; Cleared: a second click removes the mark.
	Marked, Cleared bool
	MarkNote        string
	// VarsText and NamesText are S09's second JOIN in each form.
	VarsText, NamesText string
	Saved               string // UIState.PlanSteps after choosing $n
	Shot                string
}

func stageVarsFlow(s *ui.Shell, dir string) stageVarsResult {
	var r stageVarsResult

	onMain(func() {
		s.SelectTab(ui.TabGraph)
		layoutWindow(s.Window)

		if s.Graph.Plan() == nil {
			r.Err = "no plan in the graph"
		}
	})

	if r.Err != "" {
		return r
	}

	// Reveal: collapse the inspector, then pick a stage.
	onMain(func() {
		if !s.InspectorCollapsed() {
			objc.Msg(s.Split, "toggleInspector:", objc.Nil)
		}
	})
	time.Sleep(settleDelay)
	onMain(func() { s.Graph.SelectStage(9) })
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Inspector.Current().Name, "S09") })
	time.Sleep(settleDelay)
	onMain(func() {
		r.Revealed = !s.InspectorCollapsed()
		layoutWindow(s.Window)
		items := s.Inspector.StepRowItems()
		r.Steps = len(items)

		for _, item := range items {
			if s.Inspector.StepRow(item).Key == app.StepKey("AGGREGATE") {
				r.KeyTip = keyCellTip(s.Inspector.DetailsOutline(), item)
			}
		}

		r.Tip302 = chipTip(s, 302)
	})

	onMain(func() { s.Graph.SelectStage(2) })
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Inspector.Current().Name, "S02") })
	onMain(func() { r.Tip20 = chipTip(s, 20) })

	onMain(func() { s.Graph.SelectStage(13) })
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Inspector.Current().Name, "S0D") })
	onMain(func() { r.Tip420 = chipTip(s, 420) })

	onMain(func() { s.Graph.SelectStage(9) })
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Inspector.Current().Name, "S09") })
	stageVarsMark(s, &r)
	stageVarsForms(s, &r)

	onMain(func() {
		layoutWindow(s.Window)

		r.Shot = "pane-stage-panel.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		s.SelectTab(ui.TabResults)
	})

	return r
}

// stageVarsMark clicks $302's chip in S09's second JOIN twice.
func stageVarsMark(s *ui.Shell, r *stageVarsResult) {
	join := uint64(0)

	onMain(func() {
		items := s.Inspector.StepRowItems()
		if len(items) > 7 {
			join = items[7]
			s.Inspector.ClickVar(join, 302)
		}
	})

	if join == 0 {
		r.MarkNote = "no JOIN row"

		return
	}

	waitMain(loadTimeout, func() bool { return s.Inspector.SelectedVar() == 302 })
	onMain(func() {
		layoutWindow(s.Window)
		r.Marked, r.MarkNote = chipMarks(s, 302, 1)
		s.Inspector.ClickVar(join, 302)
	})
	waitMain(loadTimeout, func() bool { return s.Inspector.SelectedVar() == plan.NoVar })
	onMain(func() { r.Cleared = s.Inspector.SelectedVar() == plan.NoVar })
}

// stageVarsForms switches to $n through the control and back.
func stageVarsForms(s *ui.Shell, r *stageVarsResult) {
	pick := func(i int) {
		onMain(func() {
			c := s.Inspector.StepModeControl().View
			objc.Msg(c, "setSelectedSegment:", int64(i))
			objc.Msg(c, "sendAction:to:", objc.Msg(c, "action"), objc.Msg(c, "target"))
		})
		time.Sleep(settleDelay)
	}

	joinText := func() string {
		items := s.Inspector.StepRowItems()
		if len(items) <= 7 {
			return ""
		}

		return bodyText(s.Inspector.DetailsOutline(), items[7])
	}

	pick(1)
	onMain(func() {
		r.VarsText = joinText()
		r.Saved = s.SavedPlanSteps()
	})
	pick(0)
	onMain(func() { r.NamesText = joinText() })
}

// valueCell is item's value cell in o, made if needed.
func valueCell(o *appkit.Outline, item uint64, column string) objc.ID {
	row := objc.Send[int64](o.View, "rowForItem:", objc.Number(item))
	col := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(column))

	if row < 0 || col < 0 {
		return objc.Nil
	}

	objc.Msg(o.View, "scrollRowToVisible:", row)

	return objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", col, row, true)
}

func keyCellTip(o *appkit.Outline, item uint64) string {
	cell := valueCell(o, item, "key")
	if cell == objc.Nil {
		return ""
	}

	return objc.GoString(objc.Msg(cell, "toolTip"))
}

func bodyText(o *appkit.Outline, item uint64) string {
	as := appkit.CellAttributedString(valueCell(o, item, "value"))
	if as == objc.Nil {
		return ""
	}

	return objc.GoString(objc.Msg(as, "string"))
}

// chipRanges calls fn for each run of each step row's text with its
// link and background, until fn returns false.
func chipRanges(s *ui.Shell, fn func(link string, bg, tip objc.ID) bool) {
	o := s.Inspector.DetailsOutline()
	linkKey, bgKey, tipKey := objc.String("NSLink"), objc.String("NSBackgroundColor"), objc.String("NSToolTip")

	for _, item := range s.Inspector.StepRowItems() {
		as := appkit.CellAttributedString(valueCell(o, item, "value"))
		if as == objc.Nil {
			continue
		}

		// One call per chip: a run starts where the link changes (step
		// texts are a few hundred characters).
		prev := ""

		for i := range min(objc.Send[uint64](as, "length"), 1<<14) {
			link := objc.GoString(objc.Msg(as, "attribute:atIndex:effectiveRange:", linkKey, i, objc.Nil))
			if link == prev {
				continue
			}

			prev = link
			if link == "" {
				continue
			}

			bg := objc.Msg(as, "attribute:atIndex:effectiveRange:", bgKey, i, objc.Nil)
			tip := objc.Msg(as, "attribute:atIndex:effectiveRange:", tipKey, i, objc.Nil)

			if !fn(link, bg, tip) {
				return
			}
		}
	}
}

// chipTip is the tooltip over variable v's first chip.
func chipTip(s *ui.Shell, v int) string {
	want := "var:" + strconv.Itoa(v)
	tip := ""

	chipRanges(s, func(link string, _, t objc.ID) bool {
		if link == want {
			tip = objc.GoString(t)

			return false
		}

		return true
	})

	return tip
}

// chipMarks checks that every chip of marked has one background, and no
// chip of other has it.
func chipMarks(s *ui.Shell, marked, other int) (bool, string) {
	var (
		mark      objc.ID
		n, others int
		ok        = true
	)

	chipRanges(s, func(link string, bg, _ objc.ID) bool {
		switch link {
		case "var:" + strconv.Itoa(marked):
			n++

			if mark == objc.Nil {
				mark = bg
			} else if !objc.Send[bool](mark, "isEqual:", bg) {
				ok = false
			}
		case "var:" + strconv.Itoa(other):
			others++

			if mark != objc.Nil && objc.Send[bool](mark, "isEqual:", bg) {
				ok = false
			}
		}

		return true
	})

	return ok && n >= 2 && others >= 1, strconv.Itoa(n) + " marked chips, " + strconv.Itoa(others) + " others"
}

func stageVarsChecks(rep *Report, r stageVarsResult) {
	if r.Err != "" {
		rep.check("stage-steps", false, "%s", r.Err)

		return
	}

	rep.check("stage-inspector-reveal", r.Revealed, "inspector shown after a stage click: %v", r.Revealed)
	rep.check("stage-steps", r.Steps == 9 && r.KeyTip == app.StepHelp("AGGREGATE"), "%d step rows; AGGREGATE tip %q", r.Steps, r.KeyTip)
	rep.check("stage-var-tips",
		strings.Contains(r.Tip302, "$302 := $1") && strings.Contains(r.Tip302, "word, READ in S09 from bigquery-public-data.samples.shakespeare") &&
			strings.Contains(r.Tip20, "read in S02 from S00") && strings.Contains(r.Tip20, "word") &&
			strings.Contains(r.Tip420, "not defined"),
		"$302 %q; $20 %q; $420 %q", r.Tip302, r.Tip20, r.Tip420)
	rep.check("stage-var-click", r.Marked && r.Cleared, "%s; cleared %v", r.MarkNote, r.Cleared)
	rep.check("stage-forms",
		strings.HasPrefix(r.VarsText, "$302 := $1, $303 := $2") && strings.HasPrefix(r.NamesText, "word, word_count") && r.Saved == "vars",
		"$n %q; Names %q; saved %q", r.VarsText, r.NamesText, r.Saved)
	rep.check("stage-panel-shot", !strings.HasPrefix(r.Shot, "✕"), "%s", r.Shot)
}
