//go:build darwin

package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
)

// A History double-click opens the job as a draft "Copy of <job id>"
// (Open Job), writing nothing; Insert SQL into Editor edits the draft,
// which keeps it as that query.
func TestHistoryDoubleClickOpensJob(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 'mine'")

	onMain(t, func() { s.History.SetScope(HistoryScopeMine) })

	var (
		row = -1
		job app.JobRow
	)

	for deadline := time.Now().Add(10 * time.Second); row < 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		onMain(t, func() {
			if s.History.Model.Loading() {
				return
			}

			for i, j := range s.History.Rows() {
				if strings.TrimSpace(j.SQL) != "" {
					row, job = i, j

					break
				}
			}
		})
	}

	if row < 0 {
		t.Fatal("no job with SQL listed")
	}

	before, _ := os.ReadFile(qs[0].Path)
	files := libraryQueryCount(t, s)
	want := app.CopyOfName(job.Ref.JobID)

	var (
		name, text string
		side       int
		draft      bool
	)

	onMain(t, func() {
		s.SelectSidebar(SidebarExplorer)
		s.History.OpenRowInEditor(row)

		d, ok := s.Workspace.Draft()
		name, text, draft = d.Name, s.Workspace.Tab().SQL, ok
		side = s.sideTabs.Selected()
	})

	if side != SidebarExplorer {
		t.Errorf("sidebar switched to %d", side)
	}

	if !draft || name != want || strings.TrimSpace(text) != strings.TrimSpace(job.SQL) {
		t.Errorf("double-click opened draft %v %q holding %.60q", draft, name, text)
	}

	if after, _ := os.ReadFile(qs[0].Path); string(after) != string(before) {
		t.Errorf("open query's file changed: %q", after)
	}

	if n := libraryQueryCount(t, s); n != files {
		t.Errorf("the draft wrote a file: %d queries, was %d", n, files)
	}

	// Insert SQL into Editor edits the draft: that keeps it as its query.
	onMain(t, func() { menuItem(t, s.History.Menu(row), "Insert SQL into Editor").Run() })

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		onMain(t, func() {
			q, _ := s.Workspace.CurrentQuery()
			name, text = q.Name, s.Workspace.Tab().SQL
		})

		if strings.Count(text, strings.TrimSpace(job.SQL)) == 2 {
			break
		}
	}

	if name != want || strings.Count(text, strings.TrimSpace(job.SQL)) != 2 {
		t.Errorf("insert: %q holding %.80q", name, text)
	}

	if n := libraryQueryCount(t, s); n != files+1 {
		t.Errorf("kept draft: %d queries, want %d", n, files+1)
	}
}

// libraryQueryCount counts the queries of every workbook in s's library.
func libraryQueryCount(t *testing.T, s *Shell) int {
	t.Helper()

	lib := s.Workspace.Library()
	lib.Invalidate()

	wbs, _, err := lib.Workbooks()
	if err != nil {
		t.Fatal(err)
	}

	n := 0

	for _, w := range wbs {
		qs, _, err := lib.Queries(w.Name)
		if err != nil {
			t.Fatal(err)
		}

		n += len(qs)
	}

	return n
}
