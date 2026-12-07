package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

func cacheRef(i int) bq.JobRef {
	return bq.JobRef{Project: "p", JobID: "j" + strconv.Itoa(i), Location: "US"}
}

// sizedJob is a job in state whose JSON is n bytes (n ≥ 200).
func sizedJob(state string, n int) *bigquery.Job {
	j := &bigquery.Job{
		Status:        &bigquery.JobStatus{State: state},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: "q"}},
	}
	j.Configuration.Query.Query = strings.Repeat("q", n-int(jobBytes(j))+1)

	return j
}

// A job's size counts all it holds: a large schema, timeline and
// referenced tables weigh as much as their JSON, so such a job can be
// over the budget even with a short query.
func TestJobBytesCountsEverything(t *testing.T) {
	j := sizedJob("DONE", 2000)
	j.Statistics = &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{Schema: &bigquery.TableSchema{}}}

	for i := range 3000 {
		j.Statistics.Query.Schema.Fields = append(j.Statistics.Query.Schema.Fields,
			&bigquery.TableFieldSchema{Name: "column_" + strconv.Itoa(i), Type: "STRING"})
	}

	for i := range 500 {
		j.Statistics.Query.ReferencedTables = append(j.Statistics.Query.ReferencedTables,
			&bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "t" + strconv.Itoa(i)})
	}

	for i := range 2000 {
		j.Statistics.Query.Timeline = append(j.Statistics.Query.Timeline, &bigquery.QueryTimelineSample{ElapsedMs: int64(i)})
	}

	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}

	if n := jobBytes(j); n < int64(len(b)) {
		t.Errorf("jobBytes %d under the job's %d bytes of JSON", n, len(b))
	}

	// Over a budget its query alone would fit; a budget at its size keeps
	// it (the control).
	c := NewJobCache(10, int64(len(b))-1)
	c.Put(cacheRef(0), j)

	if _, ok := c.Get(cacheRef(0)); ok {
		t.Error("a job over the budget was kept")
	}

	c = NewJobCache(10, int64(len(b)))
	c.Put(cacheRef(0), j)

	if _, ok := c.Get(cacheRef(0)); !ok {
		t.Error("a job at the budget was not kept")
	}
}

func TestJobCacheBounds(t *testing.T) {
	// By count: the least recently used leaves first.
	c := NewJobCache(3, 1<<20)
	for i := range 3 {
		c.Put(cacheRef(i), sizedJob("DONE", 2000))
	}

	c.Get(cacheRef(0)) // 1 is now the oldest
	c.Put(cacheRef(3), sizedJob("DONE", 2000))

	if _, ok := c.Get(cacheRef(1)); ok || c.Len() != 3 {
		t.Errorf("count: 1 kept, %d jobs", c.Len())
	}

	for _, i := range []int{0, 2, 3} {
		if _, ok := c.Get(cacheRef(i)); !ok {
			t.Errorf("count: %d evicted", i)
		}
	}

	// By bytes: a job at the budget is kept alone, one over it never.
	c = NewJobCache(10, 10_000)
	c.Put(cacheRef(0), sizedJob("DONE", 10_000))

	if _, ok := c.Get(cacheRef(0)); !ok {
		t.Error("a job at the budget was not kept")
	}

	c.Put(cacheRef(1), sizedJob("DONE", 10_001))

	if _, ok := c.Get(cacheRef(1)); ok {
		t.Error("a job over the budget was kept")
	}

	c.Put(cacheRef(2), sizedJob("DONE", 4000))
	c.Put(cacheRef(3), sizedJob("DONE", 6000)) // 10,000 with 2: 0 leaves

	if _, ok := c.Get(cacheRef(0)); ok {
		t.Error("bytes: the oldest stayed over the budget")
	}

	if c.Len() != 2 {
		t.Errorf("bytes: %d jobs, want 2", c.Len())
	}

	// Only DONE jobs: a running job's answer still changes.
	c.Put(cacheRef(9), sizedJob("RUNNING", 2000))

	if _, ok := c.Get(cacheRef(9)); ok {
		t.Error("a RUNNING job was kept")
	}

	var nilCache *JobCache
	nilCache.Put(cacheRef(0), sizedJob("DONE", 2000))

	if _, ok := nilCache.Get(cacheRef(0)); ok {
		t.Error("a nil cache returned a job")
	}
}

// countingJobs counts a backend's requests.
type countingJobs struct {
	*childJobs

	mu         sync.Mutex
	gets, list int
	job        *bigquery.Job
}

func (c *countingJobs) GetJob(context.Context, bq.JobRef) (*bigquery.Job, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.gets++

	return c.job, nil
}

func (c *countingJobs) ListJobs(ctx context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.list++

	return c.childJobs.ListJobs(ctx, f)
}

