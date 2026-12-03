//go:build darwin

package smoke

import (
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// Fake is set by main for smoke runs on the fake backend; nil on a real
// backend, where the results-window sort checks fail with that reason.
var Fake *app.FakeBackend

const (
	// rwSortSQL pages over REST (10,000 of 30,000 rows first), so a sort
	// loads the rest first; it has no result table. Its own order is
	// order_id ▲, which the fake's rows follow anyway.
	rwSortSQL = "SELECT order_id, total FROM orders ORDER BY order_id LIMIT 30000"
	// rwServerSQL is the same over a result table (Fake.SetStorageResults),
	// so the main window can sort it on the server.
	rwServerSQL = "SELECT order_id, total FROM orders_storage ORDER BY order_id LIMIT 30000"
	// rwLocalLimit puts 30,000 rows over the local sort's limit.
	rwLocalLimit = 1000
	// rwEditWait is how long the no-edit check watches for a sort edit:
	// several of the editor page's 300 ms change debounces.
	rwEditWait = 2 * time.Second
)

// rwPaneState is what a results pane shows of the sort.
type rwPaneState struct {
	Key       results.SortKey
	Pending   bool
	First     string
	IDArrow   appkit.SortDir
	TotArrow  appkit.SortDir
	Status    string
	Loaded    int64
	ShowsBase bool // the pane shows the run checked (Current)
}

type rwSortResult struct {
	Err string

	// Phase L: a local sort in copy L of an editor run.
	LOpen, LSorted       bool
	LSQLBefore           string      // the workspace's query text before the copy's ▼
	LCopyOpen, LCopy     rwPaneState // the copy at open, after its ▼
	LMain                rwPaneState // the main window after the copy's ▼
	LSQL, LMessage       string      // the editor and message after the copy's ▼
	LCtlEdited           bool        // the main window's ▼ total edited the query (control)
	LCtlSQL, LCtlMessage string
	LCopyAfterMain       rwPaneState // the copy after the main window's ▼ total

	// Phase S: a server sort in the main window, then copy S.
	SMainSorted          bool
	SMain                rwPaneState
	SOpen                bool
	SRunIsB              bool
	SCopyOpen            rwPaneState
	SCopyMenu, SMainMenu []string // over rwLocalLimit
	SCopyMenuDefault     []string // the copy at the default limit
	SReSorted            bool
	SMainResort          rwPaneState
	SCopyAfter           rwPaneState
	SOwners              int
	SOwnersAfterC        int
	SHeldAfterC          bool
	SCopyFirstAfterC     string
	Left                 int
	MainLimitLeft        int64
}

// rwState reads p's sort state, with run as the run it should show.
func rwState(p *ui.ResultsPane, run *app.Run) rwPaneState {
	id, total := p.ColumnIndex("order_id"), p.ColumnIndex("total")
	st := rwPaneState{
		First:   strings.NewReplacer(",", "", "\u00a0", "", " ", "").Replace(cell(p, id).Text),
		IDArrow: p.SortIndicator(id), TotArrow: p.SortIndicator(total),
		Status: p.StatusText(), ShowsBase: run != nil && p.Current() == run,
	}
	st.Key, st.Pending = p.SortState()
	st.Loaded, _ = p.LoadedRows()

	return st
}

// resultsWindowSortFlow sorts in results windows: a copy's local sort
// stays in the copy and edits no query; a copy opened while the main
// window shows a server sort copies the query's run, in its own order,
// with no server tier; the main window's sorts leave the copy alone.
func resultsWindowSortFlow(s *ui.Shell) rwSortResult {
	var r rwSortResult

	if Fake == nil {
		r.Err = "not on the fake backend: no result tables to sort on the server"

		return r
	}

	defer func() {
		r.Left = closeResultsWindows(s)

		onMain(func() {
			s.Results.SetSortLimits(0)
			s.Results.SetSortConfirm(nil)
			s.SetSortEditsMode(app.SortEditsAlways)
			r.MainLimitLeft = s.Results.SortLimitRows()
		})
		Fake.SetStorageResults(false)
	}()

	onMain(func() {
		s.SelectTab(ui.TabResults)
		s.SetSortEditsMode(app.SortEditsAlways)
	})

	if !rwSortLocal(s, &r) {
		return r
	}

	rwSortServer(s, &r)

	return r
}

// shownSort waits until p shows key with nothing pending.
func shownSort(p *ui.ResultsPane, key results.SortKey) bool {
	return waitMain(loadTimeout, func() bool { got, pending := p.SortState(); return got == key && !pending })
}

// rwSortLocal is phase L: copy L of an editor run sorts ▼ by a title
// click, then the main window sorts by total (control: that edits the
// query).
func rwSortLocal(s *ui.Shell, r *rwSortResult) bool {
	if err := runEditorAtCursor(s, rwSortSQL, 0, 0, nil); err != nil {
		r.Err = "phase L: " + err.Error()

		return false
	}

	// The workspace's query text before the copy's sort. SetTextAt sends
	// setText, which the editor page treats as a restore, not an edit, so
	// rwSortSQL never reaches it. A sort's edit does, once the page's
	// change debounce (300 ms) has passed: the control below waits for one.
	onMain(func() { r.LSQLBefore = s.Workspace.Tab().SQL })

	var a *app.Run

	onMain(func() { a = s.Results.Current() })

	if a == nil || !waitMain(loadTimeout, func() bool { snap := a.Snapshot(); return snap.More && !snap.LoadingMore }) {
		r.Err = "phase L: the run did not pause with more rows"

		return false
	}

	var w *ui.ResultsWindow

	onMain(func() { w = s.OpenResultsWindow(ui.TabResults) })

	if w == nil {
		r.Err = "phase L: no copy"

		return false
	}

	defer closeResultsWindow(w)

	cp := w.Results()
	id := -1

	onMain(func() { id = cp.ColumnIndex("order_id") })

	// The query's own order is read off the main thread.
	r.LOpen = waitMain(loadTimeout, func() bool { n, _ := cp.LoadedRows(); return n > 0 && cp.SortIndicator(id) == appkit.SortAscending })
	onMain(func() {
		r.LCopyOpen = rwState(cp, a)
		cp.ClickColumnTitle(id)
	})

	r.LSorted = shownSort(cp, results.SortBy(id, true))

	onMain(func() {
		r.LCopy = rwState(cp, a)
		r.LMain = rwState(s.Results, a)
	})

	// An edit would reach the workspace within a few change debounces:
	// poll that long for one (none is the pass).
	waitMain(rwEditWait, func() bool {
		return s.Workspace.Tab().SQL != r.LSQLBefore || strings.HasPrefix(s.Message().Text, "Added ORDER BY")
	})

	onMain(func() {
		r.LSQL, r.LMessage = s.Workspace.Tab().SQL, s.Message().Text
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("total"), "Sort Descending")
	})

	r.LCtlEdited = waitMain(loadTimeout, func() bool {
		return strings.Contains(s.Workspace.Tab().SQL, "total DESC") && strings.HasPrefix(s.Message().Text, "Added ORDER BY total DESC")
	})

	onMain(func() {
		r.LCtlSQL, r.LCtlMessage = s.Workspace.Tab().SQL, s.Message().Text
		r.LCopyAfterMain = rwState(cp, a)
		s.Results.RunHeaderMenuItem(s.Results.ColumnIndex("total"), "Server Order")
	})

	shownSort(s.Results, results.ServerOrder)

	return true
}

