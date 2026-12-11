//go:build darwin

package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// listedJobs lists n finished statements without plans and serves their
// jobs once gate opens, counting the reads at once and in all.
type listedJobs struct {
	n    int
	gate chan struct{}

	mu             sync.Mutex
	gets, now, max int
}

func (b *listedJobs) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	start, _ := strconv.Atoi(f.PageToken)
	end := min(start+f.Limit, b.n)
	page := &bq.JobPage{}

	for i := start; i < end; i++ { // newest first
		id := fmt.Sprintf("c%d", b.n-1-i)
		page.Jobs = append(page.Jobs, &bigquery.JobListJobs{
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: id},
			State:        "DONE",
			Statistics:   &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SELECT"}},
		})
	}

	if end < b.n {
		page.NextPageToken = strconv.Itoa(end)
	}

	return page, nil
}

func (b *listedJobs) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	b.mu.Lock()
	b.gets++
	b.now++
	b.max = max(b.max, b.now)
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		b.now--
		b.mu.Unlock()
	}()

	select {
	case <-b.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	return &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: "p", JobId: ref.JobID},
		Status:       &bigquery.JobStatus{State: "DONE"},
		Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
			QueryPlan: []*bigquery.ExplainQueryStage{{Status: "COMPLETE"}},
		}},
	}, nil
}

func (*listedJobs) CancelJob(context.Context, bq.JobRef) error { return nil }

func (b *listedJobs) counts() (gets, peak int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.gets, b.max
}

// stubPickHost records what the job tree asks of its window.
type stubPickHost struct{ details stageDetails }

func (*stubPickHost) detachShown() *parked                    { return nil }
func (*stubPickHost) showHeld(*parked)                        {}
func (*stubPickHost) openChild(bq.JobRef) (*app.Run, func())  { return nil, nil }
func (*stubPickHost) showChild(*app.Run, func())              {}
func (*stubPickHost) showPast(*app.Run, func(), string, bool) {}
func (h *stubPickHost) showListing(_ *bigquery.Job, _ app.Script, _ string, d stageDetails, _ listingView) {
	h.details = d
}
func (*stubPickHost) showGroupInfo([]app.Section)                 {}
func (*stubPickHost) hideListing()                                {}
func (*stubPickHost) openWindow(*app.Run, bq.JobRef)              {}
func (*stubPickHost) copyJSON(bq.JobRef)                          {}
func (*stubPickHost) focusLineage(*app.Statement, string, int)    {}
func (*stubPickHost) goToStatement(app.Statement, string, int)    {}
func (*stubPickHost) revealStatement(*app.Statement, string, int) {}
func (*stubPickHost) tintStatement(*app.Statement, string, int)   {}
func (*stubPickHost) main(fn func())                              { objc.Main(fn) }

// The listing reads at most statementFetchers jobs at once and the first
// maxStatementDetails statements only; past them its Stages cell says
// why. A script of exactly maxStatementDetails statements is read whole
// (the control).
func TestPrefetchBounds(t *testing.T) {
	for _, n := range []int{maxStatementDetails, maxStatementDetails + 1} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			be := &listedJobs{n: n, gate: make(chan struct{})}
			store := app.NewScriptStore(be, app.NewJobCache(app.MaxCachedJobs, app.MaxJobCacheBytes))
			host := &stubPickHost{}

			var p *jobPick

			onMain(t, func() {
				p = &jobPick{host: host, store: store, picked: -1}
				p.list = newJobList(p.userPick)
				keepView(p.list.View)

				sc, err := store.Script(context.Background(), bq.JobRef{Project: "p", JobID: "parent"}, true, int64(n))
				if err != nil {
					t.Fatal(err)
				}

				p.run = &app.Run{}
				p.snap.Job = &bq.JobRef{Project: "p", JobID: "parent"}
				p.parent = &bigquery.Job{Statistics: &bigquery.JobStatistics{NumChildJobs: int64(n)}}
				p.script = sc
				p.show()
			})

			waitMain(t, "four reads in flight", func() bool { _, peak := be.counts(); return peak == statementFetchers })
			close(be.gate)
			if !waitFor(20*time.Second, func() bool {
				var done bool

				onMain(t, func() {
					gets, _ := be.counts()
					done = gets == min(n, maxStatementDetails) && p.fetching == 0
				})

				return done
			}) {
				onMain(t, func() {
					gets, peak := be.counts()
					t.Fatalf("reads %d (peak %d), fetching %d, pending %d, stages %d", gets, peak, p.fetching, len(p.details.Pending), len(p.details.Stages))
				})
			}

			if _, peak := be.counts(); peak != statementFetchers {
				t.Errorf("%d reads at once, want %d", peak, statementFetchers)
			}

			onMain(t, func() {
				rows := &statementRows{script: p.script, stages: host.details.Stages, pending: host.details.Pending, limit: host.details.Limit}
				last := &p.script.Statements[n-1]
				text, tip := rows.stagesText(last)

				if n > maxStatementDetails {
					if text != stagesUnknown || !strings.Contains(tip, strconv.Itoa(maxStatementDetails)) {
						t.Errorf("statement %d past the bound: %q (%q)", n, text, tip)
					}
				} else if text != "1" {
					t.Errorf("statement %d: %q, want 1", n, text)
				}
			})
		})
	}
}
