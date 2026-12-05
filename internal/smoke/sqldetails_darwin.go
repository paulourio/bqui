//go:build darwin

package smoke

import (
	"os"
	"slices"
	"strings"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// sqlDetailsResult captures the SQL rows of Details and their menu.
type sqlDetailsResult struct {
	AsWritten       string // v_active_users' View query as shown
	AsWrittenColors int
	Formatted       string
	FormattedColors int
	Restored        string

	ErrStatus      string // status after Format SQL on unparseable SQL
	ErrItem        string // the menu's middle item afterwards
	ErrItemEnabled bool
	ErrRow         string // the row afterwards

	RoutineColors int
	RoutineTitles []string
	JSColors      int
	JSTitles      []string

	CopyWhole, CopyFormatted string

	JobTabTitles []string

	OpenName, OpenSQL string
	MarkerKept        bool

	HistJobID, HistJobSQL    string
	HistName, HistSQL        string
	HistName2                string
	HistPrevKept, HistHasJob bool // the query open before the double-click keeps its file
	HistNoFile               bool // the draft wrote no file

	Err string
}

// sqlDetailsMarker is the text of the query the flow starts in; Open in
// Editor must leave its file alone.
const sqlDetailsMarker = "-- sql-details marker\nSELECT 1"

// sqlDetailsFlow checks Details' SQL rows: shown as written and
// highlighted, Format SQL and Show as Written, a failed format, routine
// bodies, Copy SQL, the Job tab's menu, and Open in Editor (Details and
// History) opening a new "Query of <id>" query. It starts in a new
// workbook and leaves the bottom tab, History's scope and the open query
// as it found them, with the Explorer sidebar shown (as job-doc leaves it).
func sqlDetailsFlow(s *ui.Shell) sqlDetailsResult {
	var (
		r     sqlDetailsResult
		tab   int
		scope int
		prev  string
		mark  string
		marks []byte
	)

	onMain(func() {
		tab, scope = s.SelectedTab(), s.History.Scope()
		if q, ok := s.Workspace.CurrentQuery(); ok {
			prev = q.Path
		}

		// The marker query is written through the library, not typed,
		// so its file holds the text before the flow starts.
		s.NewWorkbook()

		q, ok := s.Workspace.CurrentQuery()
		if !ok {
			r.Err = "no query after New Workbook"

			return
		}

		mq, err := s.Workspace.Library().CreateQuery(q.Workbook, sqlDetailsMarker)
		if err != nil {
			r.Err = "marker query: " + err.Error()

			return
		}

		mark = mq.Path
		s.OpenLibraryQuery(mark)
	})

	defer onMain(func() {
		s.History.SetScope(scope)
		s.SelectTab(tab)
		s.SelectSidebar(ui.SidebarExplorer)

		if prev != "" {
			s.OpenLibraryQuery(prev)
		}
	})

	if r.Err != "" {
		return r
	}

	if !waitMain(loadTimeout, func() bool { return strings.TrimSpace(s.Workspace.Tab().SQL) == sqlDetailsMarker }) {
		r.Err = "the marker query did not open"

		return r
	}

	marks, _ = os.ReadFile(mark)
	markerKept := func() bool {
		b, err := os.ReadFile(mark)

		return err == nil && len(marks) > 0 && string(b) == string(marks)
	}

	viewFlow(s, &r)
	routineFlow(s, &r)
	jobTabFlow(s, &r)

	// Open in Editor: a new query named after the view.
	view := app.ObjectInfo{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "v_active_users"}
	onMain(func() { s.Inspector.Show(view) })
	waitMain(loadTimeout, func() bool {
		return s.Inspector.DetailValue("Table ID") == view.FullID() && s.Inspector.DetailValue("View query") != ""
	})
	onMain(func() {
		if !runMenuItem(s.Inspector.DetailsMenu("View query"), "Open in Editor") {
			r.Err = "View query menu has no Open in Editor"
		}

		q, _ := s.Workspace.CurrentQuery()
		r.OpenName, r.OpenSQL = q.Name, strings.TrimSpace(s.Workspace.Tab().SQL)
	})

	r.MarkerKept = markerKept()

	historyOpenFlow(s, &r)

	return r
}

func viewFlow(s *ui.Shell, r *sqlDetailsResult) {
	view := app.ObjectInfo{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "v_active_users"}

	onMain(func() { s.Inspector.Show(view) })

	if !waitMain(loadTimeout, func() bool { return s.Inspector.DetailValue("View query") != "" }) {
		r.Err = "v_active_users did not load"

		return
	}

	onMain(func() { s.Inspector.SelectSegment(1) })
	waitMain(loadTimeout, func() bool { return s.Inspector.SQLColorCountOf("View query") >= 2 })

	var copyMenu []appkit.MenuItem

	onMain(func() {
		r.AsWritten = s.Inspector.DetailValue("View query")
		r.AsWrittenColors = s.Inspector.SQLColorCountOf("View query")
		copyMenu = s.Inspector.DetailsMenu("View query")
	})

	r.CopyWhole = pasteMenuItem(copyMenu, "Copy SQL")

	onMain(func() {
		if !runMenuItem(s.Inspector.DetailsMenu("View query"), "Format SQL") {
			r.Err = "View query menu has no Format SQL"
		}
	})
	waitMain(loadTimeout, func() bool { return strings.Contains(s.Inspector.DetailValue("View query"), "MAX(") })
	waitMain(loadTimeout, func() bool { return s.Inspector.SQLColorCountOf("View query") >= 2 })
	onMain(func() {
		r.Formatted = s.Inspector.DetailValue("View query")
		r.FormattedColors = s.Inspector.SQLColorCountOf("View query")
		copyMenu = s.Inspector.DetailsMenu("View query")
	})

	r.CopyFormatted = pasteMenuItem(copyMenu, "Copy SQL")

	onMain(func() {
		runMenuItem(s.Inspector.DetailsMenu("View query"), "Show as Written")
		r.Restored = s.Inspector.DetailValue("View query")
	})

	// A view whose SQL bqfmt cannot parse.
	bad := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: app.FakeProject, DatasetId: "analytics", TableId: "v_broken"},
		Type:           "VIEW",
		View:           &bigquery.ViewDefinition{Query: "select from where ("},
	}
	broken := app.ObjectInfo{Kind: app.KindView, Project: app.FakeProject, Dataset: "analytics", Name: "v_broken"}

	onMain(func() {
		s.Inspector.ShowTable(broken, bad)
		runMenuItem(s.Inspector.DetailsMenu("View query"), "Format SQL")
	})
	waitMain(loadTimeout, func() bool {
		return strings.HasPrefix(middleTitle(s.Inspector.DetailsMenu("View query")), "Can't Format")
	})
	onMain(func() {
		r.ErrStatus = s.Message().Text
		items := s.Inspector.DetailsMenu("View query")
		r.ErrItem = middleTitle(items)
		r.ErrItemEnabled = len(items) > 1 && items[1].Enabled != nil && items[1].Enabled()
		r.ErrRow = s.Inspector.DetailValue("View query")
	})
}