// rwSortServer is phase S: run B over a result table, sort it ▼ on the
// server, open copy S from the Results menu, read its title menu over
// the local limit, re-sort the main window by total on the server, and
// move the main window on to C.
func rwSortServer(s *ui.Shell, r *rwSortResult) {
	Fake.SetStorageResults(true)
	onMain(func() {
		s.Results.SetSortLimits(rwLocalLimit)
		s.Results.SetSortConfirm(func(int64) bool { return true })
	})

	b := runQuery(s, rwServerSQL)
	if b == nil {
		r.Err = "phase S: B never ran"

		return
	}

	id, total := -1, -1

	onMain(func() {
		id, total = s.Results.ColumnIndex("order_id"), s.Results.ColumnIndex("total")
		s.Results.RunHeaderMenuItem(id, "Sort Descending")
	})

	r.SMainSorted = shownSort(s.Results, results.SortBy(id, true)) &&
		waitMain(loadTimeout, func() bool { return strings.Contains(s.Results.StatusText(), "on the server") })

	onMain(func() {
		r.SMain = rwState(s.Results, b)
		s.Results.RunMenuItem(openWindowItem, 0, "")
	})

	w := lastResultsWindow(s)
	if w == nil {
		r.Err = "phase S: no copy"

		return
	}

	defer closeResultsWindow(w)

	cp := w.Results()

	r.SOpen = waitMain(loadTimeout, func() bool { n, _ := cp.LoadedRows(); return n > 0 && cp.SortIndicator(id) == appkit.SortAscending })

	onMain(func() {
		r.SRunIsB = w.Run() == b && cp.Current() == b
		r.SCopyOpen = rwState(cp, b)

		// Never click in the copy while it is over the limit.
		cp.SetSortLimits(rwLocalLimit)
		r.SCopyMenu = cp.HeaderMenuTitles(id)
		r.SMainMenu = s.Results.HeaderMenuTitles(id)
		cp.SetSortLimits(0)
		r.SCopyMenuDefault = cp.HeaderMenuTitles(id)

		s.Results.RunHeaderMenuItem(total, "Sort Descending")
	})

	r.SReSorted = shownSort(s.Results, results.SortBy(total, true)) &&
		waitMain(loadTimeout, func() bool {
			return strings.Contains(s.Results.StatusText(), "sorted by total ▼ on the server")
		})

	onMain(func() {
		r.SMainResort = rwState(s.Results, b)
		r.SCopyAfter = rwState(cp, b)
		r.SOwners = b.Owners()
	})

	if runQuery(s, copyQueryC) == nil {
		r.Err = "phase S: C never ran"

		return
	}

	onMain(func() {
		r.SOwnersAfterC = b.Owners()
		r.SCopyFirstAfterC = rwState(cp, b).First
	})

	if rel, err := b.Hold(); err == nil {
		r.SHeldAfterC = true

		rel()
	}
}

