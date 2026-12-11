//go:build darwin

package ui

import (
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

var openJobRef = bq.JobRef{Project: app.FakeProject, Location: "US", JobID: "job_42"}

func TestOpenJobLongErrorKeepsWindowSize(t *testing.T) {
	const sql = "SELECT 42"
	msg := "Unrecognized name: " + strings.Repeat("identifier", 600)
	jobs := &app.FakeBackend{}
	jobs.AddJob(&bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: openJobRef.Project, Location: openJobRef.Location, JobId: openJobRef.JobID},
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: sql}},
		Statistics:    &bigquery.JobStatistics{CreationTime: time.Now().UnixMilli()},
		Status:        &bigquery.JobStatus{State: "DONE", ErrorResult: &bigquery.ErrorProto{Reason: "invalidQuery", Message: msg}},
	})
	s, _, _ := newLibraryShellWith(t, func(o *Options) { o.Jobs = jobs }, sql)

	var before appkit.Size
	var run *app.Run

	onMain(t, func() {
		s.SelectTab(TabHistory)
		s.History.SetScope(HistoryScopeProject)
		appkit.WindowResize(s.Window, 1000, 700)
		before = objc.Send[appkit.Rect](s.Window, "frame").Size
	})
	if !waitFor(5*time.Second, func() bool {
		onMain(t, func() {
			for i, job := range s.History.Rows() {
				if job.Ref == openJobRef {
					s.History.OpenRowInEditor(i)
					run = s.Results.Current()

					break
				}
			}
		})

		return run != nil
	}) {
		t.Fatal("could not open the failed job from History")
	}

	waitDone(t, run)

	onMain(t, func() {
		cv := objc.Msg(s.Window, "contentView")
		objc.Msg(objc.Msg(cv, "superview"), "layoutSubtreeIfNeeded")
		banner := s.Results.Banner
		if _, detail, _ := banner.Text(); s.SelectedTab() != TabResults || !banner.Visible() || detail != msg {
			t.Error("Results did not show the failed job's full error")

			return
		}

		if got := objc.Send[appkit.Rect](s.Window, "frame").Size; got != before {
			t.Errorf("showing the job error resized the window from %+v to %+v", before, got)
		}

		scroll := banner.View
		if !objc.Send[bool](scroll, "isKindOfClass:", objc.Cls("NSScrollView")) {
			t.Error("the full error must be readable inside the Results pane")

			return
		}

		visible := objc.Send[appkit.Rect](scroll, "documentVisibleRect")
		doc := objc.Msg(scroll, "documentView")
		size := appkit.ViewBounds(doc).Size
		if visible.Size.Width+1 < size.Width || visible.Size.Height < 30 || visible.Size.Height >= size.Height {
			t.Errorf("long error document %+v in viewport %+v, want vertical scrolling only", size, visible)
		}

		title := appkit.MakeRect(0, size.Height-1, 1, 1)
		end := appkit.MakeRect(0, 0, 1, 1)
		if objc.Send[bool](doc, "isFlipped") {
			title, end = end, title
		}

		if title.Origin.Y < visible.Origin.Y-1 || title.Origin.Y > visible.Origin.Y+visible.Size.Height {
			t.Errorf("banner opens scrolled past its title: document %+v, visible %+v", size, visible)
		}
		objc.Msg(doc, "scrollRectToVisible:", end)
		if after := objc.Send[appkit.Rect](scroll, "documentVisibleRect"); after.Origin.Y == visible.Origin.Y {
			t.Error("could not scroll to the end of the error")
		}

		s.Results.ShowProblem(app.Problem{Title: "Short error"})
		objc.Msg(cv, "layoutSubtreeIfNeeded")
		if view, box := appkit.ViewBounds(scroll), appkit.ViewBounds(doc); view.Size.Height < box.Size.Height-1 || view.Size.Height > box.Size.Height+1 {
			t.Errorf("short error uses %.0f pt for a %.0f pt banner", view.Size.Height, box.Size.Height)
		}
	})
}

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
