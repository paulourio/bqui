//go:build darwin

package smoke

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// jobCopyResult captures Open Job (M20, docs/job-copy.md): a History job
// opened as a draft "Copy of <job>", kept by an edit, a Run, dropped by
// New Query and by closing its window.
type jobCopyResult struct {
	MenuTitles []string // menu of the first job with SQL

	// The draft from History's Open Job.
	Draft                      bool
	Name, Workbook             string
	SQLMatches                 bool
	RowShown, RowItalic        bool
	TitleFound, TitleItalic    bool
	CopiesBefore, CopiesOpened int

	// ⇧⌘N with the draft open.
	NewWindowWorkbook string
	NewWindowLists    bool // the new window lists the draft (it must not)
	StillDraft        bool

	// The first edit keeps it.
	KeptName      string
	KeptFile      bool
	OtherLists    bool // the other window lists the kept query
	TitleUpright  bool
	CopiesKept    int
	DraftName2    string // a second Open Job of the same job
	DroppedNote   string // after New Query
	CopiesDropped int

	// The inspector's Open Job button, then Run.
	ButtonEnabled bool
	RunKept       bool
	RunName       string

	// A draft in a window that closes.
	ClosedCopies int

	Shot, Err string
}

// runMenuItem runs the item titled title; false when the menu lacks it.
func runMenuItem(items []appkit.MenuItem, title string) bool {
	for _, it := range items {
		if it.Title == title && it.Run != nil {
			it.Run()

			return true
		}
	}

	return false
}

func titles(items []appkit.MenuItem) []string {
	var out []string

	for _, it := range items {
		if it.Title != "" {
			out = append(out, it.Title)
		}
	}

	return out
}

// copyQueries lists the paths of the library's queries whose name starts
// with prefix.
func copyQueries(s *ui.Shell, prefix string) []string {
	lib := s.Workspace.Library()
	if lib == nil {
		return nil
	}

	lib.Invalidate()

	wbs, _, _ := lib.Workbooks()

	var out []string

	for _, w := range wbs {
		qs, _, _ := lib.Queries(w.Name)
		for _, q := range qs {
			if strings.HasPrefix(q.Name, prefix) {
				out = append(out, q.Path)
			}
		}
	}

	return out
}

// jobCopyFlow opens a past job from History (My jobs) as a draft and
// takes it through each way it is kept or dropped. It removes the queries
// it kept and reopens the query it found open.
func jobCopyFlow(s *ui.Shell, dir string) jobCopyResult {
	var (
		r    jobCopyResult
		tab  int
		prev string
	)

	onMain(func() {
		tab = s.SelectedTab()
		prev = s.Workspace.Tab().File
	})

	job, row := jobCopyFind(s, &r)
	if row < 0 {
		return r
	}

	prefix := app.CopyOfName(job.Ref.JobID)

	// Leave the library and the window as the flow found them.
	defer func() {
		onMain(func() {
			if prev != "" {
				s.OpenLibraryQuery(prev)
			}
		})

		for _, p := range copyQueries(s, prefix) {
			_ = os.Remove(p)
		}

		onMain(func() {
			s.Workbooks.Reload()
			s.SelectTab(tab)
			s.SelectSidebar(ui.SidebarExplorer)
		})
	}()

	r.CopiesBefore = len(copyQueries(s, prefix))
	jobCopyOpen(s, dir, &r, row, job)
	r.CopiesOpened = len(copyQueries(s, prefix))

	if !jobCopyKeep(s, &r) {
		return r
	}

	r.CopiesKept = len(copyQueries(s, prefix))

	// Open Job again: the name is taken now. New Query drops the draft.
	onMain(func() {
		s.OpenJob(job.Ref, job.SQL)
		d, _ := s.Workspace.Draft()
		r.DraftName2 = d.Name
		s.NewQuery()
		r.DroppedNote = s.Message().Text
	})

	r.CopiesDropped = len(copyQueries(s, prefix))

	jobCopyRun(s, &r, job)
	jobCopyClosedWindow(s, job)

	r.ClosedCopies = len(copyQueries(s, prefix))

	return r
}

