package app

import (
	"context"
	"testing"
	"time"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

type lookupBackend struct {
	FakeBackend
	requested chan struct{}
	cancelled chan bq.JobRef
}

func (be *lookupBackend) GetJob(_ context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	return &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: ref.Project, JobId: ref.JobID},
		Status:       &bigquery.JobStatus{State: "RUNNING"},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
			DestinationTable: &bigquery.TableReference{ProjectId: "example", DatasetId: "sample", TableId: "results"},
		}},
	}, nil
}

func (be *lookupBackend) ResultPageRaw(ctx context.Context, _ bq.JobRef, _ string, _ int64) (*bq.RawPage, error) {
	close(be.requested)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (be *lookupBackend) CancelJob(_ context.Context, ref bq.JobRef) error {
	be.cancelled <- ref
	return nil
}

func TestOpenJobNeverCancelsRemoteQuery(t *testing.T) {
	for _, via := range []string{"last-owner", "close", "quit"} {
		t.Run(via, func(t *testing.T) {
			be := &lookupBackend{requested: make(chan struct{}), cancelled: make(chan bq.JobRef, 2)}
			stops := &StopTracker{}
			rn := NewRunner(RunnerOptions{
				Backend: be, Jobs: be, Stops: stops, Post: func(f func()) { f() }, SpillDir: t.TempDir(),
			})
			ref := bq.JobRef{Project: "example", JobID: "started-outside", Location: "US"}
			r := rn.OpenJob(ref)
			select {
			case <-be.requested:
			case <-time.After(3 * time.Second):
				t.Fatal("did not begin to load results")
			}
			if via == "quit" {
				stops.BeginQuit()
			}
			if via == "last-owner" {
				r.Release()
				select {
				case <-r.closed:
				case <-time.After(5 * time.Second):
					t.Fatal("run did not close")
				}
			} else {
				r.Close()
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := stops.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case id := <-be.cancelled:
				t.Errorf("looking up results sent a remote CancelJob for %s", id.JobID)
			default:
			}
		})
	}
}
