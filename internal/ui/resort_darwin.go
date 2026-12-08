//go:build darwin

package ui

import (
	"context"
	"errors"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
)

// resultsSorter gives the results pane the server sort tier: sort jobs run
// in the billing project with the open query's byte limit and labels, and
// Runs lists them with the query they re-sort.
type resultsSorter struct{ s *Shell }

var (
	_ ServerSorter  = resultsSorter{}
	_ ColumnDeriver = resultsSorter{}
)

func (rs resultsSorter) ProbeTable(ctx context.Context, ref bq.TableRef) (app.TableProbe, error) {
	return rs.s.Runner.ProbeTable(ctx, ref)
}

func (rs resultsSorter) DeriveBase() (app.DeriveRequest, error) {
	base, err := rs.ResortBase()
	if err != nil {
		return app.DeriveRequest{}, err
	}

	return app.DeriveRequest{
		Project: base.Project, MaxBytesBilled: base.MaxBytesBilled, Labels: base.Labels,
	}, nil
}

func (rs resultsSorter) PrepareDerive(ctx context.Context, req app.DeriveRequest) (bq.QueryRequest, error) {
	return rs.s.Runner.PrepareDerive(ctx, req)
}

func (rs resultsSorter) StartDerive(base *app.Run, q bq.QueryRequest) *app.Run {
	return rs.StartResort(base, q)
}

func (rs resultsSorter) ResortBase() (app.ResortRequest, error) {
	s := rs.s
	if s.settings.BillingProject == "" {
		return app.ResortRequest{}, errors.New("choose a billing project in the status bar first")
	}

	req := bq.QueryRequest{Project: s.settings.BillingProject}
	app.ApplyPreferences(s.settings.Prefs, &req)

	if err := s.applyConfig(&req); err != nil {
		return app.ResortRequest{}, err
	}

	return app.ResortRequest{Project: req.Project, MaxBytesBilled: req.MaxBytesBilled, Labels: req.Labels}, nil
}

func (rs resultsSorter) PrepareResort(ctx context.Context, req app.ResortRequest) (bq.QueryRequest, error) {
	return rs.s.Runner.PrepareResort(ctx, req)
}

// StartResort starts the sort job and, when base ran from a query file,
// records the job under that file before any of its updates arrive.
func (rs resultsSorter) StartResort(base *app.Run, q bq.QueryRequest) *app.Run {
	s := rs.s
	run := s.Runner.Start(q)

	if id := s.resultsFileOf(base.Snapshot().ID); id != "" {
		if s.runFiles == nil {
			s.runFiles = map[int]string{}
		}

		s.runFiles[run.Snapshot().ID] = id
	}

	return run
}