// jobCopyFind lists My jobs in History and returns the first job with SQL
// and its row (-1 and r.Err when there is none).
func jobCopyFind(s *ui.Shell, r *jobCopyResult) (app.JobRow, int) {
	onMain(func() {
		s.SelectTab(ui.TabHistory)
		s.History.SetScope(ui.HistoryScopeMine)
	})
	waitMain(loadTimeout, func() bool { return len(s.History.Rows()) > 0 && !s.History.Model.Loading() })

	var (
		job app.JobRow
		row = -1
	)

	onMain(func() {
		for i, j := range s.History.Rows() {
			if strings.TrimSpace(j.SQL) != "" {
				job, row = j, i
				r.MenuTitles = titles(s.History.Menu(i))

				break
			}
		}
	})

	if row < 0 {
		r.Err = "no job with SQL listed"
	}

	return job, row
}

// jobCopyOpen runs History's Open Job on row and records the draft, its
// italic row and title, and a capture.
func jobCopyOpen(s *ui.Shell, dir string, r *jobCopyResult, row int, job app.JobRow) {
	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)

		if !runMenuItem(s.History.Menu(row), "Open Job") {
			r.Err = "History menu has no Open Job"
		}
	})
	waitMain(loadTimeout, func() bool { _, ok := s.Workspace.Draft(); return ok })
	waitMain(loadTimeout, func() bool { _, italic, _ := s.Workbooks.DraftRow(); return italic })
	waitMain(loadTimeout, func() bool { italic, _ := appkit.TitleItalic(s.Window); return italic })
	onMain(func() {
		d, ok := s.Workspace.Draft()
		r.Draft, r.Name, r.Workbook = ok, d.Name, d.Workbook
		r.SQLMatches = s.Workspace.Tab().SQL == job.SQL
		r.RowShown, r.RowItalic, _ = s.Workbooks.DraftRow()
		r.TitleItalic, r.TitleFound = appkit.TitleItalic(s.Window)

		r.Shot = "job-copy.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})
}

// jobCopyKeep opens a new window (⇧⌘N) beside the draft, then edits the
// draft, which keeps it; the new window then lists it. It closes the new
// window and reports whether it opened.
func jobCopyKeep(s *ui.Shell, r *jobCopyResult) bool {
	w := openWindow(s)
	if w == nil {
		r.Err = "New Window opened nothing"

		return false
	}

	defer closeWindow(w)

	onMain(func() {
		r.NewWindowWorkbook = w.Workspace.Workbook()
		w.Workbooks.Reload()
		r.NewWindowLists = slices.Contains(w.Workbooks.Queries(r.Workbook), r.Name)
		_, r.StillDraft = s.Workspace.Draft()
	})

	onMain(func() {
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.InsertText("-- kept\n")
	})
	waitMain(loadTimeout, func() bool { _, ok := s.Workspace.Draft(); return !ok })
	onMain(func() {
		q, ok := s.Workspace.CurrentQuery()
		r.KeptName = q.Name
		_, err := os.Stat(q.Path)
		r.KeptFile = ok && err == nil
	})

	r.OtherLists = waitMain(loadTimeout, func() bool { return slices.Contains(w.Workbooks.Queries(r.Workbook), r.KeptName) })
	r.TitleUpright = waitMain(loadTimeout, func() bool { italic, found := appkit.TitleItalic(s.Window); return found && !italic })

	return true
}

// jobCopyRun opens the job with the inspector's Open Job button and runs
// the draft, which keeps it.
func jobCopyRun(s *ui.Shell, r *jobCopyResult, job app.JobRow) {
	onMain(func() { s.Inspector.ShowJob(job.Ref) })
	waitMain(loadTimeout, func() bool { return s.Inspector.JobLoaded() })
	onMain(func() {
		btn := s.Inspector.OpenJobButton()
		r.ButtonEnabled = objc.Send[bool](btn, "isEnabled") && !objc.Send[bool](btn, "isHiddenOrHasHiddenAncestor")
		appkit.ClickView(btn, 0)
	})
	waitMain(loadTimeout, func() bool { _, ok := s.Workspace.Draft(); return ok })
	waitMain(editorReadyTimeout, func() bool { return s.Workspace.Tab().SQL == job.SQL })
	onMain(func() {
		if !s.RunCommand("bqui.run") {
			r.Err = "Run is disabled on the draft"
		}
	})

	r.RunKept = waitMain(loadTimeout, func() bool { _, ok := s.Workspace.Draft(); return !ok })

	onMain(func() {
		q, _ := s.Workspace.CurrentQuery()
		r.RunName = q.Name
	})
	waitMain(loadTimeout, func() bool { run := s.Results.Current(); return run == nil || run.Snapshot().State == app.RunDone })
}

// jobCopyClosedWindow opens the job as a draft in a new window and closes
// that window.
func jobCopyClosedWindow(s *ui.Shell, job app.JobRow) {
	w := openWindow(s)
	if w == nil {
		return
	}

	onMain(func() { w.OpenJob(job.Ref, job.SQL) })
	// A loading run would make the close ask first.
	waitMain(loadTimeout, func() bool {
		run := w.Results.Current()

		return run != nil && run.Snapshot().State != app.RunRunning
	})
	closeWindow(w)
}

func jobCopyChecks(rep *Report, r jobCopyResult) {
	has := func(t string) bool { return slices.Contains(r.MenuTitles, t) }

	// The fake backend lists only query jobs with SQL; the control, a job
	// without SQL, is TestHistoryJobMenuSQLItems in internal/ui.
	rep.check("job-copy-menu", r.Err == "" && has("Open Job") && has("Copy SQL") && !has("Open Job SQL") && !has("Save Job SQL to Workbook"),
		"job with SQL: %q %s", r.MenuTitles, r.Err)
	rep.check("job-copy-draft", r.Draft && strings.HasPrefix(r.Name, "Copy of ") && r.SQLMatches && r.CopiesOpened == r.CopiesBefore && !strings.HasPrefix(r.Shot, "✕"),
		"draft %v %q, SQL matches %v, copies %d → %d, %s", r.Draft, r.Name, r.SQLMatches, r.CopiesBefore, r.CopiesOpened, r.Shot)
	rep.check("job-copy-italic", r.RowShown && r.RowItalic && r.TitleFound && r.TitleItalic,
		"tree row shown %v italic %v; title found %v italic %v", r.RowShown, r.RowItalic, r.TitleFound, r.TitleItalic)
	rep.check("job-copy-new-window", r.NewWindowWorkbook == r.Workbook && !r.NewWindowLists && r.StillDraft,
		"new window in %q (draft's %q), lists the draft %v, still a draft %v", r.NewWindowWorkbook, r.Workbook, r.NewWindowLists, r.StillDraft)
	rep.check("job-copy-keep-on-edit", r.KeptName == r.Name && r.KeptFile && r.OtherLists && r.TitleUpright && r.CopiesKept == r.CopiesBefore+1,
		"kept %q (file %v), other window lists it %v, title upright %v, copies %d", r.KeptName, r.KeptFile, r.OtherLists, r.TitleUpright, r.CopiesKept)
	rep.check("job-copy-drop", r.DraftName2 == r.Name+"-2" && r.DroppedNote == r.DraftName2+" was not kept." && r.CopiesDropped == r.CopiesKept,
		"second draft %q, note %q, copies %d", r.DraftName2, r.DroppedNote, r.CopiesDropped)
	rep.check("job-copy-run", r.ButtonEnabled && r.RunKept && r.RunName == r.Name+"-2",
		"inspector button enabled %v, Run kept %v as %q", r.ButtonEnabled, r.RunKept, r.RunName)
	rep.check("job-copy-close", r.ClosedCopies == r.CopiesBefore+2,
		"copies after a draft window closed: %d, want %d", r.ClosedCopies, r.CopiesBefore+2)
}

// firstLines shows the first two lines of s on one line.
func firstLines(s string) string {
	lines := strings.Split(s, "\n")

	return strings.Join(lines[:min(2, len(lines))], " ⏎ ")
}
