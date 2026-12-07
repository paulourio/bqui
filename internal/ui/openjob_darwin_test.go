//go:build darwin

package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

var openJobRef = bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_42"}

// Open Job shows the job as an italic draft row in the selected workbook
// and writes nothing; Save (⌘S) keeps it as "Copy of <job>", and the row
// turns upright.
func TestOpenJobSaveKeepsTheDraft(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1")
	files := libraryQueryCount(t, s)

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)
		s.OpenJob(openJobRef, "SELECT 42")

		d, ok := s.Workspace.Draft()
		if !ok || d.Name != "Copy of job_42" || d.Workbook != qs[0].Workbook {
			t.Fatalf("draft = %+v %v", d, ok)
		}

		if shown, italic, wbItalic := s.Workbooks.DraftRow(); !shown || !italic || wbItalic {
			t.Errorf("draft row shown %v italic %v, workbook italic %v", shown, italic, wbItalic)
		}

		if got := s.Workspace.DocTitle(); got.Title != d.Name || got.Subtitle != d.Workbook || !got.Draft || got.Edited {
			t.Errorf("title %+v", got)
		}
	})

	if n := libraryQueryCount(t, s); n != files {
		t.Fatalf("Open Job wrote a file: %d queries, was %d", n, files)
	}

	onMain(t, func() {
		if !s.SaveQuery() {
			t.Fatal("Save on a draft kept nothing")
		}

		q, ok := s.Workspace.CurrentQuery()
		if _, draft := s.Workspace.Draft(); draft || !ok || q.Name != "Copy of job_42" || s.Workspace.Tab().File != q.Path {
			t.Fatalf("after Save: draft %v, query %+v (%v)", draft, q, ok)
		}

		if m := s.Message(); !strings.HasPrefix(m.Text, "Kept as "+q.Workbook+" / "+q.Name) {
			t.Errorf("status %q, want the query it kept", m.Text)
		}

		if _, body, err := store.ReadQuery(q.Path); err != nil || strings.TrimSpace(body) != "SELECT 42" {
			t.Errorf("kept query %q, %v", body, err)
		}

		id, _ := s.Workbooks.ID(q.Path)
		if italic, shown := s.Workbooks.Outline.TitleItalic(id); !shown || italic {
			t.Errorf("kept row shown %v italic %v, want upright", shown, italic)
		}

		if s.Workspace.DocTitle().Draft {
			t.Error("the title is still a draft's")
		}
	})

	if n := libraryQueryCount(t, s); n != files+1 {
		t.Fatalf("after Save: %d queries, want %d", n, files+1)
	}
}

// New Query (⌘N) leaves an untouched draft: it is dropped with a note, and
// only the new query is written. Discard on the row goes back to the
// query from before the draft, without a note.
func TestOpenJobDraftDroppedWhenLeft(t *testing.T) {
	s, _, qs := newLibraryShell(t, "SELECT 1")
	files := libraryQueryCount(t, s)

	onMain(t, func() {
		s.OpenJob(openJobRef, "SELECT 42")
		s.NewQuery()

		if _, ok := s.Workspace.Draft(); ok {
			t.Fatal("New Query kept the draft open")
		}

		if m := s.Message(); m.Text != "Copy of job_42 was not kept." {
			t.Errorf("status %q, want the dropped note", m.Text)
		}
	})

	if n := libraryQueryCount(t, s); n != files+1 {
		t.Fatalf("%d queries, want %d (the new query only)", n, files+1)
	}

	onMain(t, func() {
		s.OpenLibraryQuery(qs[0].Path)
		s.OpenJob(openJobRef, "SELECT 42")
		s.discardDraft()

		if _, ok := s.Workspace.Draft(); ok || s.Workspace.Tab().File != qs[0].Path {
			t.Fatalf("after Discard: %+v", s.Workspace.Tab())
		}

		if m := s.Message(); strings.Contains(m.Text, "was not kept") {
			t.Errorf("Discard noted the draft: %q", m.Text)
		}
	})

	if n := libraryQueryCount(t, s); n != files+1 {
		t.Fatalf("Discard wrote a file: %d queries, want %d", n, files+1)
	}
}

// A draft opened with no workbook selected sits in an italic placeholder
// workbook, which New Query creates; the draft then sits in it.
func TestOpenJobPlaceholderWorkbook(t *testing.T) {
	s, lib, _ := newLibraryShell(t, "SELECT 1")

	onMain(t, func() {
		s.SelectSidebar(SidebarWorkbooks)

		if err := s.Workspace.OpenDraft(openJobRef, "", "SELECT 42", time.Now()); err != nil {
			t.Fatal(err)
		}

		s.showDocument()
		s.updateTitle()
		s.Workbooks.show()

		d, _ := s.Workspace.Draft()
		if !d.Placeholder || lib.WorkbookExists(d.Workbook) {
			t.Fatalf("draft = %+v", d)
		}

		if shown, italic, wbItalic := s.Workbooks.DraftRow(); !shown || !italic || !wbItalic {
			t.Errorf("placeholder rows shown %v italic %v/%v", shown, italic, wbItalic)
		}

		if got := s.Workbooks.SelectedWorkbook(); got != d.Workbook {
			t.Errorf("selected workbook %q, want the draft's %q", got, d.Workbook)
		}

		// ⌘N into the placeholder creates it.
		s.NewQueryIn(d.Workbook)

		if !lib.WorkbookExists(d.Workbook) {
			t.Error("New Query did not create the placeholder workbook")
		}
	})
}
