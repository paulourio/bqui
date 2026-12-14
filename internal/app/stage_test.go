package app

import (
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/plan"
)

func TestStageSectionsFromRecordedPlan(t *testing.T) {
	var j bigquery.Job
	if err := readFixture("plan.job", &j); err != nil {
		t.Fatal(err)
	}

	p := plan.FromJob(&j)
	join, _ := p.Stage(9)
	secs := StageSections(p, join, nil)

	if !strings.Contains(section(secs, "Stage")["Inputs"], "Build") || section(secs, "Steps") == nil {
		t.Errorf("sections = %+v", secs)
	}

	// The fake replays the same plan with progressive statuses.
	half := plan.FromJob(fakeJob(bq.JobRef{Project: "p", JobID: "j"}, 1))
	done, running := 0, 0

	for _, s := range half.Stages {
		switch s.Status {
		case "COMPLETE":
			done++
		case "RUNNING":
			running++
		}
	}

	if len(half.Stages) != 13 || done != 4 || running != 1 {
		t.Errorf("progress replay: %d stages, %d complete, %d running", len(half.Stages), done, running)
	}

	// Nil plan must not panic (GAP-11).
	nilSecs := StageSections(nil, plan.Stage{
		ID: 1, Name: "S01: Join", Status: "COMPLETE",
		Inputs: []int64{0}, ComputeAvgMs: 100, ComputeMaxMs: 900,
	}, nil)
	if section(nilSecs, "Stage")["Name"] != "S01: Join" {
		t.Errorf("StageSections(nil) = %+v", nilSecs)
	}
}

func TestFormatPlanStepAndStageSteps(t *testing.T) {
	pl := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{
			{
				Id: 0, Name: "S00: Input", Status: "COMPLETE",
				Steps: []*bigquery.ExplainQueryStep{
					{Kind: "READ", Substeps: []string{"$1:user_id, $2:day", "FROM demo.analytics.events"}},
					{Kind: "COMPUTE", Substeps: []string{"$3 := CAST($2 AS STRING)"}},
				},
			},
			{Id: 1, Name: "S01: Empty", Status: "COMPLETE"},
		},
	}}})

	st, _ := pl.Stage(0)

	wantStep := "COMPUTE\n$3 := CAST($2 AS STRING)"
	if got := FormatPlanStep(st.Steps[1]); got != wantStep {
		t.Errorf("FormatPlanStep = %q, want %q", got, wantStep)
	}

	wantStage := "READ\n$1:user_id, $2:day\nFROM demo.analytics.events\n\nCOMPUTE\n$3 := CAST($2 AS STRING)"
	if got := FormatStageSteps(st); got != wantStage {
		t.Errorf("FormatStageSteps = %q, want %q", got, wantStage)
	}

	if got := FormatPlanStep(plan.Step{Kind: "LIMIT"}); got != "LIMIT" {
		t.Errorf("FormatPlanStep(no substeps) = %q, want %q", got, "LIMIT")
	}

	if got := FormatStepText("", "x := 1"); got != "x := 1" {
		t.Errorf("FormatStepText(no kind) = %q, want %q", got, "x := 1")
	}

	empty, _ := pl.Stage(1)
	if got := FormatStageSteps(empty); got != "" {
		t.Errorf("FormatStageSteps(empty) = %q, want empty", got)
	}

	sr := NewStepRender(pl, nil)

	if got := sr.FormatStep(0, 1, false); got != wantStep {
		t.Errorf("StepRender.FormatStep($n) = %q, want %q", got, wantStep)
	}

	namedStep := sr.FormatStep(0, 1, true)
	if !strings.HasPrefix(namedStep, "COMPUTE\n") || !strings.Contains(namedStep, "day") {
		t.Errorf("StepRender.FormatStep(Names) = %q, want COMPUTE with resolved column name", namedStep)
	}

	namedStage := sr.FormatStageSteps(0, true)
	if !strings.HasPrefix(namedStage, "READ\n") || !strings.Contains(namedStage, "\n\nCOMPUTE\n") || !strings.Contains(namedStage, "day") {
		t.Errorf("StepRender.FormatStageSteps(Names) = %q, want READ + blank line + COMPUTE with names", namedStage)
	}

	// Nil and out-of-range controls.
	var nilSR *StepRender
	if got := nilSR.FormatStep(0, 0, true); got != "" {
		t.Errorf("nil StepRender.FormatStep = %q, want empty", got)
	}

	if got := sr.FormatStep(0, 99, true); got != "" {
		t.Errorf("out-of-range StepRender.FormatStep = %q, want empty", got)
	}

	if got := sr.FormatStageSteps(99, true); got != "" {
		t.Errorf("unknown stage StepRender.FormatStageSteps = %q, want empty", got)
	}
}
