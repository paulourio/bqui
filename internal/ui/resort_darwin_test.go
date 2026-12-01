//go:build darwin

package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// sortShellSQL returns 60,000 orders through the fake's result tables.
const sortShellSQL = "SELECT order_id, created_at, customer, items, total FROM orders_storage LIMIT 60000"

// newSortShell builds a Shell whose fake backend keeps query results in
// tables served through a fake Storage Read API, with two library queries,
// the first open, and runs it: 60,000 orders, over the local sort's limit
// in these tests.
func newSortShell(t *testing.T) (s *Shell, q, other store.Query) {
	t.Helper()

	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	if q, err = lib.CreateQuery(wb.Name, sortShellSQL); err != nil {
		t.Fatal(err)
	}

	if other, err = lib.CreateQuery(wb.Name, "SELECT 1"); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fs, err := app.NewFakeStorage(tmp, serverRows, 5_000)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	fake := &app.FakeBackend{StorageResults: true}

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w, Storage: fs.Opener(),
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: app.FakeProject},
		})
		if serr != nil {
			t.Fatal(serr)
		}

		s.Results.sortLimits = testLocal
		s.OpenLibraryQuery(q.Path)
		s.RunSQL(sortShellSQL)
	})

	t.Cleanup(func() { onMain(t, func() { s.Results.Reset() }) })

	p := s.Results
	if !waitSorted(t, func() bool { return p.snap.State == app.RunDone && p.sort.probe.known }) {
		t.Fatalf("the query never finished with its table probed: %v %+v", p.snap.State, p.sort.probe)
	}

	return s, q, other
}