// middleTitle is the title of a SQL row menu's Format item.
func middleTitle(items []appkit.MenuItem) string {
	if len(items) < 2 {
		return ""
	}

	return items[1].Title
}

// pasteMenuItem runs a menu item over a preset pasteboard and returns
// what it holds afterwards.
func pasteMenuItem(items []appkit.MenuItem, title string) string {
	var pasted string

	onMain(func() {
		appkit.CopyToPasteboard(copyMarker)
		runMenuItem(items, title)
		pasted = appkit.PasteboardString()
	})

	return pasted
}

func routineFlow(s *ui.Shell, r *sqlDetailsResult) {
	for _, c := range []struct {
		name   string
		colors *int
		titles *[]string
	}{
		{"azimuth_to_geog_point", &r.RoutineColors, &r.RoutineTitles},
		{"bignumber_add", &r.JSColors, &r.JSTitles},
	} {
		info := app.ObjectInfo{Kind: app.KindRoutine, Project: "bigquery-public-data", Dataset: "persistent_udfs", Name: c.name}

		onMain(func() { s.Inspector.Show(info) })

		// Wait for this routine's rows, not the previous one's.
		id := info.Project + "." + info.Dataset + "." + c.name
		if !waitMain(loadTimeout, func() bool {
			return s.Inspector.DetailValue("Routine ID") == id && s.Inspector.DetailValue("Body") != ""
		}) {
			r.Err = c.name + " did not load"

			return
		}

		waitMain(loadTimeout/4, func() bool { return s.Inspector.SQLColorCountOf("Body") >= 2 })
		onMain(func() {
			*c.colors = s.Inspector.SQLColorCountOf("Body")
			*c.titles = titles(s.Inspector.DetailsMenu("Body"))
		})
	}
}

// jobTabFlow shows a listed job in the Job tab and reads its SQL row's
// menu.
func jobTabFlow(s *ui.Shell, r *sqlDetailsResult) {
	job, ok := historyJobWithSQL(s)
	if !ok {
		r.Err = "no job with SQL listed"

		return
	}

	r.HistJobID, r.HistJobSQL, r.HistHasJob = job.Ref.JobID, job.SQL, true

	onMain(func() {
		s.SelectTab(ui.TabJob)
		s.Job.ShowJob(job.Ref)
	})
	waitMain(loadTimeout, func() bool { return len(s.Job.Menu("SQL")) > 0 })
	onMain(func() { r.JobTabTitles = titles(s.Job.Menu("SQL")) })
}

// historyJobWithSQL lists My jobs in History and returns the first job
// with SQL.
func historyJobWithSQL(s *ui.Shell) (app.JobRow, bool) {
	onMain(func() {
		s.SelectTab(ui.TabHistory)
		s.History.SetScope(ui.HistoryScopeMine)
	})
	waitMain(loadTimeout, func() bool { return len(s.History.Rows()) > 0 && !s.History.Model.Loading() })

	var (
		job app.JobRow
		ok  bool
	)

	onMain(func() {
		for _, j := range s.History.Rows() {
			if strings.TrimSpace(j.SQL) != "" {
				job, ok = j, true

				break
			}
		}
	})

	return job, ok
}

