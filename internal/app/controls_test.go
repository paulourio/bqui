package app

import (
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func TestControlsFor(t *testing.T) {
	job := &bq.JobRef{Project: "p", JobID: "j"}
	run := func(kind string, st RunState, j *bq.JobRef) *RunSnapshot {
		return &RunSnapshot{Kind: kind, State: st, Job: j}
	}
	// planned is a run whose job reported a query plan.
	planned := func(kind string, st RunState) *RunSnapshot {
		return &RunSnapshot{Kind: kind, State: st, Job: job, Stages: 3}
	}

	tests := []struct {
		name string
		in   ControlInputs
		want Controls
	}{
		{"no run", ControlInputs{}, Controls{Run: true, Format: true}},
		{"query running, no job yet", ControlInputs{Run: run(RunKindQuery, RunRunning, nil)}, Controls{Stop: true, Format: true, JobPlan: true, JobInfo: true}},
		{"query running", ControlInputs{Run: run(RunKindQuery, RunRunning, job)}, Controls{Stop: true, Format: true, JobPlan: true, JobInfo: true}},
		{"query fetching", ControlInputs{Run: run(RunKindQuery, RunFetching, job)}, Controls{Stop: true, Format: true, JobPlan: true, JobInfo: true}},
		{"query done", ControlInputs{Run: planned(RunKindQuery, RunDone)}, Controls{Run: true, Format: true, JobPlan: true, JobInfo: true}},
		// A cache hit or a metadata-only statement: a job without a plan.
		{"query done without a plan", ControlInputs{Run: run(RunKindQuery, RunDone, job)}, Controls{Run: true, Format: true, JobInfo: true}},
		{"query failed with job", ControlInputs{Run: planned(RunKindQuery, RunFailed)}, Controls{Run: true, Format: true, JobPlan: true, JobInfo: true}},
		{"query failed before a plan", ControlInputs{Run: run(RunKindQuery, RunFailed, job)}, Controls{Run: true, Format: true, JobInfo: true}},
		{"query failed without job", ControlInputs{Run: run(RunKindQuery, RunFailed, nil)}, Controls{Run: true, Format: true}},
		{"query cancelled", ControlInputs{Run: planned(RunKindQuery, RunCancelled)}, Controls{Run: true, Format: true, JobPlan: true, JobInfo: true}},
		{"query cancelled before a plan", ControlInputs{Run: run(RunKindQuery, RunCancelled, job)}, Controls{Run: true, Format: true, JobInfo: true}},
		{"preview running", ControlInputs{Run: run(RunKindPreview, RunRunning, nil)}, Controls{Run: true, Stop: true, Format: true}},
		{"preview fetching", ControlInputs{Run: run(RunKindPreview, RunFetching, nil)}, Controls{Run: true, Stop: true, Format: true}},
		{"preview done", ControlInputs{Run: run(RunKindPreview, RunDone, nil)}, Controls{Run: true, Format: true}},
		// A reopened job is finished: its plan is known once it loads.
		{"reopened job loading", ControlInputs{Run: run(RunKindJob, RunRunning, nil)}, Controls{Run: true, Stop: true, Format: true, JobInfo: true}},
		{"reopened job fetching", ControlInputs{Run: planned(RunKindJob, RunFetching)}, Controls{Run: true, Stop: true, Format: true, JobPlan: true, JobInfo: true}},
		{"reopened job done", ControlInputs{Run: planned(RunKindJob, RunDone)}, Controls{Run: true, Format: true, JobPlan: true, JobInfo: true}},
		{"reopened job without a plan", ControlInputs{Run: run(RunKindJob, RunDone, job)}, Controls{Run: true, Format: true, JobInfo: true}},
		{"export, no run", ControlInputs{Exporting: true}, Controls{Run: true, Stop: true, Format: true}},
		{"syntax error", ControlInputs{SyntaxError: true}, Controls{Run: true}},
		{"draft", ControlInputs{Draft: true}, Controls{Run: true, Format: true, JobInfo: true}},
		{"draft over a preview", ControlInputs{Draft: true, Run: run(RunKindPreview, RunDone, nil)}, Controls{Run: true, Format: true, JobInfo: true}},
		{"draft over a query", ControlInputs{Draft: true, Run: planned(RunKindQuery, RunDone)}, Controls{Run: true, Format: true, JobPlan: true, JobInfo: true}},
		{"draft with a syntax error", ControlInputs{Draft: true, SyntaxError: true}, Controls{Run: true, JobInfo: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.want.Edit = true // no file here is locked (TestControlsLocked)
			if got := ControlsFor(tt.in); got != tt.want {
				t.Errorf("ControlsFor = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestControlsLocked: a locked file turns off Format and the commands
// that change the editor text; an unlocked one keeps them, with or
// without a syntax error.
func TestControlsLocked(t *testing.T) {
	if c := ControlsFor(ControlInputs{Locked: true}); c.Format || c.Edit || !c.Run {
		t.Errorf("locked: %+v, want Format and Edit off, Run on", c)
	}

	if c := ControlsFor(ControlInputs{}); !c.Format || !c.Edit {
		t.Errorf("unlocked: %+v, want Format and Edit on", c)
	}

	if c := ControlsFor(ControlInputs{SyntaxError: true}); c.Format || !c.Edit {
		t.Errorf("unlocked with a syntax error: %+v, want Format off, Edit on", c)
	}
}
