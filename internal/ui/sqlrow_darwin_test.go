//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const sqlRowView = "select user_id, max(event_ts) as last_seen from `p.d.events` group by user_id"

// sqlRowSource is a details source with a view's SQL row (item 2), a
// JavaScript body (item 4) and an ID row (item 5).
func sqlRowSource(sql string) *detailsSource {
	src := &detailsSource{}
	src.set([]app.Section{
		{Title: "Query", Rows: []app.Detail{sqlTestDetail("View query", sql, "p.d.v")}},
		{Title: "Definition", Rows: []app.Detail{
			{Key: "Body", Value: "return a.plus(b);", Mono: true},
			{Key: "Routine ID", Value: "p.d.f", Mono: true},
		}},
	})

	return src
}

// sqlTestDetail is the row app.TableSections builds for a view's SQL.
func sqlTestDetail(key, sql, owner string) app.Detail {
	sql = strings.TrimSpace(sql)
	shown := app.ShownSQL(sql)

	return app.Detail{Key: key, Value: shown, Mono: true, SQL: app.HighlightSQL(shown), Body: &app.SQLBody{Text: sql, Owner: owner}}
}

func menuItem(t *testing.T, items []appkit.MenuItem, prefix string) appkit.MenuItem {
	t.Helper()

	for _, it := range items {
		if strings.HasPrefix(it.Title, prefix) {
			return it
		}
	}

	t.Fatalf("no %q item in %q", prefix, menuTitles(items))

	return appkit.MenuItem{}
}

func enabled(it appkit.MenuItem) bool { return it.Run != nil && (it.Enabled == nil || it.Enabled()) }

// waitFormat waits until item's format is no longer busy.
func waitFormat(t *testing.T, src *detailsSource, item uint64) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var busy bool

		onMain(t, func() { busy = src.format.running || src.sqlRows[item] != nil && src.sqlRows[item].busy })

		if !busy {
			return
		}
	}

	t.Fatal("format did not finish")
}

func TestSQLRowMenuItems(t *testing.T) {
	onMain(t, func() {
		src := sqlRowSource(sqlRowView)
		noop := func(uint64) {}

		if got := menuTitles(src.sqlMenu(2, nil, noop)); !slices.Equal(got, []string{"Copy SQL", "Format SQL"}) {
			t.Errorf("SQL row without a window: %q", got)
		}

		s := &Shell{}
		if got := menuTitles(src.sqlMenu(2, s, noop)); !slices.Equal(got, []string{"Copy SQL", "Format SQL", "-", "Open in Editor"}) {
			t.Errorf("SQL row: %q", got)
		}

		// JobPane builds the same menu for its SQL row; other rows keep
		// Copy Value.
		jp := newJobPane(nil, nil)
		jp.src.set([]app.Section{{Title: "Query", Rows: []app.Detail{
			{Key: "Job ID", Value: "p:US.j", Mono: true},
			sqlTestDetail("SQL", sqlRowView, "j"),
		}}})

		if got := menuTitles(jp.Menu("SQL")); !slices.Equal(got, []string{"Copy SQL", "Format SQL"}) {
			t.Errorf("Job tab SQL row: %q", got)
		}

		if got := menuTitles(jp.Menu("Job ID")); !slices.Equal(got, []string{"Copy Value"}) {
			t.Errorf("Job tab ID row: %q", got)
		}
	})
}

func TestSQLRowFormatAndShowAsWritten(t *testing.T) {
	var (
		src    *detailsSource
		redraw []uint64
	)

	onMain(t, func() {
		src = sqlRowSource(sqlRowView)
		menuItem(t, src.sqlMenu(2, nil, func(it uint64) { redraw = append(redraw, it) }), "Format SQL").Run()

		if it := menuItem(t, src.sqlMenu(2, nil, nil), "Formatting"); enabled(it) {
			t.Error("Formatting… item is enabled")
		}
	})

	waitFormat(t, src, 2)

	onMain(t, func() {
		c := src.CellText(2, "value")
		if !strings.Contains(c.Text, "MAX(event_ts)") || !strings.Contains(c.Text, "\n  FROM `") || !slices.Equal(redraw, []uint64{2}) {
			t.Errorf("formatted cell = %q, redraws %v", c.Text, redraw)
		}

		if src.wholeSQL(2) != c.Text {
			t.Errorf("whole SQL is not the formatted text: %q", src.wholeSQL(2))
		}

		menuItem(t, src.sqlMenu(2, nil, func(uint64) {}), "Show as Written").Run()

		if c := src.CellText(2, "value"); c.Text != sqlRowView || src.wholeSQL(2) != sqlRowView {
			t.Errorf("as written again: %q", c.Text)
		}

		// Format SQL again reuses the result; set forgets it.
		menuItem(t, src.sqlMenu(2, nil, func(uint64) {}), "Format SQL").Run()

		if !strings.Contains(src.CellText(2, "value").Text, "MAX(") {
			t.Error("second Format SQL did not show the kept result")
		}

		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("View query", sqlRowView, "p.d.v")}}})

		if c := src.CellText(2, "value"); c.Text != sqlRowView {
			t.Errorf("after set: %q", c.Text)
		}
	})
}

