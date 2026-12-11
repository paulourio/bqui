package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

func TestCatalogHealthObjectTimes(t *testing.T) {
	cov := catalog.IndexCoverage{KnownProjects: 1, IndexedProjects: 1}
	covText := "1 of 1 projects, 0 of 0 datasets, 0 tables"
	at := time.Date(2026, 12, 10, 14, 3, 0, 0, time.UTC)
	copyErr := "PARTITIONS copy p.d.copy: googleapi: Error 403: Access Denied"

	st := catalog.CatalogIndexStatus{Enabled: true, Coverage: cov}
	st.ObjectTimes.CopyError, st.ObjectTimes.CopyErrorAt = copyErr, at

	svc := CatalogHealth(true, st)
	want := HealthProblem{Scope: "the INFORMATION_SCHEMA.PARTITIONS copy", At: at, Message: copyErr}
	if svc.State != HealthDegraded || svc.Detail != copyErr+" · "+covText || svc.Problem != want {
		t.Errorf("copy error: %v %q %+v", svc.State, svc.Detail, svc.Problem)
	}

	// An index error comes first.
	st.LastError = "403 forbidden"
	if svc := CatalogHealth(true, st); svc.Detail != "403 forbidden · "+covText {
		t.Errorf("index error with a copy error: %q", svc.Detail)
	}

	running := catalog.CatalogIndexStatus{Enabled: true, Coverage: cov}
	running.ObjectTimes = catalog.ObjectTimesStatus{Running: true, PairsDone: 1, PairsTotal: 3}

	if svc := CatalogHealth(true, running); svc.State != HealthOK || svc.Detail != "Reading catalog times: 1 of 3 locations · "+covText {
		t.Errorf("running: %v %q", svc.State, svc.Detail)
	}

	// Control: a zero ObjectTimes leaves the idle detail as it was.
	if svc := CatalogHealth(true, catalog.CatalogIndexStatus{Enabled: true, Coverage: cov}); svc.Detail != "Idle · "+covText {
		t.Errorf("idle: %q", svc.Detail)
	}
}

func TestCatalogStatusWith(t *testing.T) {
	older, newer := time.Unix(1000, 0), time.Unix(2000, 0)
	st := catalog.CatalogIndexStatus{}
	st.ObjectTimes.CopyError, st.ObjectTimes.CopyErrorAt = "bqlang", older

	if got := CatalogStatusWith(st, "bqui", newer).ObjectTimes; got.CopyError != "bqui" || !got.CopyErrorAt.Equal(newer) {
		t.Errorf("newer local problem: %+v", got)
	}

	st.ObjectTimes.CopyErrorAt = newer
	if got := CatalogStatusWith(st, "bqui", older).ObjectTimes; got.CopyError != "bqlang" {
		t.Errorf("older local problem won: %+v", got)
	}

	if got := CatalogStatusWith(st, "", time.Time{}); got != st {
		t.Errorf("no local problem changed the status: %+v", got)
	}

	if got := CatalogStatusWith(catalog.CatalogIndexStatus{}, "bqui", older).ObjectTimes; got.CopyError != "bqui" {
		t.Errorf("local problem alone: %+v", got)
	}
}

