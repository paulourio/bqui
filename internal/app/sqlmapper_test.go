package app

import (
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/sqlmap"
)

func fixtureJob(t *testing.T) *bigquery.Job {
	t.Helper()

	data, err := os.ReadFile("fixtures/plan.job.json")
	if err != nil {
		t.Fatal(err)
	}

	var j bigquery.Job
	if err := json.Unmarshal(data, &j); err != nil {
		t.Fatal(err)
	}

	return &j
}

func TestStatementSQL(t *testing.T) {
	t.Parallel()

	j := &bigquery.Job{
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: "SELECT 1; SELECT 2"}},
		Statistics: &bigquery.JobStatistics{ScriptStatistics: &bigquery.ScriptStatistics{
			StackFrames: []*bigquery.ScriptStackFrame{{Text: "SELECT 2"}},
		}},
	}

	if got := StatementSQL(j); got != "SELECT 2" {
		t.Errorf("child job = %q, want its stack frame", got)
	}

	j.Statistics = nil
	if got := StatementSQL(j); got != "SELECT 1; SELECT 2" {
		t.Errorf("plain job = %q", got)
	}

	if StatementSQL(nil) != "" {
		t.Error("nil job")
	}
}

func TestPlanKey(t *testing.T) {
	t.Parallel()

	j := fixtureJob(t)
	a, b := plan.FromJob(j), plan.FromJob(j)

	if PlanKey(a) != PlanKey(b) || PlanKey(a) == 0 {
		t.Error("the same plan keys differently")
	}

	b.Stages[3].Steps[0].Substeps = append(b.Stages[3].Steps[0].Substeps, "more")
	if PlanKey(a) == PlanKey(b) {
		t.Error("a changed plan keys the same")
	}
}

// queue is a fake main thread: posted callbacks wait until drained.
type queue struct {
	mu sync.Mutex
	fs []func()
	ch chan struct{}
}

func newQueue() *queue { return &queue{ch: make(chan struct{}, 64)} }

func (q *queue) post(f func()) {
	q.mu.Lock()
	q.fs = append(q.fs, f)
	q.mu.Unlock()
	q.ch <- struct{}{}
}

// wait runs posted callbacks until n have been posted.
func (q *queue) wait(t *testing.T, n int) {
	t.Helper()

	for range n {
		select {
		case <-q.ch:
		case <-time.After(10 * time.Second):
			t.Fatal("no result")
		}
	}

	q.mu.Lock()
	fs := q.fs
	q.fs = nil
	q.mu.Unlock()

	for _, f := range fs {
		f()
	}
}

func TestSQLMapperFixture(t *testing.T) {
	t.Parallel()

	j := fixtureJob(t)
	p := plan.FromJob(j)
	sql := StatementSQL(j)
	q := newQueue()
	m := NewSQLMapper(q.post, nil)

	var got *sqlmap.Map

	m.Map(sql, p, func(r *sqlmap.Map) { got = r })
	q.wait(t, 1)

	want, err := sqlmap.Build(t.Context(), sql, p)
	if err != nil || got == nil {
		t.Fatalf("Build: %v, got %v", err, got)
	}

	for _, s := range p.Stages {
		if g, w := len(got.Stage(s.ID).Boxes), len(want.Stage(s.ID).Boxes); g != w {
			t.Errorf("stage %d: %d boxes, want %d", s.ID, g, w)
		}
	}

	// The same statement again reuses its index.
	m.Map(sql, p, func(r *sqlmap.Map) { got = r })
	q.wait(t, 1)

	if m.indexed != 1 {
		t.Errorf("indexed %d times, want 1", m.indexed)
	}
}

// settle waits until the worker is idle, then runs whatever it posted.
func settle(t *testing.T, m *SQLMapper, q *queue) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)

	for {
		m.mu.Lock()
		idle := !m.running
		m.mu.Unlock()

		if idle {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("the worker does not stop")
		}

		time.Sleep(time.Millisecond)
	}

	q.mu.Lock()
	n := len(q.fs)
	q.mu.Unlock()
	q.wait(t, n)
}

// TestSQLMapperLatestWins: only the last request's callback runs.
func TestSQLMapperLatestWins(t *testing.T) {
	t.Parallel()

	q := newQueue()
	m := NewSQLMapper(q.post, nil)

	var calls []string

	for _, s := range []string{"SELECT 1", "SELECT 2", "SELECT 3"} {
		m.Map(s, nil, func(*sqlmap.Map) { calls = append(calls, s) })
	}

	settle(t, m, q)

	if len(calls) != 1 || calls[0] != "SELECT 3" {
		t.Errorf("callbacks = %q, want only SELECT 3", calls)
	}

	m.Map("SELECT 4", nil, func(*sqlmap.Map) { calls = append(calls, "SELECT 4") })
	m.Cancel()
	settle(t, m, q)

	if len(calls) != 1 {
		t.Errorf("a cancelled request called back: %q", calls)
	}
}

// TestSQLMapperCache crosses MaxMappedDocs: the least recent index goes.
func TestSQLMapperCache(t *testing.T) {
	t.Parallel()

	q := newQueue()
	m := NewSQLMapper(q.post, nil)

	for i := range MaxMappedDocs + 1 {
		m.Map("SELECT "+strings.Repeat("1+", i)+"1", nil, func(*sqlmap.Map) {})
		q.wait(t, 1)
	}

	if len(m.docs) != MaxMappedDocs || m.indexed != MaxMappedDocs+1 {
		t.Fatalf("docs %d indexed %d", len(m.docs), m.indexed)
	}

	m.Map("SELECT 1", nil, func(*sqlmap.Map) {}) // evicted: indexed again
	q.wait(t, 1)

	m.Map("SELECT "+strings.Repeat("1+", MaxMappedDocs)+"1", nil, func(*sqlmap.Map) {}) // kept
	q.wait(t, 1)

	if m.indexed != MaxMappedDocs+2 {
		t.Errorf("indexed %d, want %d", m.indexed, MaxMappedDocs+2)
	}
}

func TestSQLMapperNotes(t *testing.T) {
	t.Parallel()

	q := newQueue()
	m := NewSQLMapper(q.post, slog.New(slog.DiscardHandler))

	var note string

	m.Map("SELECT 1; SELECT 2", nil, func(r *sqlmap.Map) { note = r.Note })
	q.wait(t, 1)

	if note != sqlmap.NoteNotOne {
		t.Errorf("script note = %q", note)
	}

	j := fixtureJob(t)
	m.timeout = 0

	m.Map(StatementSQL(j), plan.FromJob(j), func(r *sqlmap.Map) { note = r.Note })
	q.wait(t, 1)

	if note != NoteTimeout {
		t.Errorf("timeout note = %q", note)
	}
}
