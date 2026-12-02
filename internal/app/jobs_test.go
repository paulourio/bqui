package app

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

func TestHistoryPagesAndFilters(t *testing.T) {
	be := &FakeBackend{}
	l := newUILoop(t)

	changed := make(chan struct{}, 64)
	h := NewHistory(be, l.post, func() { changed <- struct{}{} })

	waitIdle := func() {
		t.Helper()

		deadline := time.After(5 * time.Second)

		for {
			var busy bool

			l.do(func() { busy = h.Loading() })

			if !busy {
				return
			}

			select {
			case <-changed:
			case <-deadline:
				t.Fatal("history did not load")
			}
		}
	}

	// Personal history: 40 of the 120 seeded jobs, one page.
	l.do(func() { h.Reload(FakeProject, false) })
	waitIdle()

	var (
		rows []JobRow
		more bool
	)

	l.do(func() { rows, more = h.Rows(), h.HasMore() })

	if len(rows) != 40 || more {
		t.Fatalf("personal history = %d rows (more=%v)", len(rows), more)
	}

	for _, r := range rows {
		if r.User != fakeUser {
			t.Fatalf("personal history has %s", r.User)
		}
	}

	if !rows[0].Created.After(rows[len(rows)-1].Created) {
		t.Error("history must be newest first")
	}

	// Project history: 120 jobs by three users, paged by HistoryPage.
	l.do(func() { h.Reload(FakeProject, true) })
	waitIdle()
	l.do(func() { rows, more = h.Rows(), h.HasMore() })

	if len(rows) != HistoryPage || !more {
		t.Fatalf("first project page = %d (more=%v)", len(rows), more)
	}

	for more {
		l.do(h.LoadMore)
		waitIdle()
		l.do(func() { rows, more = h.Rows(), h.HasMore() })
	}

	users := map[string]bool{}
	for _, r := range rows {
		users[r.User] = true
	}

	if len(rows) != 120 || len(users) != 3 {
		t.Errorf("project history = %d rows by %v", len(rows), users)
	}
}

func TestJobRecordingDetailsAndOpenJob(t *testing.T) {
	be := &FakeBackend{}
	rn := NewRunner(RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})

	s := wait(t, rn.Start(bq.QueryRequest{SQL: "SELECT * FROM orders LIMIT 1500"}))
	if s.State != RunDone || s.Job == nil {
		t.Fatalf("run = %+v", s)
	}

	failed := wait(t, rn.Start(bq.QueryRequest{SQL: "SELEC nope"}))

	page, err := be.ListJobs(context.Background(), bq.JobFilter{Limit: 2})
	if err != nil || len(page.Jobs) != 2 {
		t.Fatalf("ListJobs = %v %v", page, err)
	}

	newest := JobRowFromList(page.Jobs[0])
	if newest.Ref.JobID != failed.Job.JobID || newest.State != "error" || !strings.Contains(newest.Error, "Syntax error") {
		t.Errorf("newest = %+v", newest)
	}

	job, err := be.GetJob(context.Background(), *s.Job)
	if err != nil {
		t.Fatal(err)
	}

	secs := testFmt.JobSections(job)
	if section(secs, "Statistics")["Bytes processed"] != "2.00 MiB" || !strings.Contains(section(secs, "Query")["SQL"], "LIMIT 1500") ||
		section(secs, "Tables")["Destination"] == "" {
		t.Errorf("sections = %+v", secs)
	}

	opened := wait(t, rn.OpenJob(*s.Job))
	if opened.State != RunDone || opened.Grid == nil || opened.Kind != "job" {
		t.Fatalf("OpenJob = %+v", opened)
	}

	if rows, _, _ := opened.Grid.Size(); rows != 1500 {
		t.Errorf("reopened rows = %d", rows)
	}

	if f := wait(t, rn.OpenJob(*failed.Job)); f.State != RunFailed {
		t.Errorf("OpenJob of failed job = %v", f.State)
	}
}

func TestJobSectionsNil(t *testing.T) {
	if got := testFmt.JobSections(nil); got != nil {
		t.Errorf("JobSections(nil) = %+v, want nil", got)
	}

	if got := JobRowFromList(nil); got != (JobRow{}) {
		t.Errorf("JobRowFromList(nil) = %+v, want zero", got)
	}

	if got := JobRowFromJob(nil); got != (JobRow{}) {
		t.Errorf("JobRowFromJob(nil) = %+v, want zero", got)
	}
}

type pagedJobsBackend struct {
	FakeBackend
	total int
}