func TestTimesStatusText(t *testing.T) {
	for _, tc := range []struct {
		name string
		rep  catalog.ObjectTimesRefresh
		err  error
		want StatusMessage
	}{
		{"fresh", catalog.ObjectTimesRefresh{Pairs: 2, Fresh: 2}, nil, StatusMessage{}},
		{"queried", catalog.ObjectTimesRefresh{Queries: 3, Rows: 40, CopyQueried: true, CopyRows: 2, Views: 1}, nil, NewStatus(StatusInfo, "Catalog times read: 43 updates")},
		{"unavailable", catalog.ObjectTimesRefresh{}, catalog.ErrObjectTimesUnavailable, StatusMessage{}},
		{"closed", catalog.ObjectTimesRefresh{}, context.Canceled, StatusMessage{}},
		{"failed", catalog.ObjectTimesRefresh{}, errors.New("catalog: query: quota exceeded"), NewStatus(StatusWarning, "Catalog times: quota exceeded")},
	} {
		if got := TimesDoneText(tc.rep, tc.err); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}

	st := catalog.CatalogIndexStatus{}
	if TimesProgressText(st) != "" || CopyErrorText(st) != "" || CopyErrorLine(st) != (StatusMessage{}) {
		t.Error("an idle status has text")
	}

	st.ObjectTimes = catalog.ObjectTimesStatus{Running: true, PairsDone: 1, PairsTotal: 3, CopyError: "PARTITIONS copy p.d.c: denied", CopyErrorAt: time.Now()}
	if got := TimesProgressText(st); got != "Reading catalog times: 1 of 3 locations…" {
		t.Errorf("progress = %q", got)
	}

	if got := CopyErrorText(st); !strings.HasPrefix(got, "Last read failed "+st.ObjectTimes.CopyErrorAt.Local().Format("2006-01-02 15:04")+": PARTITIONS copy") {
		t.Errorf("settings text = %q", got)
	}

	if got := CopyErrorLine(st); got.Level != StatusWarning || got.Text != "Catalog times: PARTITIONS copy p.d.c: denied (Settings ▸ Catalog)" {
		t.Errorf("status line = %+v", got)
	}
}

// fakeRefresher records requests and reports a set status.
type fakeRefresher struct {
	mu     sync.Mutex
	reqs   []catalog.ObjectTimesRequest
	status catalog.CatalogIndexStatus
}

func (f *fakeRefresher) RefreshObjectTimes(_ context.Context, req catalog.ObjectTimesRequest) (catalog.ObjectTimesRefresh, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, req)

	return catalog.ObjectTimesRefresh{Pairs: 1, CopyQueried: req.PartitionsCopy != nil}, nil
}

func (f *fakeRefresher) CatalogIndexStatus() catalog.CatalogIndexStatus {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.status
}

func (f *fakeRefresher) last() catalog.ObjectTimesRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.reqs[len(f.reqs)-1]
}

// countingGetter serves the copy schema of the user's shape and counts
// calls; err fails them.
type countingGetter struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (g *countingGetter) GetTable(_ context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++

	if g.err != nil {
		return nil, g.err
	}

	return &bigquery.Table{
		TableReference:   &bigquery.TableReference{ProjectId: ref.Project, DatasetId: ref.Dataset, TableId: ref.Table},
		Location:         "EU",
		TimePartitioning: &bigquery.TimePartitioning{Type: "DAY", Field: "updated_at"},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "project_id", Type: "STRING"},
			{Name: "dataset_id", Type: "STRING"},
			{Name: "table_id", Type: "STRING"},
			{Name: "partition_id", Type: "STRING"},
			{Name: "updated_at", Type: "TIMESTAMP"},
		}},
	}, nil
}

func (g *countingGetter) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return g.calls
}

func TestObjectTimesTelescopeResolvesCopy(t *testing.T) {
	get := &countingGetter{}
	changes := 0
	ot := &ObjectTimes{Tables: get, OnChange: func() { changes++ }}
	st := &fakeRefresher{}
	in := TimesInput{CopyID: "meta.partitions", Billing: "bill", MaxBytesBilled: 1 << 30}

	var reports int

	ot.Telescope(st, in, func(catalog.ObjectTimesRefresh, error) { reports++ })(t.Context())

	c := st.last().PartitionsCopy
	if c == nil || c.Table != (catalog.TableRef{Project: "bill", Dataset: "meta", Table: "partitions"}) ||
		c.Location != "EU" || c.TimeColumn != "updated_at" || c.MaxBytesBilled != 1<<30 || reports != 1 {
		t.Fatalf("copy request = %+v (reports %d)", c, reports)
	}

	// The same setting resolves once.
	ot.Telescope(st, in, nil)(t.Context())

	if n := get.count(); n != 1 || st.last().PartitionsCopy == nil {
		t.Errorf("second open: %d lookups, copy %+v", n, st.last().PartitionsCopy)
	}

	// A changed setting resolves again.
	in.CopyID = "meta.partitions2"
	ot.Telescope(st, in, nil)(t.Context())

	if n := get.count(); n != 2 {
		t.Errorf("changed ID: %d lookups, want 2", n)
	}

	// A copy failure bqlang reports after the resolution resolves again.
	st.mu.Lock()
	st.status.ObjectTimes.CopyErrorAt = time.Now().Add(time.Minute)
	st.mu.Unlock()
	ot.Telescope(st, in, nil)(t.Context())

	if n := get.count(); n != 3 {
		t.Errorf("after a copy failure: %d lookups, want 3", n)
	}

	if changes != 0 {
		t.Errorf("OnChange ran %d times without a problem", changes)
	}
}

