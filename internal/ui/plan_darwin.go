//go:build darwin

package ui

import (
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
)

// noPlan fills the plan tabs while a running query has not reported its
// plan yet; once a run ends without one, the tabs are disabled.
const noPlan = "The query plan appears here once BigQuery reports it."

// stepBase offsets step handles from stage handles in the details outline.
const stepBase = 1 << 32

// PlanPane is "Execution details": one row per stage, steps as children.
type PlanPane struct {
	View    objc.ID
	Outline *appkit.Outline

	// onStage shows a clicked stage (step < 0) or stage step (step >= 0) in
	// the inspector (nil: nothing more).
	onStage func(*plan.Plan, int64, int)
	plan    *plan.Plan
	fit     *columnFit
	note    objc.ID

	// steps renders step rows (one per plan); stepVars shows them in the
	// $n form (false: Names); sqlColors are the theme's SQL colours.
	steps     *app.StepRender
	stepVars  bool
	sqlColors map[app.SQLKind]objc.ID
	// big marks a plan whose step rows show their own $n text only.
	big bool
}

// bigPlanMark leads an Exec Details step row of a plan too large to name
// variables in on the main thread, while the switch asks for names;
// bigPlanTip explains it in the row's tooltip.
const (
	bigPlanMark = "$n only · "
	bigPlanTip  = "This plan is too large to name variables here, so this row shows them as $n. A click on the stage shows the names in the inspector."
)

// maxStepRowBytes is the step text one Exec Details row shows on its
// single line (its tooltip has every substep).
const maxStepRowBytes = 2 << 10

// SetStepNames shows step rows in the Names form (false: $n).
func (p *PlanPane) SetStepNames(names bool) {
	if p.stepVars == !names {
		return
	}

	p.stepVars = !names
	p.Outline.Reload(0)
}

// stepCell is step i of stage's row text: its substeps on one line,
// "; " apart, with SQL colours and variable chips, cut at
// maxStepRowBytes.
func (p *PlanPane) stepCell(st plan.Stage, i int) appkit.CellText {
	tip := plan.CutText(strings.Join(st.Steps[i].Substeps, "\n"), 4*maxStepRowBytes)
	cell := appkit.CellText{Mono: true, Secondary: true, ToolTip: tip}

	var (
		lines [][]app.StepSeg
		order map[int]int
		spans []stepSpan
		size  int
	)

	if !p.big {
		lines, order = p.stepRender().Lines(st.ID, i, !p.stepVars)
	} else {
		// A large plan: the row's own $n text, without explaining
		// variables across stages on the main thread.
		lines = [][]app.StepSeg{app.RawSegs(plan.Pieces(plan.CutText(strings.Join(st.Steps[i].Substeps, "; "), maxStepRowBytes)))}

		// Say so when the switch asks for names: the row shows $n.
		if !p.stepVars {
			spans = append(spans, stepSpan{Text: bigPlanMark, Kind: app.SQLComment, Var: plan.NoVar})
			cell.ToolTip = bigPlanTip + "\n" + cell.ToolTip
		}
	}

	for j, line := range lines {
		if j > 0 {
			spans = append(spans, stepSpan{Text: "; ", Var: plan.NoVar})
		}

		for _, s := range line {
			if size += len(s.Text); size > maxStepRowBytes {
				spans = append(spans, stepSpan{Text: "…", Var: plan.NoVar})

				break
			}

			spans = append(spans, stepSpan{Text: s.Text, Kind: s.Kind, Var: s.Var, Color: colorIndex(order, s.Var)})
		}

		if size > maxStepRowBytes {
			break
		}
	}

	cell.Spans = stepAppkitSpans(spans, p.sqlColors, viewDark(p.Outline.View))
	for k := range cell.Spans {
		cell.Spans[k].Link, cell.Spans[k].ToolTip = "", ""
	}

	return cell
}

// planFitOptions fit the stage table: every column keeps its content on
// one line and the table scrolls sideways past the pane; Flags takes
// what is left. Status is capped because an expanded step puts its
// substeps there (the tooltip lists them all).
var planFitOptions = columnFitOptions{
	Fill: []string{"flags"}, Min: map[string]float64{"stage": 80}, Max: map[string]float64{"status": 120}, Overflow: true,
}

