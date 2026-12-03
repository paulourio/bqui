//go:build darwin

package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// failingSorter is a server tier whose sort cannot start.
type failingSorter struct{ testSorter }

func (*failingSorter) ResortBase() (app.ResortRequest, error) {
	return app.ResortRequest{}, errors.New("googleapi: Error 403: Access Denied: Project p: denied, accessDenied")
}

func (*failingSorter) ProbeTable(context.Context, bq.TableRef) (app.TableProbe, error) {
	return app.TableProbe{}, nil
}

// A server sort that fails is an error: in the main window it opens the
// banner with the BigQuery title; a pane without Fail still says why.
func TestServerSortFailureIsError(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		p := s.Results
		p.Server = &failingSorter{}
		p.snap.Job = &bq.JobRef{Project: app.FakeProject, JobID: "job_1"}
		p.snap.ResultTable = &bq.TableRef{Project: app.FakeProject, Dataset: "_tmp", Table: "anon"}
		p.startServerSort(results.SortKey{Col: 0, Desc: true, On: true})

		if m := s.Message(); m.Level != app.StatusError || !strings.HasPrefix(m.Text, "Could not sort on the server: Permission denied") ||
			!p.Banner.Visible() {
			t.Errorf("main window: bar %+v, banner %v", m, p.Banner.Visible())
		}

		var got string

		bare := newResultsPane(s.main)
		keepView(bare.View)
		bare.Notify = func(msg string) { got = msg }
		bare.fail("Could not sort on the server", errors.New("boom"))

		if got != "Could not sort on the server: boom" {
			t.Errorf("without Fail: %q", got)
		}
	})
}
