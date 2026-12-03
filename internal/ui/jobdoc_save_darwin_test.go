//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
)

// Save (⌘S) on a read-only job document copies it into a workbook and
// opens that query, as File ▸ Save Job SQL to Workbook does; it never
// writes a file the tab does not show.
func TestSaveJobDocument(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	onMain(t, func() {
		if err := s.Workspace.OpenJobDoc(bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_42"}, "SELECT 42"); err != nil {
			t.Fatal(err)
		}

		s.showDocument()
		s.updateTitle()

		if !s.SaveQuery() {
			t.Fatal("Save on a job document saved nothing")
		}

		q, ok := s.Workspace.CurrentQuery()
		if _, job := s.Workspace.JobDoc(); job || !ok || s.Workspace.Tab().File != q.Path {
			t.Fatalf("after Save: job document %v, query %+v (%v), tab file %q", job, q, ok, s.Workspace.Tab().File)
		}

		if m := s.Message(); !strings.HasPrefix(m.Text, "Saved as "+q.Workbook+" / "+q.Name) {
			t.Errorf("status %q, want the query it saved", m.Text)
		}

		if !strings.HasSuffix(strings.TrimSpace(s.Workspace.Tab().SQL), "SELECT 42") {
			t.Errorf("saved query text %q", s.Workspace.Tab().SQL)
		}
	})
}