func (p *pagedJobsBackend) ListJobs(_ context.Context, f bq.JobFilter) (*bq.JobPage, error) {
	start := 0
	if f.PageToken != "" {
		start, _ = strconv.Atoi(f.PageToken)
	}

	limit := f.Limit
	if limit <= 0 {
		limit = HistoryPage
	}

	end := min(start+limit, p.total)
	jobs := make([]*bigquery.JobListJobs, 0, end-start)

	for i := start; i < end; i++ {
		jobs = append(jobs, &bigquery.JobListJobs{
			JobReference: &bigquery.JobReference{ProjectId: f.Project, JobId: "job_" + strconv.Itoa(i)},
			State:        "DONE",
		})
	}

	next := ""
	if end < p.total {
		next = strconv.Itoa(end)
	}

	return &bq.JobPage{Jobs: jobs, NextPageToken: next}, nil
}

// TestHistoryRowBound checks History's MaxHistoryRows cap: under the bound
// every page loads, and across the bound loading stops at MaxHistoryRows.
func TestHistoryRowBound(t *testing.T) {
	loadAll := func(t *testing.T, total int) (int, bool) {
		t.Helper()

		be := &pagedJobsBackend{total: total}
		l := newUILoop(t)
		changed := make(chan struct{}, 64)
		h := NewHistory(be, l.post, func() { changed <- struct{}{} })

		waitIdle := func() {
			deadline := time.After(5 * time.Second)

			for {
				var busy bool

				l.do(func() { busy = h.Loading() })

				if !busy {
					return
				}

				select {
				case <-changed:
				case <-deadline:
					t.Fatal("history did not settle")
				}
			}
		}

		l.do(func() { h.Reload("p", true) })
		waitIdle()

		for {
			var more bool

			l.do(func() { more = h.HasMore() })

			if !more {
				break
			}

			l.do(h.LoadMore)
			waitIdle()
		}

		var (
			n    int
			more bool
		)

		l.do(func() { n, more = len(h.Rows()), h.HasMore() })

		return n, more
	}

	// Control just under the bound.
	if n, more := loadAll(t, MaxHistoryRows-10); n != MaxHistoryRows-10 || more {
		t.Fatalf("under bound: got %d rows (more=%v), want %d (false)", n, more, MaxHistoryRows-10)
	}

	// Across the bound: stops cleanly at MaxHistoryRows.
	if n, more := loadAll(t, MaxHistoryRows+HistoryPage*3); n != MaxHistoryRows || more {
		t.Fatalf("over bound: got %d rows (more=%v), want %d (false)", n, more, MaxHistoryRows)
	}
}

// sectionValue finds key's value in secs.
func sectionValue(secs []Section, key string) (string, bool) {
	for _, s := range secs {
		for _, r := range s.Rows {
			if r.Key == key {
				return r.Value, true
			}
		}
	}

	return "", false
}

func TestJobSectionsStatementDetails(t *testing.T) {
	orders := &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "t"}
	cases := []struct {
		name string
		q    *bigquery.JobStatistics2
		want map[string]string // "" marks a key that must be absent
	}{
		{
			"ctas",
			&bigquery.JobStatistics2{StatementType: "CREATE_TABLE_AS_SELECT", DdlOperationPerformed: "CREATE", DdlTargetTable: orders},
			map[string]string{"DDL operation": "Created", "DDL target": "p.d.t", "Renamed to": "", "Rows inserted": ""},
		},
		{
			"merge",
			&bigquery.JobStatistics2{
				StatementType: "MERGE", NumDmlAffectedRows: 1207,
				DmlStats: &bigquery.DmlStatistics{InsertedRowCount: 1204, UpdatedRowCount: 3},
			},
			map[string]string{"Rows inserted": "1,204", "Rows updated": "3", "Rows deleted": "0", "Rows affected": "1,207", "DDL operation": ""},
		},
		{
			"rename",
			&bigquery.JobStatistics2{
				StatementType: "ALTER_TABLE", DdlTargetTable: orders,
				DdlDestinationTable: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "u"},
			},
			map[string]string{"DDL target": "p.d.t", "Renamed to": "p.d.u"},
		},
		{
			"select",
			&bigquery.JobStatistics2{StatementType: "SELECT", TotalBytesProcessed: 5},
			map[string]string{"DDL operation": "", "DDL target": "", "Renamed to": "", "Rows inserted": "", "Rows updated": ""},
		},
	}

	for _, c := range cases {
		job := &bigquery.Job{
			JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "j", Location: "US"},
			Statistics:   &bigquery.JobStatistics{Query: c.q},
		}
		secs := testFmt.JobSections(job)

		for key, want := range c.want {
			got, ok := sectionValue(secs, key)
			if want == "" && ok {
				t.Errorf("%s: %q = %q, want absent", c.name, key, got)
			}

			if want != "" && got != want {
				t.Errorf("%s: %q = %q (%v), want %q", c.name, key, got, ok, want)
			}
		}
	}
}
