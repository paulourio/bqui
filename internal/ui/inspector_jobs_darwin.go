//go:build darwin

package ui

import (
	"context"
	"errors"

	"github.com/paulourio/bqui/internal/bq"
)

// jobContext cancels the previous job fetch and returns the context of
// the next one, so at most one jobs.get of the inspector is in flight: a
// superseded fetch would otherwise run to its timeout, one per row while
// ↓ is held in History. Main thread only.
func (p *InspectorPane) jobContext() context.Context {
	if p.jobCancel != nil {
		p.jobCancel()
	}

	ctx, cancel := context.WithCancel(context.Background())
	p.jobCancel = cancel

	return ctx
}

// ShowsJob reports whether the inspector still shows job ref, loading or
// loaded: nothing else was shown since and its load did not fail. A
// re-click in History or Runs does nothing then, as in the JSON view;
// after a failed load it fetches the job again. The location is not
// compared. Main thread only.
func (p *InspectorPane) ShowsJob(ref bq.JobRef) bool {
	j := p.job

	return j != nil && j.gen == p.gen && j.ref.Project == ref.Project && j.ref.JobID == ref.JobID &&
		!errors.Is(j.err, errJobFailed)
}

// Generation counts what the inspector has shown; each Show* bumps it
// (smoke checks).
func (p *InspectorPane) Generation() uint64 { return p.gen }

// reshowJob shows row i's job again on a click on the selected row,
// unless the inspector still shows it.
func (p *HistoryPane) reshowJob(i int) {
	if r, ok := p.row(i); ok && r.Ref.JobID != "" && !p.s.Inspector.ShowsJob(r.Ref) {
		p.s.Inspector.ShowJob(r.Ref)
	}
}

// reshow shows run i's job again on a click on the selected row, unless
// the inspector still shows it.
func (p *RunsPane) reshow(i int) {
	r, ok := p.run(i)
	if !ok || r.JobID == "" {
		return
	}

	if ref := (bq.JobRef{Project: r.Project, JobID: r.JobID, Location: r.Location}); !p.s.Inspector.ShowsJob(ref) {
		p.s.Inspector.ShowJob(ref)
	}
}

// JobLoaded reports whether the inspector shows a job whose load ended,
// loaded or failed (smoke checks).
func (p *InspectorPane) JobLoaded() bool {
	return p.job != nil && p.job.gen == p.gen && !errors.Is(p.job.err, errJobLoading)
}
