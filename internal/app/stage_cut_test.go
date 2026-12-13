package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/plan"
)

// TestStageSectionsShowPlanCuts checks that a plan the caps cut says so in
// a stage's details, and that an uncut plan adds no Plan section.
func TestStageSectionsShowPlanCuts(t *testing.T) {
	st := plan.Stage{ID: 1, Name: "S00: Input"}

	cut := &plan.Plan{Stages: []plan.Stage{st}, CutStages: 3, CutInputs: 2, CutInsights: 1}

	var got string

	for _, sec := range StageSections(cut, st, nil) {
		if sec.Title == "Plan" {
			for _, r := range sec.Rows {
				got = r.Key + ": " + r.Value
			}
		}
	}

	want := "Not shown: 3 stages, 2 stage inputs, 1 performance insights past bqui's limits"
	if got != want {
		t.Errorf("cut plan note = %q, want %q", got, want)
	}

	for _, sec := range StageSections(&plan.Plan{Stages: []plan.Stage{st}}, st, nil) {
		if sec.Title == "Plan" {
			t.Errorf("uncut plan has a Plan section: %+v", sec)
		}
	}
}