func resultsWindowSortChecks(rep *Report, r rwSortResult) {
	l, m := r.LCopy, r.LMain
	rep.check("results-window-sort-local", r.Err == "" && r.LSorted && l.Key.On && l.Key.Desc && !l.Pending &&
		l.First == "30000" && l.Loaded == 30000 && l.IDArrow == appkit.SortDescending &&
		strings.Contains(l.Status, "sorted by order_id ▼") && !strings.Contains(l.Status, "on the server") &&
		!m.Key.On && !m.Pending && m.First == "1" && m.ShowsBase,
		"the copy's title click: shown %v %+v, first %q, %d rows, arrow %d, status %q; "+
			"the main window: %+v pending %v, first %q, shows the run %v %s",
		r.LSorted, l.Key, l.First, l.Loaded, l.IDArrow, l.Status, m.Key, m.Pending, m.First, m.ShowsBase, r.Err)
	rep.check("results-window-sort-no-edit", r.Err == "" && r.LSQL == r.LSQLBefore && !strings.Contains(r.LSQL, "order_id DESC") &&
		!strings.HasPrefix(r.LMessage, "Added ORDER BY") && r.LCtlEdited,
		"the query text before the copy's sort %q, after %q, message %q; "+
			"control: the main window's ▼ total edited %v (%q, %q)",
		r.LSQLBefore, r.LSQL, r.LMessage, r.LCtlEdited, r.LCtlSQL, r.LCtlMessage)

	a := r.LCopyAfterMain
	rep.check("results-window-sort-main", r.Err == "" && r.LCtlEdited && a.Key == l.Key && a.First == "30000" &&
		a.IDArrow == appkit.SortDescending,
		"after the main window's ▼ total the copy shows %+v, first %q, arrow %d", a.Key, a.First, a.IDArrow)

	o := r.LCopyOpen
	rep.check("results-window-sort-header", r.Err == "" && r.LOpen && o.IDArrow == appkit.SortAscending &&
		o.TotArrow == appkit.SortNone && !o.Key.On && m.IDArrow == appkit.SortAscending,
		"the copy at open: order_id arrow %d, total %d, sort %+v; after its ▼ the main window's order_id arrow %d",
		o.IDArrow, o.TotArrow, o.Key, m.IDArrow)

	so, sm := r.SCopyOpen, r.SMain
	rep.check("results-window-sort-opens-own", r.Err == "" && r.SMainSorted && sm.First == "30000" &&
		strings.Contains(sm.Status, "on the server") &&
		r.SOpen && r.SRunIsB && so.First == "1" && so.IDArrow == appkit.SortAscending && !so.Key.On &&
		!strings.Contains(so.Status, "sorted by"),
		"main ▼ on the server %v: first %q, status %q; the copy: opened %v, the query's run %v, first %q, arrow %d, "+
			"sort %+v, status %q %s",
		r.SMainSorted, sm.First, sm.Status, r.SOpen, r.SRunIsB, so.First, so.IDArrow, so.Key, so.Status, r.Err)
	rep.check("results-window-sort-no-server", r.Err == "" &&
		slices.Contains(r.SCopyMenu, "[Sort Ascending]") && slices.Contains(r.SCopyMenu, "[Sort Descending]") &&
		slices.Contains(r.SCopyMenu, "["+app.ReasonNoTable+"]") &&
		slices.Contains(r.SMainMenu, "Sort Ascending") && slices.Contains(r.SCopyMenuDefault, "Sort Ascending"),
		"the copy over %d rows: %q; controls: the main window %q, the copy at the default limit %q",
		rwLocalLimit, r.SCopyMenu, r.SMainMenu, r.SCopyMenuDefault)

	ca, mr := r.SCopyAfter, r.SMainResort
	rep.check("results-window-sort-server-keeps", r.Err == "" && r.SReSorted && mr.ShowsBase &&
		ca.ShowsBase && ca.First == "1" && ca.Loaded == so.Loaded && !ca.Key.On && ca.IDArrow == appkit.SortAscending &&
		!strings.Contains(ca.Status, "on the server") && r.SOwners == 2 &&
		r.SOwnersAfterC == 1 && r.SHeldAfterC && r.SCopyFirstAfterC == "1",
		"main re-sorted by total on the server %v (status %q, shows B %v); the copy: shows B %v, first %q, rows %d → %d, "+
			"sort %+v, arrow %d, status %q; owners %d; after C: owners %d, held %v, copy first %q",
		r.SReSorted, mr.Status, mr.ShowsBase, ca.ShowsBase, ca.First, so.Loaded, ca.Loaded, ca.Key, ca.IDArrow, ca.Status,
		r.SOwners, r.SOwnersAfterC, r.SHeldAfterC, r.SCopyFirstAfterC)
	rep.check("results-window-sort-closed", r.Left == 0 && r.MainLimitLeft == 0,
		"%d results windows left; main sort limit %d", r.Left, r.MainLimitLeft)
}
