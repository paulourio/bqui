//go:build darwin

package smoke

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// jobDocResult captures job documents opened from History's menu.
type jobDocResult struct {
	MenuTitles        []string // menu of the first job with SQL
	DocTitle, DocSQL  string
	JobSQL            string
	TypedIgnored      bool
	SavedTitle        string
	SavedHasSQL       bool
	EditableAfterSave bool
	FormatOff         bool // Format is disabled on the job document
	Shot, Err         string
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

// historyJobDocFlow opens a past job's SQL from History (My jobs) as a
// read-only document, then saves it to a workbook.
func historyJobDocFlow(s *ui.Shell, dir string) jobDocResult {
	var (
		r   jobDocResult
		tab int
	)

	// Leave the bottom pane as the flow found it.
	defer onMain(func() { s.SelectTab(tab) })

	onMain(func() {
		tab = s.Tabs().Selected()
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

		return r
	}

	// Open read-only: typing is ignored and nothing is autosaved.
	onMain(func() {
		if !runMenuItem(s.History.Menu(row), "Open Job SQL") {
			r.Err = "History menu has no Open Job SQL"
		}
	})
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == job.SQL })
	onMain(func() {
		r.DocTitle, r.DocSQL, r.JobSQL = s.Workspace.Title(), s.Workspace.Tab().SQL, job.SQL
		r.FormatOff = !s.Controls().Format
		s.Editor.InsertText("-- typed")
	})
	time.Sleep(settleDelay)

	r.TypedIgnored = s.Workspace.Tab().SQL == job.SQL

	onMain(func() {
		r.Shot = "job-doc.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})

	// Save Job SQL to Workbook: an editable copy in the selected workbook.
	onMain(func() {
		if !runMenuItem(s.History.Menu(row), "Save Job SQL to Workbook") {
			r.Err = "History menu has no Save Job SQL to Workbook"
		}

		r.SavedTitle = s.Workspace.Title()
		r.SavedHasSQL = strings.Contains(s.Workspace.Tab().SQL, strings.TrimSpace(job.SQL))
		s.Editor.InsertText("-- now editable\n")
	})
	r.EditableAfterSave = waitMain(loadTimeout, func() bool { return strings.Contains(s.Workspace.Tab().SQL, "-- now editable") })
	onMain(func() { s.SelectSidebar(ui.SidebarExplorer) })

	return r
}

func jobDocChecks(rep *Report, r jobDocResult) {
	jobItems := []string{"Open Job SQL", "Save Job SQL to Workbook", "Copy SQL"}
	hasAll := func(ts []string) bool {
		return !slices.ContainsFunc(jobItems, func(t string) bool { return !slices.Contains(ts, t) })
	}

	// The fake backend lists only query jobs with SQL; the control, a job
	// without SQL, is TestHistoryJobMenuSQLItems in internal/ui.
	rep.check("jobs-history-menu", r.Err == "" && hasAll(r.MenuTitles),
		"job with SQL: %q %s", r.MenuTitles, r.Err)
	rep.check("jobs-open-readonly", strings.HasPrefix(r.DocTitle, app.JobHistoryTitle+" / ") && r.DocSQL == r.JobSQL && r.TypedIgnored && !strings.HasPrefix(r.Shot, "✕"),
		"title %q, SQL matches %v, typing ignored %v, %s", r.DocTitle, r.DocSQL == r.JobSQL, r.TypedIgnored, r.Shot)
	rep.check("jobs-doc-format-off", r.FormatOff, "Format disabled on the job document: %v", r.FormatOff)
	rep.check("jobs-save-to-workbook", strings.Contains(r.SavedTitle, " / Untitled-") && r.SavedHasSQL && r.EditableAfterSave,
		"saved as %q, has SQL %v, editable %v", r.SavedTitle, r.SavedHasSQL, r.EditableAfterSave)
}

// firstLines shows the first two lines of s on one line.
func firstLines(s string) string {
	lines := strings.Split(s, "\n")

	return strings.Join(lines[:min(2, len(lines))], " ⏎ ")
}