// TestShellSortServer: the Shell runs a server sort in the billing
// project, Runs lists the sort job under the query's file as a re-sort,
// and the byte limit of the preferences refuses a sort over it.
func TestShellSortServer(t *testing.T) {
	s, _, _ := newSortShell(t)
	p := s.Results

	var (
		id     int
		fileID string
	)

	onMain(t, func() {
		id = p.ColumnIndex("order_id")
		fileID = s.Workspace.FileID()
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { k, w := p.SortState(); return k == results.SortBy(id, true) && !w && p.sort.base != nil }) {
		t.Fatalf("the server sort never showed: %s", sortDebug(t, p))
	}

	onMain(t, func() {
		if got := firstID(p, id); got != "60000" {
			t.Errorf("first order_id %q", got)
		}

		if job := p.sort.jobSnap.Job; job == nil || job.Project != app.FakeProject {
			t.Errorf("sort job %+v, want one in the billing project", job)
		}
	})

	// Runs lists the job under the query's file, labelled as a re-sort.
	resorts := func() (n int, labels []string) {
		for _, r := range s.Runs.Runs() {
			if label, ok := app.ResortLabel(r.SQL); ok && r.FileID == fileID {
				n++
				labels = append(labels, label)
			}
		}

		return n, labels
	}

	if !waitSorted(t, func() bool { n, _ := resorts(); return n == 1 }) {
		var all []string

		onMain(t, func() {
			for _, r := range s.Runs.Runs() {
				all = append(all, r.FileID+" "+app.SummaryPrefix(r.SQL, 80))
			}
		})

		t.Fatalf("Runs has no re-sort under %q: %q", fileID, all)
	}

	onMain(t, func() {
		if _, labels := resorts(); !strings.HasSuffix(labels[0], "by order_id ▼") {
			t.Errorf("label %q", labels[0])
		}

		// 60,000 rows of 100 bytes each: over a 1 MB limit.
		if err := s.ApplyPreferences(store.PreferenceText{MaxBytesBilled: "1 MB"}); err != nil {
			t.Fatal(err)
		}

		p.requestSort(results.SortBy(id, false))
	})

	if !waitSorted(t, func() bool { _, w := p.SortState(); return !w }) {
		t.Fatalf("the limited sort never ended: %s", sortDebug(t, p))
	}

	onMain(t, func() {
		if msg := s.Message().Text; !strings.Contains(msg, "over the limit") {
			t.Errorf("message %q, want the byte limit named", msg)
		}

		if key, _ := p.SortState(); key.On || p.sort.job != nil {
			t.Errorf("a refused sort shows %+v, job %v", key, p.sort.job != nil)
		}
	})
}

// TestShellSortRestore: a server sort's job never stands in for the
// query's own run. Switching queries closes the job and parks the query's
// run, which comes back in the server's order; the tab's last job and the
// "Last run" offer name the query's job; the sort job opened on purpose
// says what it is.
func TestShellSortRestore(t *testing.T) {
	s, qa, qb := newSortShell(t)
	p := s.Results

	var (
		id               int
		baseJob, sortJob bq.JobRef
		sortRun          *app.Run
		fileID           string
	)

	onMain(t, func() {
		id = p.ColumnIndex("order_id")
		baseJob, fileID = *p.Current().Snapshot().Job, s.Workspace.FileID()
		p.requestSort(results.SortBy(id, true))
	})

	if !waitSorted(t, func() bool { return p.sort.base != nil && p.sort.jobSnap.State == app.RunDone }) {
		t.Fatalf("the server sort never finished: %s", sortDebug(t, p))
	}

	onMain(t, func() { sortJob, sortRun = *p.sort.jobSnap.Job, p.sort.job })

	// Recorded: Runs lists the job (asynchronously).
	if !waitSorted(t, func() bool {
		for _, r := range s.Runs.Runs() {
			if r.JobID == sortJob.JobID {
				return true
			}
		}

		return false
	}) {
		t.Fatal("Runs never listed the sort job")
	}

	onMain(t, func() {
		if last := s.Workspace.Tab().LastJob; !strings.HasSuffix(last, "."+baseJob.JobID) {
			t.Errorf("tab's last job %q, want the query's %s", last, baseJob.JobID)
		}

		s.OpenLibraryQuery(qb.Path) // parks the query's run

		if p.sort.job != nil || p.sort.base != nil {
			t.Error("switching queries kept the sort job")
		}
	})

	select {
	case <-sortRun.Done():
	case <-time.After(10 * time.Second):
		t.Error("the parked query's sort job was not closed")
	}

	onMain(t, func() {
		s.OpenLibraryQuery(qa.Path) // the parked run comes back

		cur := p.Current()
		if key, pending := p.SortState(); cur == nil || cur.Snapshot().Job.JobID != baseJob.JobID || key.On || pending {
			t.Errorf("restored %v, order %+v pending %v", cur != nil, key, pending)
		}

		// Nothing parked: the query offers its last run.
		s.OpenLibraryQuery(qb.Path)
		s.DropParkedRuns()
		s.OpenLibraryQuery(qa.Path)
	})

	if !waitSorted(t, func() bool { return p.pastOpen != nil }) {
		t.Fatal("no last run offered")
	}

	onMain(t, p.pastOpen)

	if !waitSorted(t, func() bool { c := p.Current(); return c != nil && c.Snapshot().State >= app.RunDone }) {
		var st string

		onMain(t, func() {
			if c := p.Current(); c != nil {
				sn := c.Snapshot()
				st = fmt.Sprintf("%v %v job %+v", sn.State, sn.Err, sn.Job)
			}
		})
		t.Fatalf("the last run never opened: %s", st)
	}

	onMain(t, func() {
		if got := p.Current().Snapshot().Job.JobID; got != baseJob.JobID {
			t.Errorf("the last run offered is %s, want the query's %s (sort job %s)", got, baseJob.JobID, sortJob.JobID)
		}

		s.openPastJob(sortJob, fileID) // the sort job, on purpose
	})

	if !waitSorted(t, func() bool { c := p.Current(); return c != nil && c.Snapshot().State == app.RunDone }) {
		t.Fatal("the sort job never opened")
	}

	onMain(t, func() {
		if st := p.StatusText(); !strings.Contains(st, "Re-sort of "+baseJob.JobID+" by order_id ▼") {
			t.Errorf("status of the opened sort job %q", st)
		}
	})
}
