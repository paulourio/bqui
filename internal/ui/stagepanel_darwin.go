//go:build darwin

package ui

import (
	"context"
	"slices"
	"strings"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/colorscale"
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
	return buildStepAppkitSpans(spans, sql, dark, true)
}

func buildStepAppkitSpans(spans []stepSpan, sql map[app.SQLKind]objc.ID, dark, withLinks bool) []appkit.Span {
	out := make([]appkit.Span, len(spans))
	pal := fallbackGraphPalette(dark)
	base, fallbackLabel := pal.Base, pal.Label

	var accent colorscale.RGB // a picked call's mark, resolved once
	if slices.ContainsFunc(spans, func(s stepSpan) bool { return s.Call }) {
		accent = resolveRGB(appkit.SystemColor("controlAccentColor"), colorscale.RGB{B: 1})
	}

	for i, s := range spans {
		switch {
		case s.Var == plan.NoVar && withLinks:
			out[i] = appkit.Span{Text: s.Text, Color: sql[s.Kind], ToolTip: s.Tip}
		case s.Var == plan.NoVar:
			out[i] = appkit.Span{Text: s.Text, Color: sql[s.Kind]}
		default:
			fg, bg := chips.ink(dark, s.Color, s.Selected)
			if withLinks {
				out[i] = appkit.Span{Text: s.Text, Color: fg, Background: bg, ToolTip: s.Tip, Link: varLink(s.Var)}
			} else {
				out[i] = appkit.Span{Text: s.Text, Color: fg, Background: bg}
			}
		}

		if s.Call {
			// The mark is opaque and the text moves to AA on it.
			label := out[i].Color
			if label == objc.Nil {
				label = appkit.SystemColor("labelColor")
			}

			fg, bg := markInk(base, accent, resolveRGB(label, fallbackLabel))
			out[i].Color, out[i].Background = ink(fg), ink(bg)
		}
	}

	return out
}

// resolveRGB is c as sRGB composited over nothing (its alpha dropped),
// or fallback when it does not resolve.
func resolveRGB(c objc.ID, fallback colorscale.RGB) colorscale.RGB {
	if r, g, b, _, ok := appkit.ResolveRGBA(c); ok {
		return colorscale.RGB{R: r, G: g, B: b}
	}

	return fallback
}

// markCall marks the uses of call ("": none) in the stage panel's steps
// (the Exec Graph's picked call).
func (p *InspectorPane) markCall(call string) {
	if p.detailsSrc.call == call {
		return
	}

	p.detailsSrc.call = call
	p.restyleSteps()
}

// MarkedCall is the call whose uses the steps mark, "" for none (smoke
// checks).
func (p *InspectorPane) MarkedCall() string { return p.detailsSrc.call }

// stepCell is a step row's value cell in the inspector: a body cell.
func (s *detailsSource) stepCell(r app.Detail) appkit.CellText {
	spans := stepSpans(r.Step, !s.stepVars, s.selVar, s.call)

	return appkit.CellText{Body: true, Mono: true, Wrap: true, Spans: stepAppkitSpans(spans, s.sqlColors, s.dark())}
}

func (s *detailsSource) stepRestyleSpans(step *app.StepBody, dark bool) []appkit.Span {
	spans := stepSpans(step, !s.stepVars, s.selVar, s.call)

	return buildStepAppkitSpans(spans, s.sqlColors, dark, false)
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
	p.restyleSteps()
}

// restyleSteps gives the visible step rows on screen their new marks (a
// chip click, a picked call): only colours change, so the text views are
// restyled in place, with no reload and no new row heights. A row whose
// text no longer matches is reloaded. Offscreen rows are skipped and
// styled on demand when scrolled into view.
func (p *InspectorPane) restyleSteps() {
	dark := p.detailsSrc.dark()

	p.details.RestyleBodies("value", func(item uint64) ([]appkit.Span, bool) {
		r, ok := p.detailsSrc.rows[item]
		if !ok || r.Step == nil {
			return nil, false
		}

		return p.detailsSrc.stepRestyleSpans(r.Step, dark), true
	})
}