// A result posted for rows no longer shown is dropped; the same result
// for the current rows is applied (control).
func TestSQLRowStaleResultDropped(t *testing.T) {
	onMain(t, func() {
		src := sqlRowSource(sqlRowView)
		req := &sqlFormatReq{gen: src.gen, item: 2, row: src.rows[2], redraw: func(uint64) {}}
		formatted := app.FormattedDetail(src.rows[2], "SELECT 1")

		src.sqlState(2).busy = true
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("View query", sqlRowView, "p.d.v")}}})
		src.sqlState(2)
		src.format.running = true
		src.formatDone(req, "SELECT 1", formatted, nil)

		if c := src.CellText(2, "value"); c.Text != sqlRowView || src.format.running {
			t.Errorf("stale result applied: %q", c.Text)
		}

		req.gen = src.gen
		src.formatDone(req, "SELECT 1", formatted, nil)

		if c := src.CellText(2, "value"); c.Text != "SELECT 1" {
			t.Errorf("current result not applied: %q", c.Text)
		}
	})
}

func TestSQLRowCannotFormat(t *testing.T) {
	var src *detailsSource

	onMain(t, func() {
		src = sqlRowSource("select from where (")
		menuItem(t, src.sqlMenu(2, nil, func(uint64) {}), "Format SQL").Run()
	})

	waitFormat(t, src, 2)

	onMain(t, func() {
		it := menuItem(t, src.sqlMenu(2, nil, nil), "Can't Format: ")
		if enabled(it) || !strings.Contains(it.Title, "Syntax error") || it.ToolTip == "" {
			t.Errorf("failed format item = %+v", it)
		}

		if c := src.CellText(2, "value"); c.Text != "select from where (" {
			t.Errorf("row changed: %q", c.Text)
		}
	})
}

func TestSQLRowFormatBound(t *testing.T) {
	onMain(t, func() {
		at := "select " + strings.Repeat("a", app.MaxFormatSQLBytes-len("select "))

		src := sqlRowSource(at + "b")
		if it := menuItem(t, src.sqlMenu(2, nil, nil), "Format SQL (over 64 KiB)"); enabled(it) || it.ToolTip == "" {
			t.Errorf("over the bound: %+v", it)
		}

		src = sqlRowSource(at)
		if it := menuItem(t, src.sqlMenu(2, nil, nil), "Format SQL"); it.Title != "Format SQL" || !enabled(it) {
			t.Errorf("at the bound: %+v", it)
		}
	})
}

// Copy SQL copies the whole SQL, not the row's cut, and the formatted
// text once formatted.
func TestSQLRowCopy(t *testing.T) {
	big := strings.Repeat("select 1 as x;\n", 70<<10/15)

	onMain(t, func() {
		src := sqlRowSource(big)
		if !strings.Contains(src.CellText(2, "value").Text, "more not shown") {
			t.Fatal("70 KiB SQL is not cut in the row")
		}

		menuItem(t, src.sqlMenu(2, nil, nil), "Copy SQL").Run()

		if got := appkit.PasteboardString(); got != strings.TrimSpace(big) {
			t.Errorf("copied %d bytes, want %d", len(got), len(strings.TrimSpace(big)))
		}

		src = sqlRowSource(sqlRowView)
		st := src.sqlState(2)
		st.formatted, st.text, st.row = true, "SELECT\n  1", app.FormattedDetail(src.rows[2], "SELECT\n  1")
		menuItem(t, src.sqlMenu(2, nil, nil), "Copy SQL").Run()

		if got := appkit.PasteboardString(); got != "SELECT\n  1" {
			t.Errorf("copied %q, want the formatted text", got)
		}
	})
}

// A failed format puts the reason in the window's status bar.
func TestSQLRowFormatErrorStatus(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")

	var src *detailsSource

	onMain(t, func() {
		src = s.Job.src
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("SQL", "select from where (", "j")}}})
		menuItem(t, s.Job.Menu("SQL"), "Format SQL").Run()
	})

	waitFormat(t, src, 2)

	onMain(t, func() {
		if m := s.Bar.Message(); !strings.Contains(m.Text, "Format SQL") || !strings.Contains(m.Text, "Syntax error") {
			t.Errorf("status = %+v", m)
		}
	})
}