// historyOpenFlow double-clicks (OpenRowInEditor) a History job twice.
func historyOpenFlow(s *ui.Shell, r *sqlDetailsResult) {
	if !r.HistHasJob {
		return
	}

	// The query open before the double-click (Open in Editor's new
	// query) must keep its file.
	var (
		prev   string
		before []byte
	)

	onMain(func() {
		if q, ok := s.Workspace.CurrentQuery(); ok {
			prev = q.Path
		}
	})

	before, _ = os.ReadFile(prev)

	onMain(func() {
		s.SelectTab(ui.TabHistory)

		row := slices.IndexFunc(s.History.Rows(), func(j app.JobRow) bool { return j.Ref.JobID == r.HistJobID })
		if row < 0 {
			r.Err = "History lost the job"

			return
		}

		// Open Job: a draft each time, the second replacing the first.
		s.History.OpenRowInEditor(row)
		d, _ := s.Workspace.Draft()
		r.HistName, r.HistSQL = d.Name, s.Workspace.Tab().SQL

		s.History.OpenRowInEditor(row)
		d, _ = s.Workspace.Draft()
		r.HistName2 = d.Name
		_, serr := os.Stat(d.Path)
		r.HistNoFile = d.Path != "" && os.IsNotExist(serr)
	})

	after, err := os.ReadFile(prev)
	r.HistPrevKept = prev != "" && len(before) > 0 && err == nil && string(after) == string(before)

	// The untouched draft is dropped: later flows edit the open query.
	onMain(func() {
		if prev != "" {
			s.OpenLibraryQuery(prev)
		}
	})
}

func sqlDetailsChecks(rep *Report, r sqlDetailsResult) {
	rep.check("sql-details-as-written", r.Err == "" && strings.HasPrefix(r.AsWritten, "select user_id, max(event_ts) as last_seen from `") && r.AsWrittenColors >= 2,
		"shown %q, %d colors %s", firstLines(r.AsWritten), r.AsWrittenColors, r.Err)
	rep.check("sql-details-format", strings.Contains(r.Formatted, "MAX(event_ts)") && strings.Contains(r.Formatted, "\n  FROM") && r.FormattedColors >= 2 && r.Restored == r.AsWritten,
		"formatted %q (%d colors), restored %v", firstLines(r.Formatted), r.FormattedColors, r.Restored == r.AsWritten)
	rep.check("sql-details-format-error", strings.Contains(r.ErrStatus, "Format SQL") && strings.Contains(r.ErrStatus, "Syntax error") &&
		strings.HasPrefix(r.ErrItem, "Can't Format") && !r.ErrItemEnabled && r.ErrRow == "select from where (",
		"status %q, item %q enabled %v, row %q", r.ErrStatus, r.ErrItem, r.ErrItemEnabled, r.ErrRow)
	rep.check("sql-details-routine", r.RoutineColors >= 2 && slices.Contains(r.RoutineTitles, "Format SQL") &&
		r.JSColors <= 1 && !slices.Contains(r.JSTitles, "Format SQL") && slices.Contains(r.JSTitles, "Copy Value"),
		"SQL body %d colors %q; JavaScript body %d colors %q", r.RoutineColors, r.RoutineTitles, r.JSColors, r.JSTitles)
	rep.check("sql-details-copy", r.CopyWhole != "" && r.CopyWhole == r.AsWritten && r.CopyFormatted != "" && r.CopyFormatted == r.Formatted,
		"copied %q, formatted copy matches %v", firstLines(r.CopyWhole), r.CopyFormatted == r.Formatted)
	rep.check("sql-details-job-tab", slices.Equal(r.JobTabTitles, []string{"Copy SQL", "Format SQL", "Open in Editor"}),
		"Job tab SQL menu %q", r.JobTabTitles)
	rep.check("sql-open-in-editor", r.OpenName == "Query of "+app.FakeProject+".analytics.v_active_users" && r.OpenSQL == r.AsWritten && r.MarkerKept,
		"opened %q holding the view SQL %v, marker file kept %v", r.OpenName, r.OpenSQL == r.AsWritten, r.MarkerKept)
	rep.check("sql-history-open", r.HistName == app.CopyOfName(r.HistJobID) && strings.TrimSpace(r.HistSQL) == strings.TrimSpace(r.HistJobSQL) &&
		r.HistName2 == r.HistName && r.HistNoFile && r.HistPrevKept,
		"drafts %q then %q, SQL matches %v, no file %v, previous query's file kept %v",
		r.HistName, r.HistName2, strings.TrimSpace(r.HistSQL) == strings.TrimSpace(r.HistJobSQL), r.HistNoFile, r.HistPrevKept)
}