// newPlanPane builds the Execution details pane; post is the window's
// main-thread dispatch and onStage (nil: none) shows a selected stage
// (step < 0) or step (step >= 0).
func newPlanPane(post func(func()), onStage func(*plan.Plan, int64, int)) *PlanPane {
	p := &PlanPane{onStage: onStage}
	p.Outline = appkit.NewOutline(planSource{p}, appkit.OutlineOptions{
		Columns: []appkit.Column{
			{ID: "stage", Title: "Stage", Width: 200, MinWidth: 80},
			{ID: "status", Title: "Status", Width: 80},
			{ID: "duration", Title: "Duration", Width: 80},
			{ID: "wait", Title: "Wait avg/max", Width: 110},
			{ID: "read", Title: "Read avg/max", Width: 110},
			{ID: "compute", Title: "Compute avg/max", Width: 120},
			{ID: "write", Title: "Write avg/max", Width: 110},
			{ID: "in", Title: "Records in", Width: 100},
			{ID: "out", Title: "Records out", Width: 100},
			{ID: "shuffle", Title: "Shuffle", Width: 90},
			{ID: "slot", Title: "Slot time", Width: 90},
			{ID: "flags", Title: "Flags", Width: 260},
		},
		Alternating: true,
		OnExpanded:  func(uint64) { p.fit.Soon() },
		OnCollapse:  func(uint64) { p.fit.Soon() },
		OnSelect:    p.selectItem,
		OnReclick:   p.selectItem,
		Menu:        p.menu,
		Copy:        p.copyText,
	})
	p.fit = newColumnFit(p.Outline, orMain(post), planFitOptions)
	p.note = appkit.SecondaryLabel(noPlan)

	p.View = appkit.NewView()
	appkit.AddFilling(p.View, p.Outline.Scroll, 0)
	appkit.AddCenteredWrapping(p.View, p.note, 16)
	appkit.SetHidden(p.Outline.Scroll, true)

	return p
}

// SetPlan shows a plan (nil shows the placeholder).
func (p *PlanPane) SetPlan(pl *plan.Plan) {
	p.plan = pl
	p.steps = nil // made on the first step row drawn
	p.big = pl.StepBytes() > stageSyncBytes
	appkit.SetHidden(p.Outline.Scroll, pl == nil)
	appkit.SetHidden(p.note, pl != nil)
	p.Outline.Reload(0)
	p.fit.Fit(true)
}

// Rows reports visible rows (smoke checks).
func (p *PlanPane) Rows() int64 { return p.Outline.Rows() }

// NoteView returns the placeholder note label (smoke checks).
func (p *PlanPane) NoteView() objc.ID { return p.note }

// stageItem encodes stage ID id as a PlanPane outline handle.
func stageItem(id int64) uint64 {
	return uint64(id) + 1 //nolint:gosec // stage IDs are small and non-negative
}

// stepItem encodes step index i of stage stageID as a PlanPane outline handle.
func stepItem(stageID int64, i int) uint64 {
	return stepBase + stageItem(stageID)<<8 + uint64(i) //nolint:gosec // step indices are small and non-negative (< plan.MaxSteps)
}

// decodePlanItem decodes a PlanPane outline handle into its stage ID and step
// index (-1 for a stage row).
func decodePlanItem(item uint64) (stageID int64, step int, ok bool) {
	if item == 0 {
		return 0, -1, false
	}

	if item < stepBase {
		return int64(item - 1), -1, true
	}

	parent := (item - stepBase) >> 8
	if parent == 0 {
		return 0, -1, false
	}

	return int64(parent - 1), int((item - stepBase) & 0xff), true
}

// Menu returns the context menu for a Plan outline item (tests and smoke checks).
func (p *PlanPane) Menu(item uint64) []appkit.MenuItem { return p.menu(item) }

func (p *PlanPane) stepRender() *app.StepRender {
	if p.steps == nil {
		p.steps = app.NewStepRender(p.plan, nil)
	}

	return p.steps
}

func (p *PlanPane) menu(item uint64) []appkit.MenuItem {
	if p.plan == nil {
		return nil
	}

	stageID, step, ok := decodePlanItem(item)
	if !ok {
		return nil
	}

	st, ok := p.plan.Stage(stageID)
	if !ok {
		return nil
	}

	if step >= 0 {
		return p.stepMenu(st, step)
	}

	return p.stageMenu(st)
}

func (p *PlanPane) stepMenu(st plan.Stage, step int) []appkit.MenuItem {
	if step >= len(st.Steps) {
		return nil
	}

	raw := app.FormatPlanStep(st.Steps[step])
	items := copyPairItems("Copy Step", raw, p.namedStep(st.ID, step, raw))

	if len(st.Steps) > 1 {
		stageRaw := app.FormatStageSteps(st)
		items = append(items, appkit.MenuItem{})
		items = append(items, copyPairItems("Copy Stage Steps", stageRaw, p.namedStage(st.ID, stageRaw))...)
	}

	return items
}

func (p *PlanPane) stageMenu(st plan.Stage) []appkit.MenuItem {
	var items []appkit.MenuItem

	if raw := app.FormatStageSteps(st); raw != "" {
		items = append(items, copyPairItems("Copy Stage Steps", raw, p.namedStage(st.ID, raw))...)
	}

	if st.Name != "" {
		items = append(items, appkit.MenuItem{
			Title: "Copy Stage Name", Symbol: copyIcon.Symbol,
			Run: func() { appkit.CopyToPasteboard(st.Name) },
		})
	}

	return items
}

func (p *PlanPane) namedStep(stageID int64, step int, raw string) string {
	if p.big {
		return ""
	}

	if named := p.stepRender().FormatStep(stageID, step, true); named != raw {
		return named
	}

	return ""
}

func (p *PlanPane) namedStage(stageID int64, raw string) string {
	if p.big {
		return ""
	}

	if named := p.stepRender().FormatStageSteps(stageID, true); named != raw {
		return named
	}

	return ""
}