func TestScriptStoreFinalOnly(t *testing.T) {
	be := &countingJobs{childJobs: scriptChildren(4), job: sizedJob("DONE", 2000)}
	s := NewScriptStore(be, NewJobCache(MaxCachedJobs, MaxJobCacheBytes))
	ctx := context.Background()

	// A running script is listed again each time.
	for range 2 {
		if sc, err := s.Script(ctx, runRef, false, 4); err != nil || len(sc.Statements) != 4 {
			t.Fatalf("running: %d, %v", len(sc.Statements), err)
		}
	}

	if _, ok := s.Cached(runRef); ok || be.list != 2 {
		t.Errorf("running script cached (%d lists)", be.list)
	}

	// A final one is kept.
	for range 2 {
		if _, err := s.Script(ctx, runRef, true, 4); err != nil {
			t.Fatal(err)
		}
	}

	if sc, ok := s.Cached(runRef); !ok || len(sc.Statements) != 4 || be.list != 3 {
		t.Errorf("final script: cached %v, %d lists", ok, be.list)
	}

	// Job: one request, then the cache.
	for range 3 {
		if _, err := s.Job(ctx, cacheRef(1)); err != nil {
			t.Fatal(err)
		}
	}

	if be.gets != 1 {
		t.Errorf("Job made %d requests", be.gets)
	}

	// Concurrent use (run with -race).
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 20 {
				_, _ = s.Script(ctx, bq.JobRef{Project: "p", JobID: "parent"}, i%2 == 0, 4)
				_, _ = s.Job(ctx, cacheRef(g*100+i))
				s.Cached(runRef)
			}
		})
	}

	wg.Wait()
}

// Stage counts of DONE jobs read once are kept, up to MaxStageCounts:
// at the bound the table starts over; a RUNNING job's is not kept.
func TestScriptStoreStageCounts(t *testing.T) {
	be := &countingJobs{childJobs: scriptChildren(1), job: sizedJob("DONE", 500)}
	s := NewScriptStore(be, nil)
	ctx := context.Background()

	for i := range MaxStageCounts {
		if _, err := s.Job(ctx, cacheRef(i)); err != nil {
			t.Fatal(err)
		}
	}

	if _, ok := s.StageCount(cacheRef(0)); !ok {
		t.Error("at the bound: the first count was dropped")
	}

	if _, err := s.Job(ctx, cacheRef(MaxStageCounts)); err != nil {
		t.Fatal(err)
	}

	if _, ok := s.StageCount(cacheRef(0)); ok {
		t.Error("past the bound: the table did not start over")
	}

	if _, ok := s.StageCount(cacheRef(MaxStageCounts)); !ok {
		t.Error("past the bound: the newest count was not kept")
	}

	be.job = sizedJob("RUNNING", 500)
	if _, err := s.Job(ctx, cacheRef(-1)); err != nil {
		t.Fatal(err)
	}

	if _, ok := s.StageCount(cacheRef(-1)); ok {
		t.Error("a running job's count was kept")
	}
}

func TestScriptStoreBytes(t *testing.T) {
	be := &countingJobs{childJobs: scriptChildren(2)}
	one := scriptBytes(Script{Statements: []Statement{{Text: "SELECT 0"}, {Text: "SELECT 1"}}})

	// A budget of exactly one listing keeps it; one byte less does not.
	for _, tc := range []struct {
		budget int64
		kept   bool
	}{{one, true}, {one - 1, false}} {
		s := newScriptStore(be, nil, MaxCachedScripts, tc.budget)
		if _, err := s.Script(context.Background(), runRef, true, 2); err != nil {
			t.Fatal(err)
		}

		if _, ok := s.Cached(runRef); ok != tc.kept {
			t.Errorf("budget %d (listing %d): kept %v", tc.budget, one, ok)
		}
	}

	// By count.
	s := newScriptStore(be, nil, 1, MaxScriptCacheBytes)
	s.keep(Script{Parent: cacheRef(1)})
	s.keep(Script{Parent: cacheRef(2)})

	if _, ok := s.Cached(cacheRef(1)); ok {
		t.Error("count: the oldest script stayed")
	}
}

// openJobBackend serves one DONE or RUNNING job and counts GetJob.
type openJobBackend struct {
	JobsBackend

	gets int
	job  *bigquery.Job
}

func (b *openJobBackend) GetJob(context.Context, bq.JobRef) (*bigquery.Job, error) {
	b.gets++

	return b.job, nil
}

func TestOpenJobUsesCache(t *testing.T) {
	for _, state := range []string{"DONE", "RUNNING"} {
		job := &bigquery.Job{
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "ddl"},
			Status:       &bigquery.JobStatus{State: state},
			Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
				StatementType: "CREATE_TABLE", DdlOperationPerformed: "CREATE",
				DdlTargetTable: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "t"},
			}},
		}
		be := &openJobBackend{job: job}
		rn := NewRunner(RunnerOptions{Jobs: be, JobCache: NewJobCache(MaxCachedJobs, MaxJobCacheBytes), Post: func(f func()) { f() }})

		for range 2 {
			r := rn.OpenJob(bq.JobRef{Project: "p", JobID: "ddl"})
			<-r.Done()
			r.Release()
		}

		want := 1
		if state == "RUNNING" {
			want = 2
		}

		if be.gets != want {
			t.Errorf("%s: %d GetJob calls, want %d", state, be.gets, want)
		}
	}
}
