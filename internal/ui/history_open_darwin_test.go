//go:build darwin

package ui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
)

// A History double-click opens the job's SQL in a new "Query of <job id>"
// query; Insert SQL into Editor still inserts into the open query.
func TestHistoryDoubleClickOpensNewQuery(t *testing.T) {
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

	var (
		name, text string
		side       int
	)

	onMain(t, func() {
		s.SelectSidebar(SidebarExplorer)
		s.History.OpenRowInEditor(row)

		q, _ := s.Workspace.CurrentQuery()
		name, text = q.Name, s.Workspace.Tab().SQL
		side = s.sideTabs.Selected()
	})

	if side != SidebarExplorer {
		t.Errorf("sidebar switched to %d", side)
	}

	if name != app.QueryOfName(job.Ref.JobID) || strings.TrimSpace(text) != strings.TrimSpace(job.SQL) {
		t.Errorf("double-click opened %q holding %.60q", name, text)
	}

	if after, _ := os.ReadFile(qs[0].Path); string(after) != string(before) {
		t.Errorf("open query's file changed: %q", after)
	}

	// Control: Insert SQL into Editor appends to the query now open.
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

	if name != app.QueryOfName(job.Ref.JobID) || strings.Count(text, strings.TrimSpace(job.SQL)) != 2 {
		t.Errorf("insert: %q holding %.80q", name, text)
	}
}