func copyPairItems(title, raw, named string) []appkit.MenuItem {
	items := []appkit.MenuItem{
		{Title: title, Symbol: copyIcon.Symbol, Run: func() { appkit.CopyToPasteboard(raw) }},
	}

	if named != "" {
		items = append(items, appkit.MenuItem{
			Title: title + " (Names)", Symbol: copyIcon.Symbol,
			Run: func() { appkit.CopyToPasteboard(named) },
		})
	}

	return items
}

func (p *PlanPane) copyText(item uint64) string {
	if p.plan == nil {
		return ""
	}

	stageID, step, ok := decodePlanItem(item)
	if !ok {
		return ""
	}

	st, ok := p.plan.Stage(stageID)
	if !ok {
		return ""
	}

	if step >= 0 {
		if step >= len(st.Steps) {
			return ""
		}

		return app.FormatPlanStep(st.Steps[step])
	}

	if raw := app.FormatStageSteps(st); raw != "" {
		return raw
	}

	return st.Name
}

func (p *PlanPane) selectItem(item uint64) {
	if p.plan == nil || p.onStage == nil {
		return
	}

	stageID, step, ok := decodePlanItem(item)
	if !ok {
		return
	}

	st, ok := p.plan.Stage(stageID)
	if !ok || step >= len(st.Steps) {
		return
	}

	p.onStage(p.plan, stageID, step)
}

type planSource struct{ p *PlanPane }

func (s planSource) Children(parent uint64) []uint64 {
	pl := s.p.plan
	if pl == nil {
		return nil
	}

	if parent == 0 {
		out := make([]uint64, len(pl.Stages))
		for i, st := range pl.Stages {
			out[i] = stageItem(st.ID)
		}

		return out
	}

	if parent >= stepBase {
		return nil
	}

	st, ok := pl.Stage(int64(parent - 1))
	if !ok {
		return nil
	}

	out := make([]uint64, len(st.Steps))

	for i := range st.Steps {
		out[i] = stepItem(st.ID, i)
	}

	return out
}

func (s planSource) Expandable(item uint64) bool {
	return item < stepBase && len(s.Children(item)) > 0
}

func (s planSource) Cell(item uint64) appkit.OutlineCell {
	if s.p.plan == nil {
		return appkit.OutlineCell{}
	}

	stageID, step, ok := decodePlanItem(item)
	if !ok {
		return appkit.OutlineCell{}
	}

	st, ok := s.p.plan.Stage(stageID)
	if !ok {
		return appkit.OutlineCell{}
	}

	if step >= 0 {
		if step < len(st.Steps) {
			return appkit.OutlineCell{Title: st.Steps[step].Kind, Secondary: true}
		}

		return appkit.OutlineCell{}
	}

	return appkit.OutlineCell{Title: st.Name, Symbol: statusSymbol(st.Status)}
}

func (s planSource) CellText(item uint64, column string) appkit.CellText {
	if s.p.plan == nil {
		return appkit.CellText{}
	}

	stageID, step, ok := decodePlanItem(item)
	if !ok {
		return appkit.CellText{}
	}

	st, ok := s.p.plan.Stage(stageID)
	if !ok {
		return appkit.CellText{}
	}

	if step >= 0 {
		if column != "status" || step >= len(st.Steps) {
			return appkit.CellText{}
		}

		return s.p.stepCell(st, step)
	}

	pair := func(a, b int64) appkit.CellText {
		return appkit.CellText{Text: msShort(a) + " / " + msShort(b), Right: true}
	}

	switch column {
	case "status":
		return appkit.CellText{Text: strings.ToLower(st.Status), Secondary: true}
	case "duration":
		return appkit.CellText{Text: msShort(st.DurationMs()), Right: true}
	case "wait":
		return pair(st.WaitAvgMs, st.WaitMaxMs)
	case "read":
		return pair(st.ReadAvgMs, st.ReadMaxMs)
	case "compute":
		return pair(st.ComputeAvgMs, st.ComputeMaxMs)
	case "write":
		return pair(st.WriteAvgMs, st.WriteMaxMs)
	case "in":
		return appkit.CellText{Text: app.Count(uint64(st.RecordsRead)), Right: true} //nolint:gosec // non-negative
	case "out":
		return appkit.CellText{Text: app.Count(uint64(st.RecordsWritten)), Right: true} //nolint:gosec // non-negative
	case "shuffle":
		return appkit.CellText{Text: app.Bytes(st.ShuffleBytes), Right: true}
	case "slot":
		return appkit.CellText{Text: msShort(st.SlotMs), Right: true}
	case "flags":
		return appkit.CellText{Text: strings.Join(s.p.plan.Flags(st), " · ")}
	}

	return appkit.CellText{}
}

func statusSymbol(status string) string {
	switch status {
	case "COMPLETE":
		return "checkmark.circle"
	case "RUNNING":
		return "circle.dotted"
	case "FAILED":
		return "xmark.octagon"
	}

	return "circle"
}