func TestObjectTimesTelescopeCopyProblem(t *testing.T) {
	get := &countingGetter{err: errors.New("googleapi: Error 404: Not found: Table p:d.t")}
	changes := 0
	ot := &ObjectTimes{Tables: get, OnChange: func() { changes++ }}
	st := &fakeRefresher{}

	ot.Telescope(st, TimesInput{CopyID: "p.d.t"}, nil)(t.Context())

	msg, at := ot.CopyProblem()
	if !strings.HasPrefix(msg, "PARTITIONS copy p.d.t: googleapi: Error 404") || at.IsZero() || changes != 1 {
		t.Errorf("problem = %q at %v, %d changes", msg, at, changes)
	}

	if len(st.reqs) != 1 || st.last().PartitionsCopy != nil {
		t.Errorf("the refresh did not run without the copy: %+v", st.reqs)
	}

	// Clearing the setting clears the problem.
	ot.Telescope(st, TimesInput{}, nil)(t.Context())

	if msg, _ := ot.CopyProblem(); msg != "" || changes != 2 {
		t.Errorf("cleared setting: problem %q, %d changes", msg, changes)
	}

	// Control: no copy, no lookup.
	if n := get.count(); n != 1 {
		t.Errorf("%d lookups, want 1", n)
	}
}

func TestObjectTimesTelescopeClosedSession(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	reported := false
	(&ObjectTimes{}).Telescope(&fakeRefresher{}, TimesInput{}, func(catalog.ObjectTimesRefresh, error) { reported = true })(ctx)

	if reported {
		t.Error("a closed session heard the outcome")
	}
}

func TestObjectTimesSameFailureKeepsItsTime(t *testing.T) {
	get := &countingGetter{err: errors.New("googleapi: Error 404: Not found")}
	changes := 0
	ot := &ObjectTimes{Tables: get, OnChange: func() { changes++ }}
	st := &fakeRefresher{}
	in := TimesInput{CopyID: "p.d.t"}

	ot.Telescope(st, in, nil)(t.Context())
	_, first := ot.CopyProblem()

	time.Sleep(2 * time.Millisecond)
	ot.Telescope(st, in, nil)(t.Context())

	if _, at := ot.CopyProblem(); !at.Equal(first) || changes != 1 {
		t.Errorf("the same failure moved to %v from %v (%d changes)", at, first, changes)
	}

	// Control: a different failure is a new problem with a new time.
	get.mu.Lock()
	get.err = errors.New("googleapi: Error 403: Access Denied")
	get.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
	ot.Telescope(st, in, nil)(t.Context())

	if msg, at := ot.CopyProblem(); !at.After(first) || !strings.Contains(msg, "403") || changes != 2 {
		t.Errorf("a new failure: %q at %v (%d changes)", msg, at, changes)
	}

	// Editing the setting clears the problem at once; the same value keeps it.
	ot.SettingChanged("p.d.t")

	if msg, _ := ot.CopyProblem(); msg == "" {
		t.Error("the unchanged setting cleared the problem")
	}

	ot.SettingChanged("p.d.fixed")

	if msg, _ := ot.CopyProblem(); msg != "" || changes != 3 {
		t.Errorf("an edited setting kept %q (%d changes)", msg, changes)
	}
}