// redrawSteps reloads visible step rows (their text changed: the form)
// and invalidates row heights so offscreen rows remeasure on demand.
func (p *InspectorPane) redrawSteps() {
	hasSteps := false

	for _, r := range p.detailsSrc.rows {
		if r.Step != nil {
			hasSteps = true

			break
		}
	}

	if !hasSteps {
		return
	}

	p.details.RedrawItems(func(item uint64) bool {
		r, ok := p.detailsSrc.rows[item]

		return ok && r.Step != nil
	})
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

// stageSyncBytes is the most plan step text showStage renders on the
// main thread; a larger plan's stage renders on a goroutine (its
// variables are explained across stages, so the whole plan counts).
// Tests lower it to reach the goroutine path.
var stageSyncBytes = 32 << 10

// stageJob is one request to show a stage: the plan, the stage, and the
// inspector's request count and generation when it was made.
type stageJob struct {
	pl       *plan.Plan
	st       plan.Stage
	req, gen uint64
	// types types the stage's columns from the catalog's memory (nil:
	// no catalog); its Missing tables are loaded after the stage shows.
	types *app.CatalogColumnTypes
}

// showStage shows stage id of pl in the Details tab. A large plan's
// stage renders off the main thread, one at a time: a request made while
// one renders waits, and only the newest waiting one runs next, so
// clicks through many stages never start more than one render. A result
// shows only if no later stage, and nothing else, was shown meanwhile.
func (p *InspectorPane) showStage(pl *plan.Plan, id int64, post func(func())) {
	st, ok := pl.Stage(id)
	if !ok {
		return
	}

	p.stopStageTypes()
	p.stageReq++
	job := stageJob{pl: pl, st: st, req: p.stageReq, gen: p.gen, types: app.NewCatalogColumnTypes(p.catalogStore())}

	if pl.StepBytes() <= stageSyncBytes {
		p.finishStage(job, app.StageSections(pl, st, job.types.Lookup()), post)

		return
	}

	p.stageNext = &job
	p.runStage(post)
}

// catalogStore is the store that types plan columns, nil for none.
func (p *InspectorPane) catalogStore() *catalog.Store {
	if p.host.catalog == nil {
		return nil
	}

	return p.host.catalog()
}

// stopStageTypes cancels the running load of stage column types.
func (p *InspectorPane) stopStageTypes() {
	if p.typesCancel != nil {
		p.typesCancel()
		p.typesCancel = nil
	}
}

// runStage starts the waiting render unless one is running.
func (p *InspectorPane) runStage(post func(func())) {
	if p.stageBusy || p.stageNext == nil {
		return
	}

	job := *p.stageNext
	p.stageNext, p.stageBusy = nil, true
	p.stageRuns++

	go func() {
		secs := app.StageSections(job.pl, job.st, job.types.Lookup())

		post(func() {
			p.stageBusy = false
			p.finishStage(job, secs, post)
			p.runStage(post)
		})
	}()
}

// finishStage shows a rendered stage if it is still the one asked for,
// then loads the tables its column types still lack.
func (p *InspectorPane) finishStage(job stageJob, secs []app.Section, post func(func())) {
	if job.req != p.stageReq || job.gen != p.gen {
		return
	}

	p.ShowSections(job.st.Name, "plan stage · "+strings.ToLower(job.st.Status), secs)

	if len(job.types.Missing()) > 0 {
		job.gen = p.gen // ShowSections bumped it
		p.fillStageTypes(job, post)
	}
}

// fillStageTypes waits, off the main thread and at most app.StageTypesWait,
// for the tables that type the stage's columns, then renders the stage
// again (once) and gives the shown steps the new tooltips, unless
// something else was shown meanwhile.
func (p *InspectorPane) fillStageTypes(job stageJob, post func(func())) {
	ctx, cancel := context.WithTimeout(context.Background(), app.StageTypesWait)
	p.typesCancel = cancel

	go func() {
		defer cancel()

		if !job.types.WaitMissing(ctx) {
			return
		}

		types := app.NewCatalogColumnTypes(job.types.Store())
		secs := app.StageSections(job.pl, job.st, types.Lookup())

		post(func() { p.filledStageTypes(job, secs) })
	}()
}

// filledStageTypes gives the shown stage the steps of secs, rendered for
// job with more column types, unless another stage or object was shown
// since (main thread).
func (p *InspectorPane) filledStageTypes(job stageJob, secs []app.Section) {
	if p.gen == job.gen && p.stageReq == job.req {
		p.applyStageTypes(secs)
	}
}

// applyStageTypes gives the shown step rows the steps of secs, the same
// stage rendered with more column types: only tooltips change, so the
// rows keep their heights, the marked variable and the scroll position.
func (p *InspectorPane) applyStageTypes(secs []app.Section) {
	if p.detailsSrc.replaceSteps(secs) {
		p.redrawSteps()
	}
}

// replaceSteps swaps the step bodies of the shown step rows for those of
// secs, in order; false, changing nothing, when the counts differ.
func (s *detailsSource) replaceSteps(secs []app.Section) bool {
	var steps []*app.StepBody

	for _, sec := range secs {
		for _, r := range sec.Rows {
			if r.Step != nil {
				steps = append(steps, r.Step)
			}
		}
	}

	items := s.stepItems()
	if len(items) != len(steps) {
		return false
	}

	for i, item := range items {
		r := s.rows[item]
		r.Step = steps[i]
		s.rows[item] = r
	}

	return true
}

// StageRenders counts the stage renders started off the main thread
// (tests).
func (p *InspectorPane) StageRenders() int { return p.stageRuns }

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
