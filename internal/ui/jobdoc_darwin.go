//go:build darwin

package ui

import (
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
)

// OpenJobDoc shows a job's SQL read-only in the editor, with its details in
// the inspector and Job information tab (History's Open SQL).
func (s *Shell) OpenJobDoc(r app.JobRow) {
	if strings.TrimSpace(r.SQL) == "" {
		s.status("Job " + r.Ref.JobID + " has no SQL (" + strings.ToLower(r.Type) + " job).")

		return
	}

	if err := s.Workspace.OpenJobDoc(r.Ref, r.SQL); err != nil {
		s.fail("", err)

		return
	}

	s.showDocument()
	s.updateTitle()
	s.Inspector.ShowJob(r.Ref)
	s.Job.ShowJob(r.Ref)
	s.Runs.Reload()
	s.status("Job " + r.Ref.JobID + " (read-only). File ▸ Save Job SQL to Workbook to edit it.")
}

// SaveJobDocToWorkbook copies the open job document into a new query in
// the selected workbook and opens it for editing. It reports whether it
// did.
func (s *Shell) SaveJobDocToWorkbook() bool {
	if _, ok := s.Workspace.JobDoc(); !ok {
		s.status("Open a job from History first.")

		return false
	}

	workbook := s.Workbooks.SelectedWorkbook()
	if workbook == "" {
		if w, err := s.Workspace.Library().CreateWorkbook("", time.Now()); err == nil {
			workbook = w.Name
		}
	}

	q, err := s.Workspace.SaveJobDocTo(workbook)
	if err != nil {
		s.fail("", err)

		return false
	}

	s.showDocument()
	s.updateTitle()
	s.SelectSidebar(SidebarWorkbooks)
	s.Workbooks.rebuild()
	s.libraryEdited(nil) // the other windows on the library list it too
	s.Runs.Reload()
	s.status("Saved as " + q.Workbook + " / " + q.Name + ".")

	return true
}

// syncReadOnly makes the editor read-only while a job document is open.
func (s *Shell) syncReadOnly() {
	_, ro := s.Workspace.JobDoc()
	if ro != s.readOnly {
		s.readOnly = ro
		s.Editor.SetReadOnly(ro)
		s.updateQueryTip()
	}
}
