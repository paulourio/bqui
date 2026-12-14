package app

import (
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/plan"
)

// StageSections renders one plan stage for the inspector; types (nil:
// none) gives the column types that decode compared numbers.
func StageSections(p *plan.Plan, s plan.Stage, types ColumnTypes) []Section {
	info := Section{Title: "Stage"}
	info.add("Name", s.Name)
	info.add("Status", s.Status)
	info.add("Inputs", stageNames(p, s.Inputs))

	if d := s.DurationMs(); d > 0 {
		info.add("Duration", ms(d))
	}

	info.add("Slot time", ms(s.SlotMs))

	if s.Parallel > 0 {
		info.add("Parallel inputs", CountInt(s.Completed)+" of "+CountInt(s.Parallel)+" completed")
	}

	flags := Section{Title: "Flags"}
	for _, f := range p.Flags(s) {
		flags.add("⚠︎", f)
	}

	timing := Section{Title: "Time per worker (avg / max)"}
	timing.add("Wait", ms(s.WaitAvgMs)+" / "+ms(s.WaitMaxMs))
	timing.add("Read", ms(s.ReadAvgMs)+" / "+ms(s.ReadMaxMs))
	timing.add("Compute", ms(s.ComputeAvgMs)+" / "+ms(s.ComputeMaxMs))
	timing.add("Write", ms(s.WriteAvgMs)+" / "+ms(s.WriteMaxMs))

	data := Section{Title: "Data"}
	data.add("Records read", CountInt(s.RecordsRead))
	data.add("Records written", CountInt(s.RecordsWritten))
	data.add("Shuffle output", bytesOrZero(s.ShuffleBytes))

	if s.SpilledBytes > 0 {
		data.add("Spilled to disk", Bytes(s.SpilledBytes))
	}

	return nonEmpty(info, flags, timing, data, stepSection(p, s, types), planCutSection(p))
}

// planCutSection is the Plan section: a note naming what the plan's caps
// left out (stages, stage inputs, timeline samples, insights), so a cut
// plan never reads as complete. It has no rows when nothing was cut.
func planCutSection(p *plan.Plan) Section {
	sec := Section{Title: "Plan"}
	if p == nil {
		return sec
	}

	var parts []string

	for _, c := range []struct {
		n    int
		what string
	}{
		{p.CutStages, "stages"},
		{p.CutInputs, "stage inputs"},
		{p.CutSamples, "timeline samples"},
		{p.CutInsights, "performance insights"},
	} {
		if c.n > 0 {
			parts = append(parts, CountInt(int64(c.n))+" "+c.what)
		}
	}

	if len(parts) > 0 {
		sec.add("Not shown", strings.Join(parts, ", ")+" past bqui's limits")
	}

	return sec
}

// StepKey is a step row's key: its kind and an ⓘ, whose tooltip is
// StepHelp.
func StepKey(kind string) string { return kind + " ⓘ" }

// stepSection is the Steps section: one row per step with its body, a
// row for steps the cap left out, and a note when variables past the
// stage's bounds are not linked.
func stepSection(p *plan.Plan, s plan.Stage, types ColumnTypes) Section {
	steps := Section{Title: "Steps"}
	sr := NewStepRender(p, types)

	for i, st := range s.Steps {
		d := Detail{Key: StepKey(st.Kind), KeyTip: StepHelp(st.Kind), Value: strings.Join(st.Substeps, "\n"), Mono: true}
		if b, ok := sr.Body(s.ID, i); ok {
			d.Step = b
		}

		steps.Rows = append(steps.Rows, d)
	}

	if s.CutSteps > 0 {
		steps.add("…", CountInt(int64(s.CutSteps))+" more steps not shown")
	}

	if s.TextCut {
		steps.add("Cut", "The stage's steps are cut after the first "+Bytes(plan.MaxStageBytes)+" of their text.")
	}

	if sv, ok := sr.r.Stage(s.ID); ok && sv.Cut.Pieces+sv.Cut.Defs > 0 {
		steps.add("Note", "Variables past the first "+CountInt(plan.MaxStagePieces)+" uses or "+
			CountInt(plan.MaxStageVars)+" definitions of this stage are not linked.")
	}

	return steps
}

func stageNames(p *plan.Plan, ids []int64) string {
	if p == nil {
		return ""
	}

	names := make([]string, 0, len(ids))
	for _, id := range ids {
		if s, ok := p.Stage(id); ok {
			names = append(names, s.Name)
		}
	}

	return strings.Join(names, ", ")
}

func ms(v int64) string {
	return (time.Duration(v) * time.Millisecond).String()
}

// FormatPlanStep formats one plan step as its kind followed by its substeps,
// one per line:
//
//	COMPUTE
//	$3 := CAST($2 AS STRING)
func FormatPlanStep(step plan.Step) string {
	return formatStepLines(step.Kind, step.Substeps)
}

// FormatStepText formats a step kind with a pre-joined body (substeps
// separated by newlines).
func FormatStepText(kind, body string) string {
	if body == "" {
		return kind
	}

	if kind == "" {
		return body
	}

	return kind + "\n" + body
}

// FormatStageSteps formats every step of st, separated by blank lines.
func FormatStageSteps(st plan.Stage) string {
	if len(st.Steps) == 0 {
		return ""
	}

	parts := make([]string, 0, len(st.Steps))
	for _, step := range st.Steps {
		if s := FormatPlanStep(step); s != "" {
			parts = append(parts, s)
		}
	}

	return strings.Join(parts, "\n\n")
}

func formatStepLines(kind string, substeps []string) string {
	if len(substeps) == 0 {
		return kind
	}

	return FormatStepText(kind, strings.Join(substeps, "\n"))
}
