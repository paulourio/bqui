//go:build darwin

package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
)

// sortShellSQL returns 60,000 orders through the fake's result tables.
const sortShellSQL = "SELECT order_id, created_at, customer, items, total FROM orders_storage LIMIT 60000"

// newSortShell builds a Shell whose fake backend keeps query results in
// tables served through a fake Storage Read API, with one library query
// open, and runs that query: 60,000 orders, over the local sort's limit.
func newSortShell(t *testing.T) (*Shell, store.Query) {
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

	q, err := lib.CreateQuery(wb.Name, sortShellSQL)
	if err != nil {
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

	var s *Shell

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

	return s, q
}

// TestShellSortServer: the Shell runs a server sort in the billing
// project, Runs lists the sort job under the query's file as a re-sort,
// and the byte limit of the preferences refuses a sort over it.
func TestShellSortServer(t *testing.T) {
	s, _ := newSortShell(t)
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
