//go:build darwin

package ui

import (
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
)

// Open Job's title and symbol, in History's menu and on the inspector's
// button.
const (
	openJobTitle  = "Open Job"
	openJobSymbol = "doc.badge.plus"
)

// OpenJob shows a job in the window as if the user had just run it (M20,
// docs/job-copy.md): its SQL as a draft of the query "Copy of <job>" in
// the workbook ⌘N would use, its results, and its details in the inspector
// and Job info. Nothing is written until the draft's first edit, Save or
// Run (keepDraft); leaving it untouched drops it. The open document is
// settled first (leaveFile).
func (s *Shell) OpenJob(ref bq.JobRef, sql string) {
	s.leaveFile(func() { s.openJobNow(ref, sql) })
}

func (s *Shell) openJobNow(ref bq.JobRef, sql string) {
	if err := s.Workspace.OpenDraft(ref, s.Workbooks.SelectedWorkbook(), sql, time.Now()); err != nil {
		s.fail(openJobTitle, err)

		return
	}

	s.showDocument()
	s.updateTitle()
	s.Workbooks.show() // the draft's italic row
	s.Runs.Reload()

	// One GetJob shows the results, Job info and the inspector: the
	// inspector waits for the results run's job (feedOpenedJob).
	if s.opts.Jobs != nil {
		s.openedJob = &ref
		s.Inspector.beginJob(ref)
		s.openPastJob(ref, "")
	}

	s.Editor.Focus()

	if d, ok := s.Workspace.Draft(); ok {
		s.status("Job " + ref.JobID + " opened as " + d.Name + ". Edit, save or run it to keep it.")
	}
}

// feedOpenedJob shows Open Job's job in the inspector from its finished
// results run, unless the inspector moved on to another object.
func (s *Shell) feedOpenedJob(snap app.RunSnapshot) {
	ref := s.openedJob
	if ref == nil || snap.Kind != app.RunKindJob || snap.Job == nil || *snap.Job != *ref {
		return
	}

	s.openedJob = nil

	if !s.Inspector.ShowsJob(*ref) {
		return
	}

	switch {
	case snap.JobDetails != nil: // a failed job still has its details
		s.Inspector.ShowJobDetails(*ref, snap.JobDetails, nil)
	case snap.Err != nil: // the GetJob failed
		s.Inspector.ShowJobDetails(*ref, nil, snap.Err)
	default: // a job without statistics: ask for it
		s.Inspector.ShowJob(*ref)
	}
}

// keepDraft turns the open draft into a query, named name ("": its own),
// after its first edit, Save, Run or Rename. It reports whether no draft
// is left open: false when the query could not be created, which the
// window shows; the draft then stays, and the next edit tries again.
func (s *Shell) keepDraft(name string) bool {
	return s.keepDraftWith(name, false)
}

func (s *Shell) keepDraftOnSave() bool {
	return s.keepDraftWith("", true)
}

func (s *Shell) keepDraftWith(name string, onSave bool) bool {
	if _, ok := s.Workspace.Draft(); !ok {
		return true
	}

	key := s.Workspace.DocKey()
	origSQL := s.Workspace.Tab().SQL

	materialize := s.Workspace.Materialize
	if onSave {
		materialize = s.Workspace.MaterializeSave
	}

	q, err := materialize(name, time.Now())
	if err != nil {
		s.fail("Could not create the query", err)

		return false
	}

	if onSave && s.Workspace.Tab().SQL != origSQL {
		s.Editor.TrimTrailingWhitespace(key)
	}

	s.updateTitle()
	s.Workbooks.rebuild()
	s.libraryEdited(nil) // the other windows on the library list it too
	s.Runs.Reload()
	s.status("Kept as " + q.Workbook + " / " + q.Name + ".")

	return true
}

// keepEditedDraft keeps the open draft once its text differs from the
// job's SQL (an edit report).
func (s *Shell) keepEditedDraft() {
	if s.Workspace.DraftChanged() {
		s.keepDraft("")
	}
}

// renameDraft asks for a name and keeps the open draft under it (its
// row's Rename… and F2).
func (s *Shell) renameDraft() {
	d, ok := s.Workspace.Draft()
	if !ok {
		return
	}

	if name, ok := s.prompt("Rename Query", "The query is kept under this name.", d.Name); ok {
		s.keepDraft(name)
	}
}

// discardDraft drops the open draft without a note (its row's Delete) and
// shows the query from before it, or another one as after a trash.
func (s *Shell) discardDraft() {
	d, ok := s.Workspace.Draft()
	if !ok {
		return
	}

	workbook := d.Workbook
	if lib := s.Workspace.Library(); lib == nil || !lib.WorkbookExists(workbook) {
		workbook = "" // a placeholder: never created
	}

	if prev := s.Workspace.DiscardDraft(); prev != "" {
		s.openWithoutSaving(prev)
	} else {
		s.openAfterRemoval(workbook)
	}

	s.Workbooks.rebuild()
}

// noteDroppedDraft says that a draft another document replaced was not
// kept.
func (s *Shell) noteDroppedDraft() {
	if name := s.Workspace.TakeDroppedDraft(); name != "" {
		s.status(name + " was not kept.")

		if s.Workbooks != nil {
			s.Workbooks.show() // its italic row goes
		}
	}
}