// One format runs at a time per outline, with one pending: a newer
// request replaces the pending one and clears its row's busy flag, and
// the running format's result starts the pending one. A lone request
// runs at once (control).
func TestSQLRowFormatQueue(t *testing.T) {
	var src *detailsSource

	onMain(t, func() {
		src = &detailsSource{}
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{
			sqlTestDetail("A", "select 1", "a"),
			sqlTestDetail("B", "select 2", "b"),
			sqlTestDetail("C", "select 3", "c"),
		}}})

		noop := func(uint64) {}

		// A is running (its goroutine stands in: running is set by hand).
		src.format.running = true
		src.sqlState(2).busy = true

		src.formatSQL(3, nil, noop) // B: pending
		src.formatSQL(4, nil, noop) // C: replaces B

		if src.sqlRows[3].busy || !src.sqlRows[4].busy || src.format.pending == nil || src.format.pending.item != 4 {
			t.Errorf("after B and C: B busy %v, C busy %v, pending %+v", src.sqlRows[3].busy, src.sqlRows[4].busy, src.format.pending)
		}

		// A's result: applied, and C starts.
		reqA := &sqlFormatReq{gen: src.gen, item: 2, row: src.rows[2], redraw: noop}
		src.formatDone(reqA, "SELECT\n  1", app.FormattedDetail(src.rows[2], "SELECT\n  1"), nil)

		if !src.format.running || src.format.pending != nil || !src.sqlRows[2].formatted {
			t.Errorf("after A: running %v, pending %+v, A formatted %v", src.format.running, src.format.pending, src.sqlRows[2].formatted)
		}
	})

	waitFormat(t, src, 4)

	onMain(t, func() {
		if !src.sqlRows[4].formatted || src.sqlRows[3].formatted || src.sqlRows[3].busy {
			t.Errorf("C formatted %v, B formatted %v busy %v", src.sqlRows[4].formatted, src.sqlRows[3].formatted, src.sqlRows[3].busy)
		}

		// Control: with nothing running, a request starts at once.
		other := &detailsSource{}
		other.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("A", "select 1", "a")}}})
		other.formatSQL(2, nil, func(uint64) {})

		if !other.format.running || other.format.pending != nil {
			t.Errorf("lone request: running %v, pending %+v", other.format.running, other.format.pending)
		}
	})
}

// A menu built before the details reload does nothing: Open in Editor
// would otherwise name the query after the old job and fill it with the
// new job's SQL. The same menu run before the reload acts (control).
func TestSQLRowMenuStaleAfterReload(t *testing.T) {
	s, lib, qs := newLibraryShell(t, "SELECT 'mine'")
	base := len(mustQueries(t, lib, qs[0].Workbook))

	onMain(t, func() {
		src := s.Job.src
		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("SQL", "select 'old job'", "job_old")}}})
		menu := s.Job.Menu("SQL")

		src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("SQL", "select 'new job'", "job_new")}}})

		appkit.CopyToPasteboard("marker")
		menuItem(t, menu, "Copy SQL").Run()
		menuItem(t, menu, "Format SQL").Run()
		menuItem(t, menu, "Open in Editor").Run()

		if got := appkit.PasteboardString(); got != "marker" {
			t.Errorf("stale Copy SQL copied %q", got)
		}

		if st := src.sqlRows[2]; st != nil && st.busy {
			t.Error("stale Format SQL started a format")
		}

		if q, _ := s.Workspace.CurrentQuery(); q.Path != qs[0].Path {
			t.Errorf("stale Open in Editor opened %q", q.Name)
		}

		// Control: a menu built after the reload acts on the new job.
		menuItem(t, s.Job.Menu("SQL"), "Open in Editor").Run()

		if q, _ := s.Workspace.CurrentQuery(); q.Name != "Query of job_new" || strings.TrimSpace(s.Workspace.Tab().SQL) != "select 'new job'" {
			t.Errorf("fresh Open in Editor opened %q holding %q", q.Name, s.Workspace.Tab().SQL)
		}
	})

	if n := len(mustQueries(t, lib, qs[0].Workbook)); n != base+1 {
		t.Errorf("%d queries, want %d", n, base+1)
	}
}

// A Format SQL still running when a results window closes is dropped:
// the Job tab's pane posts through the window's guarded dispatch, and
// Close makes the pending result stale. The control, with the window
// open, redraws the row once.
func TestJobPaneFormatSQLDroppedAfterWindowCloses(t *testing.T) {
	for _, closeIt := range []bool{false, true} {
		closed := false
		post := func(fn func()) { // ResultsWindow.main
			objc.Main(func() {
				if !closed {
					fn()
				}
			})
		}

		var (
			p       *JobPane
			redraws int
		)

		onMain(t, func() {
			p = newJobPane(&app.FakeBackend{}, post)
			keepView(p.View)
			p.src.set([]app.Section{{Title: "Query", Rows: []app.Detail{sqlTestDetail("Query", sqlRowView, "job")}}})
			p.src.formatSQL(p.src.itemOf("Query"), p.shell, func(uint64) { redraws++ })

			if closeIt { // ResultsWindow.Close: closed, then closePanes
				closed = true
				p.Close()
			}
		})

		var n int

		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			onMain(t, func() { n = redraws })

			if n > 0 {
				break
			}
		}

		switch {
		case closeIt && n != 0:
			t.Errorf("Format SQL redrew the Job tab of a closed window (%d redraws)", n)
		case !closeIt && n != 1:
			t.Errorf("open window: %d redraws, want 1", n)
		}
	}
}
