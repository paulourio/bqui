//go:build darwin

package ui

import (
	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// The stage panel: a plan stage in the inspector's Details tab, its
// steps as blocks whose variables are chips (one colour per variable,
// hover for what it is, click to mark its uses), in the Names or $n form
// (stepNamesLabels; the choice is saved). Exec Details' step rows use
// the same spans.

// stepNamesLabels are the Names | $n switch's segments.
var stepNamesLabels = []string{"Names", "$n"}

// chipInks caches chip colours as NSColors per appearance, colour index
// (modulo varHues) and selection: at most 2 × varHues × 2 entries, kept
// for the process.
type chipInks struct {
	byKey map[chipKey][2]objc.ID
}

type chipKey struct {
	dark, selected bool
	hue            int
}

// ink returns the text and background colours of a chip.
func (c *chipInks) ink(dark bool, k int, selected bool) (fg, bg objc.ID) {
	key := chipKey{dark: dark, selected: selected, hue: ((k % varHues) + varHues) % varHues}
	if in, ok := c.byKey[key]; ok {
		return in[0], in[1]
	}

	if c.byKey == nil {
		c.byKey = make(map[chipKey][2]objc.ID)
	}

	f, b := varInk(fallbackGraphPalette(dark).Base, dark, key.hue, selected)
	in := [2]objc.ID{objc.Retain(ink(f)), objc.Retain(ink(b))}
	c.byKey[key] = in

	return in[0], in[1]
}

// chips is the process's chip colours (main thread).
var chips chipInks

// stepAppkitSpans turns step spans into appkit spans: text in its SQL
// colour (sql nil: plain), chips in their colours with their tooltip and
// a var: link.
func stepAppkitSpans(spans []stepSpan, sql map[app.SQLKind]objc.ID, dark bool) []appkit.Span {
	out := make([]appkit.Span, len(spans))

	var mark objc.ID // a picked call's uses
	if slices.ContainsFunc(spans, func(s stepSpan) bool { return s.Call }) {
		mark = appkit.WithAlpha(appkit.SystemColor("controlAccentColor"), callMarkAlpha)
	}

	for i, s := range spans {
		if s.Var == plan.NoVar {
			out[i] = appkit.Span{Text: s.Text, Color: sql[s.Kind]}
		} else {
			fg, bg := chips.ink(dark, s.Color, s.Selected)
			out[i] = appkit.Span{Text: s.Text, Color: fg, Background: bg, ToolTip: s.Tip, Link: varLink(s.Var)}
		}

		if s.Call {
			out[i].Background = mark
		}
	}

	return out
}

// callMarkAlpha is the accent's opacity behind a picked call's uses.
const callMarkAlpha = 0.35

// markCall marks the uses of call ("": none) in the stage panel's steps
// (the Exec Graph's picked call).
func (p *InspectorPane) markCall(call string) {
	if p.detailsSrc.call == call {
		return
	}

	p.detailsSrc.call = call
	p.redrawSteps()
}

// MarkedCall is the call whose uses the steps mark, "" for none (smoke
// checks).
func (p *InspectorPane) MarkedCall() string { return p.detailsSrc.call }

// stepCell is a step row's value cell in the inspector: a body cell.
func (s *detailsSource) stepCell(r app.Detail) appkit.CellText {
	spans := stepSpans(r.Step, !s.stepVars, s.selVar, s.call)

	return appkit.CellText{Body: true, Mono: true, Wrap: true, Spans: stepAppkitSpans(spans, s.sqlColors, s.dark())}
}

// dark reports whether the details outline draws dark.
func (s *detailsSource) dark() bool {
	return s.view != objc.Nil && viewDark(s.view)
}

// stepItems are the step rows' items.
func (s *detailsSource) stepItems() []uint64 {
	var out []uint64

	for _, sec := range s.children[0] {
		for _, item := range s.children[sec] {
			if s.rows[item].Step != nil {
				out = append(out, item)
			}
		}
	}

	return out
}

// onLink handles a click on a chip: it marks every use of the variable,
// or clears the mark when it was marked already.
func (p *InspectorPane) onLink(_ uint64, link string) {
	v, ok := parseVarLink(link)
	if !ok {
		return
	}

	if p.detailsSrc.selVar == v {
		v = plan.NoVar
	}

	p.detailsSrc.selVar = v
	p.redrawSteps()
}

// redrawSteps redraws the step rows (their text or marks changed).
func (p *InspectorPane) redrawSteps() {
	for _, item := range p.detailsSrc.stepItems() {
		p.details.RedrawItem(item)
	}

	p.details.InvalidateRowHeights()
}

// setStepNames shows the steps in the Names form (false: $n) and sets
// the switch to match.
func (p *InspectorPane) setStepNames(names bool) {
	p.detailsSrc.stepVars = !names

	i := 0
	if !names {
		i = 1
	}

	if p.stepMode.Selected() != i {
		p.stepMode.Select(i)
	}

	p.redrawSteps()
}

// StepNames reports whether the steps show in the Names form (smoke
// checks).
func (p *InspectorPane) StepNames() bool { return !p.detailsSrc.stepVars }

// StepModeControl is the Names | $n switch (smoke checks).
func (p *InspectorPane) StepModeControl() *appkit.Segmented { return p.stepMode }

// StepRowItems are the step rows' items, in order (smoke checks).
func (p *InspectorPane) StepRowItems() []uint64 { return p.detailsSrc.stepItems() }

// StepRow is a step row's detail (smoke checks).
func (p *InspectorPane) StepRow(item uint64) app.Detail { return p.detailsSrc.rows[item] }

// SelectedVar is the variable whose uses are marked, plan.NoVar for none
// (smoke checks).
func (p *InspectorPane) SelectedVar() int { return p.detailsSrc.selVar }

// ClickVar clicks the first chip of variable v in step row item, through
// the text view's delegate as AppKit does (smoke checks). False when the
// row shows no such chip.
func (p *InspectorPane) ClickVar(item uint64, v int) bool {
	r, ok := p.detailsSrc.rows[item]
	if !ok || r.Step == nil {
		return false
	}

	at := uint64(0)

	for _, sp := range stepSpans(r.Step, !p.detailsSrc.stepVars, p.detailsSrc.selVar, p.detailsSrc.call) {
		if sp.Var == v {
			return p.details.ClickBodyLink(item, "value", at)
		}

		at += utf16Len(sp.Text)
	}

	return false
}

// utf16Len is s's length in UTF-16 units, as NSString counts it.
func utf16Len(s string) uint64 {
	var n uint64

	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}

	return n
}

// SetStepNames shows plan steps in the Names form (false: $n) in this
// window's stage panel and Exec Details, and saves the choice.
func (s *Shell) SetStepNames(names bool) {
	s.Inspector.setStepNames(names)
	s.Plan.SetStepNames(names)
	s.recordStepNames(names)
}

// InspectorCollapsed reports whether the inspector pane is collapsed
// (smoke checks).
func (s *Shell) InspectorCollapsed() bool { return s.paneCollapsed(inspectorItem) }

// SavedPlanSteps is how plan steps show, as saved in the window's layout
// (smoke checks).
func (s *Shell) SavedPlanSteps() string { return s.layout.UI().PlanSteps }

// stepNamesValue is UIState.PlanSteps for a form.
func stepNamesValue(names bool) string {
	if names {
		return ""
	}

	return "vars"
}
