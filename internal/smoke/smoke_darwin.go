//go:build darwin

// Package smoke runs bqui's offscreen UI smoke test: it renders the main
// window in light and dark appearance to PNGs, snapshots the accessibility
// tree, checks structural invariants, and writes report.json.
package smoke

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	dirPerm  = 0o750
	filePerm = 0o600

	maxDispatchDelay = 2 * time.Second

	editorReadyTimeout = 45 * time.Second // no GPU in the QEMU VM: Monaco boots slowly
	selfTestTimeout    = 20 * time.Second
	runTimeout         = 10 * time.Second
	loadTimeout        = 15 * time.Second
	maxReload          = 500 * time.Millisecond // QEMU without GPU; real hardware is far faster
	pollInterval       = 100 * time.Millisecond
)

// selfTestSQL has a valid statement, a syntax error, and a cursor position
// (line 3, column 8) right after "SELECT " where completion must offer items.
const selfTestSQL = "SELECT 1 AS one;\nSELEC broken;\nSELECT \n-- ligatures: -> => != <= >= <> :: || ==\n"

// ErrChecksFailed is returned when at least one smoke check fails.
var ErrChecksFailed = errors.New("smoke: checks failed")

// Check is one named assertion.
type Check struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Skipped bool   `json:"skipped,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Report is written to report.json.
type Report struct {
	Version       string        `json:"version"`
	GoVersion     string        `json:"goVersion"`
	Arch          string        `json:"arch"`
	OSVersion     string        `json:"osVersion"`
	ObjcSafe      bool          `json:"objcSafe"` // objc bridge safety valve (BQUI_OBJC_SAFE=1)
	WindowFrame   appkit.Rect   `json:"windowFrame"`
	DispatchDelay time.Duration `json:"dispatchDelayNs"`
	Screenshots   []string      `json:"screenshots"`
	Run           string        `json:"run"` // BQUI_SMOKE: "full", "quick", "quick,<flow>,…" or "only,<flow>,…"
	Checks        []Check       `json:"checks"`
	Failed        int           `json:"failed"`
}

func (r *Report) check(name string, ok bool, format string, args ...any) {
	c := Check{Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)}
	if !ok {
		r.Failed++
	}

	r.Checks = append(r.Checks, c)
}

func (r *Report) skip(name, format string, args ...any) {
	r.Checks = append(r.Checks, Check{Name: name, OK: true, Skipped: true, Detail: fmt.Sprintf(format, args...)})
}

// Start must be called from a worker goroutine. It waits for the Monaco
// editor, runs its self-test, hops to the main thread (exercising
// objc.Main), runs the remaining checks, then calls done on the main thread.
func Start(s *ui.Shell, dir, version string, done func(error)) {
	bootStart := time.Now()
	ready := s.Editor.WaitReady(editorReadyTimeout)
	bootTime := time.Since(bootStart)

	var (
		selfTest json.RawMessage
		stErr    error
	)

	var (
		runStatus string
		pageStats editor.PageStats
		psErr     error
		lsp       lspResult
		ctl       controlsResult
	)

	activation := activateApp(s)

	launchControls(s, &ctl)

	if ready {
		selfTest, stErr = s.Editor.RunSelfTest(selfTestSQL, 3, 8, selfTestTimeout)
		runStatus = runAtCursor(s)
		lsp = lspFlow(s)

		ctx, cancel := context.WithTimeout(context.Background(), selfTestTimeout)
		pageStats, psErr = s.Editor.Bridge.PageStats(ctx)

		cancel()
	}

	spec := os.Getenv(smokeEnv)
	steps := smokeSteps(&ctl)
	runs, selErr := selectFlows(spec, flowInfos(steps))

	checks := make([]func(*Report), len(steps))

	for i, st := range steps {
		if runs[st.name] {
			phase(st.name)
			checks[i] = st.run(s, dir)
		}
	}

	phase("checks")

	queued := time.Now()

	objc.Main(func() {
		rep := &Report{
			Version:       version,
			GoVersion:     runtime.Version(),
			Arch:          runtime.GOARCH,
			OSVersion:     appkit.OSVersion(),
			ObjcSafe:      objc.SafeMode(),
			DispatchDelay: time.Since(queued),
			Run:           runName(spec),
		}

		appActivationChecks(rep, activation)
		editorChecks(s, rep, ready, bootTime, selfTest, stErr)

		if ready {
			// Cursor is on line 3 ("SELECT "): only that statement runs.
			rep.check("editor-run-at-cursor", runStatus == "SELECT", "ran statement %q", runStatus)
			lspChecks(rep, lsp)

			opened := pageStats.PostsByKind["lsp:textDocument/didOpen"].N
			rep.check("editor-page-stats", psErr == nil && pageStats.RecvEnvelopes > 0 && opened > 0,
				"page received %d envelopes in %d calls, posted %d didOpen (error: %s)",
				pageStats.RecvEnvelopes, pageStats.RecvCalls, opened, errText(psErr))
		}

		if selErr != nil {
			rep.check("smoke-flows", false, "%v", selErr)
		}

		for i, st := range steps {
			if checks[i] != nil {
				checks[i](rep)
			} else if selErr == nil {
				rep.skip("flow-"+st.name, "not in this run (%s=%q)", smokeEnv, rep.Run)
			}
		}

		if err := run(s, dir, rep, done); err != nil {
			done(err)
		}
	})
}

// run performs the synchronous checks, then captures screenshots
// asynchronously and calls done exactly once (unless it returns an error).
func run(s *ui.Shell, dir string, rep *Report, done func(error)) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("smoke: %w", err)
	}

	rep.WindowFrame = objc.Send[appkit.Rect](s.Window, "frame")
	rep.check("dispatch", rep.DispatchDelay < maxDispatchDelay, "objc.Main delay %v", rep.DispatchDelay)

	structuralChecks(s, rep)

	ax := appkit.AXTree(s.Window)
	accessibilityChecks(ax, rep, appkit.IsVisible(s.Cost))

	if err := writeJSON(filepath.Join(dir, "ax.json"), ax); err != nil {
		return err
	}

	screenshots(s, dir, rep, func(err error) {
		// Last, so it covers every check above (the stacks are on stderr).
		ops := appkit.ReentrantMutations()
		rep.check("table-reentrancy", len(ops) == 0,
			"%d table mutations inside delegate callbacks %v", len(ops), ops)

		// fetchassets leaves out the Monaco files bqui never loads; a
		// request for one fails here rather than in a user's editor.
		missed, paths := editor.Misses()
		rep.check("editor-assets", missed == 0, "%d editor asset requests found no file %q", missed, paths)

		if err == nil {
			err = writeJSON(filepath.Join(dir, "report.json"), rep)
		}

		if err == nil && rep.Failed > 0 {
			err = fmt.Errorf("%w: %d of %d", ErrChecksFailed, rep.Failed, len(rep.Checks))
		}

		done(err)
	})

	return nil
}

func structuralChecks(s *ui.Shell, rep *Report) {
	menu := objc.Msg(s.NSApp, "mainMenu")
	menus := objc.Send[int64](menu, "numberOfItems")
	rep.check("main-menu", menus == 7, "%d top-level menus", menus)

	// Every command shows a symbol: an item without one leaves a gap
	// beside the items AppKit and bqui give images.
	bare := appkit.MenuItemsWithoutImage(s.NSApp)
	rep.check("menu-symbols", len(bare) == 0, "items without an image: %s", strings.Join(bare, "; "))

	tb := objc.Msg(s.Window, "toolbar")
	items := 0
	if tb != objc.Nil {
		items = len(objc.ArrayItems(objc.Msg(tb, "items")))
	}

	rep.check("toolbar", items >= 8, "%d toolbar items", items)

	panes := len(objc.ArrayItems(objc.Msg(s.Split, "splitViewItems")))
	rep.check("split-panes", panes == 3, "%d panes (sidebar, content, inspector)", panes)

	rows := s.Explorer.Outline.Rows()
	rep.check("sidebar-rows", rows >= 2, "%d visible outline rows", rows)

	wins := s.Windows()
	rep.check("app-windows", len(wins) == 1 && wins[0] == s && s.Main() == s,
		"%d windows; the smoke window is main: %v", len(wins), s.Main() == s)
}

// phase logs a timestamped marker so AppKit log lines can be attributed.
func phase(name string) {
	fmt.Fprintf(os.Stderr, "%s smoke phase: %s\n", time.Now().Format("15:04:05.000"), name)
}

// onMain runs fn on the main thread and waits for it.
func onMain(fn func()) {
	done := make(chan struct{})

	objc.Main(func() { fn(); close(done) })
	<-done
}

// waitMain polls cond on the main thread until it holds or timeout elapses.
func waitMain(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		var ok bool

		onMain(func() { ok = cond() })

		if ok {
			return true
		}

		time.Sleep(pollInterval)
	}

	return false
}

// exploreResult captures what the explorer flow observed.
type exploreResult struct {
	Roots, Datasets, SampleTables, ScaleRows int
	ShardGroup                               bool
	ScaleReload, MaxReload                   time.Duration
	SchemaFields                             int
	SchemaRows                               int64
	SchemaSegment                            int
	ModelFields                              int
	ModelRows                                int64
	ModelSegment                             int
	DatasetDetails                           int64
	DatasetSegment                           int
	FilterRows                               int64
	SegGeometry                              string
	Errors                                   []string
	// FilterRestore reports whether clearing a filter showed the tree as
	// before it (FilterDetail says what was seen).
	FilterRestore bool
	FilterDetail  string
	// ReclickOther / ReclickRestored verify re-clicking an already-selected
	// explorer item after inspecting another object.
	ReclickOther    string
	ReclickRestored bool
}

// filterView is the explorer as the filter-restore check sees it: rows,
// which fixture containers are expanded and the recorded keys.
type filterView struct {
	Rows     int64
	Expanded [4]bool // samples, scale, demo, google_analytics_sample
	Keys     string
}

// exploreFlow drives the explorer through the real UI path: expanding via
// the outline view (which fires the will-expand delegate), selecting rows
// (which fires the inspector), filtering, and loading a 2000-table dataset.
func exploreFlow(s *ui.Shell, dir string) exploreResult {
	var r exploreResult

	m := s.Explorer.Model
	out := s.Explorer.Outline

	find := func(project, dataset, name string) uint64 {
		var id uint64

		onMain(func() { id, _ = m.Find(project, dataset, name) })

		if id == 0 {
			r.Errors = append(r.Errors, "missing node "+project+"."+dataset+"."+name)
		}

		return id
	}

	expand := func(id uint64) bool {
		if id == 0 {
			return false
		}

		onMain(func() { out.Expand(id, false) })

		ok := waitMain(loadTimeout, func() bool { return m.Loaded(id) })
		if !ok {
			r.Errors = append(r.Errors, fmt.Sprintf("node %d did not load", id))
		}

		return ok
	}

	onMain(func() { r.Roots = len(m.Children(app.RootID)) })

	pub := find("bigquery-public-data", "", "")
	if expand(pub) {
		onMain(func() { r.Datasets = len(m.Children(pub)) })
	}

	samples := find("bigquery-public-data", "samples", "")
	if expand(samples) {
		onMain(func() { r.SampleTables = len(m.Children(samples)) })
	}

	ga := find("bigquery-public-data", "google_analytics_sample", "")
	if expand(ga) {
		var id uint64

		onMain(func() { id, _ = m.Find("bigquery-public-data", "google_analytics_sample", "ga_sessions_") })

		r.ShardGroup = id != 0
	}

	demo := find(app.FakeProject, "", "")
	expand(demo)

	scale := find(app.FakeProject, app.FakeScaleDataset, "")
	if expand(scale) {
		onMain(func() {
			r.ScaleRows = len(m.Children(scale))
			r.ScaleReload = s.Explorer.LastReload
		})
	}

	// Clearing a filter shows the tree as before: ga, which the user
	// folded and "ga_sess" opens, is folded again; the rest stays open.
	expanded := func() [4]bool {
		return [4]bool{out.IsExpanded(samples), out.IsExpanded(scale), out.IsExpanded(demo), out.IsExpanded(ga)}
	}

	var before, after filterView

	onMain(func() {
		out.Collapse(ga, false)
		before = filterView{out.Rows(), expanded(), strings.Join(m.ExpandedKeys(), ",")}
	})
	onMain(func() { s.Explorer.SetFilter("shakes") })
	onMain(func() { r.FilterRows = out.Rows() })
	onMain(func() { s.Explorer.SetFilter("ga_sess") })
	onMain(func() {
		s.Explorer.SetFilter("")
		after = filterView{out.Rows(), expanded(), strings.Join(m.ExpandedKeys(), ",")}
	})

	r.FilterRestore = before == after && before.Expanded == [4]bool{true, true, true, false}
	r.FilterDetail = fmt.Sprintf("before %+v, after clearing %+v", before, after)

	expand(ga) // later flows find it open

	// Dataset: details only.
	onMain(func() { out.Select(samples) })
	waitMain(loadTimeout, func() bool { return s.Inspector.DetailRows() > 0 && s.Inspector.Current().Kind == app.KindDataset })
	onMain(func() {
		r.DatasetDetails = s.Inspector.DetailRows()
		r.DatasetSegment = s.Inspector.Segment()
	})

	// Nested table: schema tab, plus re-click after inspecting another object.
	if nested := find("bigquery-public-data", "samples", "github_nested"); nested != 0 {
		onMain(func() { out.Select(nested) })
		waitMain(loadTimeout, func() bool {
			return s.Inspector.Current().Name == "github_nested" && s.Inspector.SchemaFields() > 0
		})
		onMain(func() {
			r.SchemaFields = s.Inspector.SchemaFields()
			r.SchemaRows = s.Inspector.SchemaRows()
			r.SchemaSegment = s.Inspector.Segment()
		})

		other := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "users"}
		onMain(func() { s.Inspector.Show(other) })
		waitMain(loadTimeout, func() bool {
			return s.Inspector.Current().Name == "users" && s.Inspector.TableLoaded()
		})
		onMain(func() {
			r.ReclickOther = s.Inspector.Current().Name
			appkit.ClickItem(out, nested, 1, 0)
		})
		waitMain(loadTimeout, func() bool {
			return s.Inspector.Current().Name == "github_nested" && s.Inspector.TableLoaded()
		})
		onMain(func() {
			r.ReclickRestored = s.Inspector.Current().Name == "github_nested"
		})
	}

	if ml := find("bigquery-public-data", "ml_datasets", ""); expand(ml) {
		if model := find("bigquery-public-data", "ml_datasets", "bqml_kmeans_model"); model != 0 {
			inspectModel(s, model, dir, &r)
		}
	}

	onMain(func() {
		r.MaxReload = s.Explorer.MaxReload
		r.SegGeometry = s.Inspector.SegmentGeometry()
	})

	return r
}

func explorerChecks(rep *Report, r exploreResult) {
	rep.check("explorer-flow", len(r.Errors) == 0, "errors: %v", r.Errors)
	rep.check("explorer-projects", r.Roots == 2, "%d pinned projects", r.Roots)
	rep.check("explorer-datasets", r.Datasets == 10, "%d datasets in bigquery-public-data", r.Datasets)
	rep.check("explorer-tables", r.SampleTables == 7, "%d tables in samples", r.SampleTables)
	rep.check("explorer-shards", r.ShardGroup, "ga_sessions_ shard group present: %v", r.ShardGroup)
	rep.check("explorer-scale", r.ScaleRows == app.FakeScaleTables && r.ScaleReload < maxReload,
		"%d tables; main-thread reload %v (max over run %v)", r.ScaleRows, r.ScaleReload.Round(time.Millisecond), r.MaxReload.Round(time.Millisecond))
	rep.check("explorer-filter", r.FilterRows >= 3 && r.FilterRows <= 6, "%d rows visible for filter \"shakes\"", r.FilterRows)
	rep.check("explorer-filter-restores-expansion", r.FilterRestore, "%s", r.FilterDetail)
	rep.check("inspector-dataset", r.DatasetDetails > 3 && r.DatasetSegment == 1, "%d detail rows, segment %d", r.DatasetDetails, r.DatasetSegment)
	rep.check("inspector-schema", r.SchemaFields > 20 && r.SchemaRows > 5 && r.SchemaSegment == 0,
		"%d fields (%d top-level rows), segment %d", r.SchemaFields, r.SchemaRows, r.SchemaSegment)
	// bqml_kmeans_model: one "Input features (13)" group, expanded.
	rep.check("inspector-model-schema", r.ModelFields == 14 && r.ModelRows == 14 && r.ModelSegment == 0,
		"%d schema handles, %d visible rows, segment %d", r.ModelFields, r.ModelRows, r.ModelSegment)
	rep.check("explorer-reclick-inspects", r.ReclickOther == "users" && r.ReclickRestored,
		"other %q, restored %v", r.ReclickOther, r.ReclickRestored)
	rep.Screenshots = append(rep.Screenshots, modelShot)
}

// modelShot is the inspector showing bqml_kmeans_model's schema tab.
const modelShot = "pane-inspector-model.png"

// inspectModel selects the bqml_kmeans_model explorer node and records
// its schema tab: the model's columns under open group rows.
func inspectModel(s *ui.Shell, node uint64, dir string, r *exploreResult) {
	onMain(func() { s.Explorer.Outline.Select(node) })

	ok := waitMain(loadTimeout, func() bool {
		return s.Inspector.Current().Name == "bqml_kmeans_model" && !objc.Send[bool](s.Inspector.SegmentView(), "isHidden")
	})
	if !ok {
		r.Errors = append(r.Errors, "model metadata did not load")
	}

	onMain(func() {
		r.ModelFields = s.Inspector.SchemaFields()
		r.ModelRows = s.Inspector.SchemaRows()
		r.ModelSegment = s.Inspector.Segment()

		if err := capturePane(s.Inspector.View, filepath.Join(dir, modelShot)); err != nil {
			r.Errors = append(r.Errors, modelShot+": "+err.Error())
		}
	})
}

// runAtCursor triggers "Run Statement at Cursor" (page → Go → bqls
// statements → shell) and waits for the results status to change.
// runAtCursor triggers "Run Statement at Cursor" (page → Go → bqls
// statements → runner) and returns the title of the run it started (the
// statement's first line) once that run finished.
func runAtCursor(s *ui.Shell) string {
	var before *app.Run

	onMain(func() { before = s.Results.Current() })
	onMain(func() { s.Editor.RequestRun(true) })

	var run *app.Run

	waitMain(runTimeout, func() bool {
		run = s.Results.Current()

		return run != nil && run != before
	})

	if run == nil || run == before {
		return ""
	}

	<-run.Done()

	return run.Snapshot().Title
}

// resultsResult captures what the results flow observed.
type resultsResult struct {
	ErrorStatus, CancelStatus, PreviewStatus, DoneStatus       string
	BannerTitle, BannerDetail, AuthTitle, AuthHint, BannerShot string
	BannerHiddenAfter                                          bool
	ProjectChoices                                             []string
	PreviewRows                                                int64
	PreviewTab                                                 bool // the inspector shows its Preview tab
	Rows, Lines                                                int64
	TableRows                                                  int
	Gutter                                                     []string
	NestedLines                                                int
	NullText                                                   appkit.CellText
	Separators                                                 int
	JSONRow                                                    string
	SepInside                                                  bool
	SepDetail                                                  string
}

// waitRun runs start on the main thread and waits for the resulting run.
func waitRun(s *ui.Shell, start func()) *app.Run {
	var before, run *app.Run

	onMain(func() { before = s.Results.Current() })
	onMain(start)
	onMain(func() { run = s.Results.Current() })

	if run == nil || run == before {
		return nil
	}

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
	}

	// Let the final OnUpdate land on the main thread.
	waitMain(loadTimeout, func() bool {
		return s.Results.StatusText() != "" && !strings.HasPrefix(s.Results.StatusText(), "Running")
	})

	return run
}

// resultsFlow runs queries through the shell and inspects the grid exactly
// as the table renders it.
func resultsFlow(s *ui.Shell, dir string) resultsResult {
	var r resultsResult

	onMain(func() { r.ProjectChoices = s.ProjectChoices() })

	waitRun(s, func() { s.RunSQL("SELEC broken") })
	onMain(func() {
		r.ErrorStatus = s.Status()
		r.BannerTitle, r.BannerDetail, _ = s.Results.Banner.Text()
	})

	// A long credentials error is explained and wraps inside the banner.
	onMain(func() { s.Results.ShowProblem(app.Explain(errors.New(smokeAuthError))) })
	time.Sleep(settleDelay)
	onMain(func() {
		r.AuthTitle, _, r.AuthHint = s.Results.Banner.Text()
		r.BannerShot = "error-banner.png"

		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.BannerShot)); err != nil {
			r.BannerShot = "✕ " + err.Error()
		}
	})

	onMain(func() { s.RunSQL("SELECT order_id FROM orders LIMIT 10") })
	time.Sleep(100 * time.Millisecond)
	onMain(s.Stop)
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Status(), "Cancelled") })
	onMain(func() { r.CancelStatus = s.Status() })

	// The explorer's Preview fills the inspector's Preview tab; Results
	// keep the cancelled query.
	events := app.ObjectInfo{Kind: app.KindTable, Project: app.FakeProject, Dataset: "analytics", Name: "events"}

	onMain(func() { s.Preview(events) })
	waitMain(loadTimeout, func() bool {
		run := s.Inspector.PreviewPane().Current()

		return s.Inspector.Current().FullID() == events.FullID() && run != nil && run.Snapshot().State == app.RunDone
	})
	onMain(func() {
		if run := s.Inspector.PreviewPane().Current(); run != nil {
			if g := run.Snapshot().Grid; g != nil {
				r.PreviewRows, _, _ = g.Size()
			}
		}

		r.PreviewTab = s.Inspector.Segment() == 2
		r.PreviewStatus = s.Status()
	})

	run := waitRun(s, func() { s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5000") })
	if run == nil {
		return r
	}

	onMain(func() { inspectGrid(s, run, &r) })

	return r
}

// inspectGrid reads the finished grid back through the table (main thread).
func inspectGrid(s *ui.Shell, run *app.Run, r *resultsResult) {
	r.DoneStatus = s.Status()
	r.BannerHiddenAfter = !s.Results.Banner.Visible()
	g := run.Snapshot().Grid

	if g == nil {
		return
	}

	r.Rows, r.Lines, _ = g.Size()
	t := s.Results.Table
	r.TableRows = t.Rows()

	for line := range 8 {
		r.Gutter = append(r.Gutter, t.VisibleText(line, "__row").Text)

		if t.VisibleText(line, "__row").Text == "" {
			r.NestedLines++
		}
	}

	// Order 3 (row index 2) has a NULL customer.tier (column c3).
	if first, err := g.FirstLine(2); err == nil {
		r.NullText = t.VisibleText(int(first), "c3")
	}

	for line := range 40 {
		if s.Results.Table.VisibleText(line, "__row").Text != "" && line > 0 {
			r.Separators++
		}
	}

	if row, err := g.Row(3); err == nil {
		r.JSONRow = string(results.AppendRowJSON(nil, g.Fields(), row))
	}

	// Line 0 is order 1's only line: its separator must be visible and lie
	// on the row view's bottom edge (inside its bounds).
	rb, sf, vis := t.SeparatorGeometry(0)
	inside := sf.Size.Height > 0 && sf.Origin.Y >= rb.Origin.Y && sf.Origin.Y+sf.Size.Height <= rb.Origin.Y+rb.Size.Height+0.5
	r.SepInside = vis && inside && sf.Size.Width >= rb.Size.Width-1
	r.SepDetail = fmt.Sprintf("row bounds %+v, separator %+v, visible %v", rb, sf, vis)

	// Leave the nested items.* columns in view for screen captures.
	t.ScrollToColumn("c" + strconv.Itoa(len(g.Columns())-1))
}

// jobsResult captures what the job-history flow observed.
type jobsResult struct {
	JobRows                 int64
	HistoryMine, HistoryAll int
	FirstJob, LastRun       string
	FirstUser               string
	InspectorTitle          string
	InspectorRows           int64
	SQLColors               int // text colors of the job's SQL row
	SQLColorsAfterTheme     int
	// RowsBeforeTheme and RowsAfterTheme are the inspector details' and
	// Job information's visible rows around a theme change.
	RowsBeforeTheme, RowsAfterTheme [2]int64
	ReopenedRows                    int64
	ReopenedStatus                  string
	// MenuPing is how long an objc.Main closure waited while a context
	// menu over History stayed open for historySQLMenuOpen, and
	// MenuStalls the stalls the watchdog counted meanwhile.
	MenuPing   time.Duration
	MenuStalls int64
	// NoteLoading, NoteRows and NoteNoMatch are the jobs list's empty-state
	// note while loading, with rows, and for a search with no match.
	NoteLoading, NoteRows, NoteNoMatch shownText
}

// shownText is a note's text and whether it shows.
type shownText struct {
	Text  string
	Shown bool
}

// jobsFlow exercises Job information, History and reopening past results.
func jobsFlow(s *ui.Shell) jobsResult {
	var r jobsResult

	onMain(func() {
		if run := s.Results.Current(); run != nil && run.Snapshot().Job != nil {
			r.LastRun = run.Snapshot().Job.JobID
		}

		s.SelectTab(ui.TabJob)
	})
	waitMain(loadTimeout, func() bool { return s.Job.Rows() > 5 })
	onMain(func() { r.JobRows = s.Job.Rows() })

	onMain(func() {
		s.SelectTab(ui.TabHistory)
		s.History.SetScope(ui.HistoryScopeMine)
		// The first page's reply is posted later: the list is loading.
		r.NoteLoading.Text, r.NoteLoading.Shown = s.History.NoteText()
	})
	waitMain(loadTimeout, func() bool { return len(s.History.Model.Rows()) > 0 && !s.History.Model.Loading() })
	onMain(func() {
		rows := s.History.Model.Rows()
		r.HistoryMine = len(rows)
		r.FirstJob, r.FirstUser = rows[0].Ref.JobID, rows[0].User
		r.NoteRows.Text, r.NoteRows.Shown = s.History.NoteText()
		s.History.SetFilter("zzz-no-such-job")
	})
	// With more than a page of jobs the search pages on first.
	waitMain(loadTimeout, func() bool { return !s.History.Model.Loading() })
	onMain(func() {
		r.NoteNoMatch.Text, r.NoteNoMatch.Shown = s.History.NoteText()
		s.History.SetFilter("")
		s.History.Table.SelectRows(0, 0)
	})

	waitMain(loadTimeout, func() bool { return s.Inspector.DetailRows() > 3 })
	onMain(func() {
		r.InspectorTitle = s.Inspector.Current().Name
		r.InspectorRows = s.Inspector.DetailRows()
	})
	// The rows above may still be the previous object's: wait for the job.
	waitMain(loadTimeout, func() bool { return s.Inspector.SQLColorCount() >= 2 })
	onMain(func() {
		r.SQLColors = s.Inspector.SQLColorCount()

		// A theme change recolors the SQL and keeps the rows expanded.
		r.RowsBeforeTheme = [2]int64{s.Inspector.DetailRows(), s.Job.Rows()}
		s.ApplyTheme("Midnight")
		r.RowsAfterTheme = [2]int64{s.Inspector.DetailRows(), s.Job.Rows()}
		r.SQLColorsAfterTheme = s.Inspector.SQLColorCount()
		s.ApplyTheme("Default")
	})

	// An open context menu is not a stall: main-thread work keeps running
	// while AppKit tracks it, the watchdog's ping included.
	stalls0 := ui.Stalls()
	r.MenuPing = historySQLMenuPing(s, 0)
	r.MenuStalls = ui.Stalls() - stalls0

	// Reopen the newest job's results.
	var ref bq.JobRef

	onMain(func() { ref = s.History.Model.Rows()[0].Ref })

	if run := waitRun(s, func() { s.ShowRun(s.Runner.OpenJob(ref)) }); run != nil {
		if g := run.Snapshot().Grid; g != nil {
			r.ReopenedRows, _, _ = g.Size()
		}
	}

	onMain(func() { r.ReopenedStatus = s.Status() })

	// Project-wide history includes other users and pages on.
	onMain(func() { s.History.SetScope(ui.HistoryScopeProject) })
	waitMain(loadTimeout, func() bool { return len(s.History.Model.Rows()) >= app.HistoryPage && !s.History.Model.Loading() })
	onMain(func() { r.HistoryAll = len(s.History.Model.Rows()) })

	return r
}

// valueResult captures the JSON view and value inspector flow.
type valueResult struct {
	JSONRows     int64
	FirstJSON    string
	ValueRows    int64
	SelectedPath string
}

func valueFlow(s *ui.Shell) valueResult {
	var r valueResult

	onMain(func() { s.SelectTab(ui.TabJSON) })
	waitMain(loadTimeout, func() bool { return s.JSON.Rows() == 5000 })
	onMain(func() {
		r.JSONRows = s.JSON.Rows()
		r.FirstJSON = s.JSON.Line(0)
	})

	// Order 3 (row 2): item 0 has two tags, so its second visual line holds
	// items[0].tags[1]. items.tags is leaf column 7.
	onMain(func() {
		g := s.Results.Current().Snapshot().Grid
		if first, err := g.FirstLine(2); err == nil {
			s.Results.InspectCell(int(first)+1, 7)
		}
	})
	waitMain(loadTimeout, func() bool { _, p := s.Inspector.ValueRows(); return p != "" })
	onMain(func() { r.ValueRows, r.SelectedPath = s.Inspector.ValueRows() })

	return r
}

// planResult captures the execution details/graph flow.
type planResult struct {
	DetailRows int64
	Nodes      int
	Inspector  string
}

func planFlow(s *ui.Shell) planResult {
	var r planResult

	onMain(func() { s.SelectTab(ui.TabPlan) })
	waitMain(loadTimeout, func() bool { return s.Plan.Rows() > 0 })
	onMain(func() { r.DetailRows = s.Plan.Rows() })

	onMain(func() { s.SelectTab(ui.TabGraph) })
	onMain(func() {
		r.Nodes = s.Graph.Nodes()
		s.Graph.SelectStage(9) // the join
	})
	waitMain(loadTimeout, func() bool { return strings.HasPrefix(s.Inspector.Current().Name, "S09") })
	onMain(func() { r.Inspector = s.Inspector.Current().Name })

	return r
}

// exportResult captures the export flow.
type exportResult struct {
	CSVLines, NDJSONLines, GridLines int64
	Status                           string
	Err                              string
	Replaced                         replacedResult
	Button                           exportButtonResult
	Excel                            excelResult
}

func exportFlow(s *ui.Shell, dir string) exportResult {
	var r exportResult

	if err := os.MkdirAll(dir, dirPerm); err != nil {
		r.Err = err.Error()

		return r
	}

	exportOne := func(name string, f export.Format) string {
		path := filepath.Join(dir, name)

		onMain(func() {
			src, _, _ := app.RunExportSource(s.Results.Current(), false)
			_, r.GridLines, _ = s.Results.Current().Snapshot().Grid.Size()
			s.ExportTo(src, path, f, export.Options{}, nil)
		})
		waitMain(loadTimeout, func() bool { return s.LastExport().Done && s.LastExport().Path == path })
		onMain(func() {
			r.Status = s.Message().Text
			if err := s.LastExport().Err; err != nil {
				r.Err = err.Error()
			}
		})

		return path
	}

	countLines := func(path string) int64 {
		b, err := os.ReadFile(path)
		if err != nil {
			return -1
		}

		return int64(strings.Count(string(b), "\n"))
	}

	r.CSVLines = countLines(exportOne("export.csv", export.CSV))
	r.NDJSONLines = countLines(exportOne("export.ndjson", export.NDJSON))
	r.Replaced = exportReplacedFlow(s, dir)
	r.Button = exportButtonFlow(s, dir) // ends on the 5,000-row result
	r.Excel = excelFlow(s)

	return r
}

// workspaceResult captures the workbooks, autosave, session, runs-per-file
// and local history flow.
type workspaceResult struct {
	FirstQuery, FirstTitle              string
	Autosaved, SwitchedBack, SecondSave bool
	Renamed, RenamedTitle               string
	RenameFocused                       bool     // Monaco had text focus before the swaps
	RenameConsole                       []string // console errors the swaps logged
	NewWorkbook, WorkbookTitle          string
	Workbooks                           []string
	SessionID, SessionAfter             string
	SessionEnded                        bool
	FileRuns, OtherFileRuns             int
	RunsTab                             string
	HistoryTab                          int
	HistoryScopes, HistoryColumns       []string
	HistoryRunsShown                    bool   // Runs scope: runs list shown, jobs table hidden
	HistoryRunsCount                    string // header count in the Runs scope
	HistoryRunsListed                   int
}

func workspaceFlow(s *ui.Shell) workspaceResult {
	const text = "SELECT 1 AS smoke_saved"

	var r workspaceResult

	sqlIs := func(want string) func() bool {
		return func() bool { return strings.TrimSpace(s.Workspace.Tab().SQL) == want }
	}

	body := func(path string) string {
		_, b, _ := store.ReadQuery(path)

		return strings.TrimSpace(b)
	}

	// The first launch made workbook-<today>/Untitled-1 the open query.
	first, _ := s.Workspace.CurrentQuery()
	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		r.FirstQuery, r.FirstTitle = first.Workbook+"/"+first.Name, s.Workspace.Title()
	})

	// Edits autosave to the file.
	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(text) })
	waitMain(loadTimeout, sqlIs(text))
	_ = s.Workspace.Flush()
	r.Autosaved = body(first.Path) == text

	// New query, then switch back: the second query was saved on the way.
	onMain(s.NewQuery)
	waitMain(loadTimeout, sqlIs(""))
	second, _ := s.Workspace.CurrentQuery()
	onMain(func() { s.Editor.InsertText("SELECT 2 AS second") })
	waitMain(loadTimeout, sqlIs("SELECT 2 AS second"))
	onMain(func() { s.OpenLibraryQuery(first.Path) })
	r.SwitchedBack = waitMain(loadTimeout, sqlIs(text))
	r.SecondSave = second.Name == "Untitled-2" && body(second.Path) == "SELECT 2 AS second"

	// Rename the open query (the title follows), then make a new workbook
	// with its first query and rename it, all in one main-loop turn with
	// the editor focused: the model swaps must not log Monaco's
	// "Unexpected error during occurrence request".
	onMain(s.Editor.Focus)
	waitFor(loadTimeout, func() bool {
		var p struct {
			TextFocus bool `json:"textFocus"`
		}

		raw, err := s.Editor.ProbeOptions(loadTimeout)
		r.RenameFocused = err == nil && json.Unmarshal(raw, &p) == nil && p.TextFocus

		return r.RenameFocused
	})
	errs0, _ := s.Editor.Diagnostics()

	onMain(func() {
		s.MoveQuery(first, first.Workbook, "smoke query")

		if q, ok := s.Workspace.CurrentQuery(); ok {
			r.Renamed = q.Name
		}

		r.RenamedTitle = s.Workspace.Title()

		s.NewWorkbook()

		q, _ := s.Workspace.CurrentQuery()
		for _, w := range s.Workspace.Library().MustWorkbooks() {
			if w.Name == q.Workbook {
				s.RenameWorkbookTo(w, "reports")
			}
		}

		q, _ = s.Workspace.CurrentQuery()
		r.NewWorkbook, r.WorkbookTitle, r.Workbooks = q.Workbook+"/"+q.Name, s.Workspace.Title(), s.Workbooks.Workbooks()
	})

	// The probe's reply follows every message the page sent while handling
	// the swaps, console errors included.
	_, _ = s.Editor.ProbeOptions(loadTimeout)
	errs, _ := s.Editor.Diagnostics()
	r.RenameConsole = errs[len(errs0):]

	// Session mode: the first run creates a session, the next joins it.
	onMain(s.ToggleSessionMode)
	waitRun(s, func() { s.RunSQL("CREATE TEMP TABLE smoke_t AS SELECT 1 AS x") })
	_, r.SessionID = s.Workspace.SessionMode()
	waitRun(s, func() { s.RunSQL("SELECT x FROM smoke_t") })
	_, r.SessionAfter = s.Workspace.SessionMode()
	waitRun(s, s.EndSession)
	on, id := s.Workspace.SessionMode()
	r.SessionEnded = !on && id == ""

	// Runs per file: the two session runs belong to reports/Untitled-1; the
	// renamed query keeps the runs made before (same file ID).
	waitMain(loadTimeout, func() bool { return len(s.Runs.Runs()) >= 2 })
	onMain(func() { r.FileRuns, r.RunsTab = len(s.Runs.Runs()), s.History.ScopeLabels()[ui.HistoryScopeRuns] })
	onMain(func() {
		q, _ := s.Workspace.Library().Find(filepath.Join(s.Workspace.Library().Root, first.Workbook, "smoke query.sql"))
		s.OpenLibraryQuery(q.Path)
	})
	waitMain(loadTimeout, func() bool { return len(s.Runs.Runs()) != r.FileRuns })
	onMain(func() { r.OtherFileRuns = len(s.Runs.Runs()) })

	// View ▸ Bottom Pane ▸ History (⌘Y) shows the History tab: Runs, My jobs and
	// Project jobs. The Runs scope lists the open query's runs.
	_, _, count, _ := s.History.HeaderViews()
	countIs := func() bool {
		return appkit.StringValue(count) == app.CountInt(int64(len(s.Runs.Runs())))+" runs"
	}

	onMain(func() {
		s.ShowHistory()
		r.HistoryTab = s.SelectedTab()
		r.HistoryScopes = s.History.ScopeLabels()
		r.HistoryColumns = s.History.Table.ColumnIDs()
		s.History.SetScope(ui.HistoryScopeRuns)
	})
	waitMain(loadTimeout, func() bool { return countIs() && len(s.Runs.Runs()) == r.OtherFileRuns })
	onMain(func() {
		r.HistoryRunsShown = appkit.IsVisible(s.Runs.View) && !appkit.IsVisible(s.History.Table.Scroll)
		r.HistoryRunsCount, r.HistoryRunsListed = appkit.StringValue(count), len(s.Runs.Runs())
		s.SelectTab(ui.TabResults)
	})

	return r
}

// themeResult captures switching, importing and restoring themes.
type themeResult struct {
	MidnightEditor, ImportEditor, DefaultEditor string
	MidnightDark, ImportDark                    bool
	NullColored, KeyColored                     bool
	JSONSpans                                   int
	Imported, ImportErr                         string
	ImportSaved                                 bool
	Themes                                      int
	Shot                                        string
}

const smokeVSCodeTheme = `{
	// Light VS Code theme with comments and trailing commas.
	"name": "Smoke Light", "type": "light",
	"colors": { "editor.background": "#fdf6e3", "editor.foreground": "#586e75", },
	"tokenColors": [
		{ "scope": "keyword", "settings": { "foreground": "#859900", "fontStyle": "bold" } },
		{ "scope": "string", "settings": { "foreground": "#2aa198" } },
	],
}`

func themeFlow(s *ui.Shell, dir string) themeResult {
	var r themeResult

	editorTheme := func(want string) string {
		waitMain(loadTimeout, func() bool { return s.Editor.AppliedTheme() == want })

		return s.Editor.AppliedTheme()
	}

	// Midnight is dark-only: app, editor, grid and JSON all switch.
	onMain(func() { s.ApplyTheme("Midnight"); s.SelectTab(ui.TabJSON) })
	r.MidnightEditor = editorTheme("bqui-dark")
	onMain(func() {
		r.MidnightDark = s.Dark()
		r.NullColored = s.Results.NullColor != objc.Nil

		if s.JSON.Rows() > 0 {
			c := s.JSON.Cell(0)
			r.JSONSpans = len(c.Spans)

			for _, sp := range c.Spans {
				if sp.Color != objc.Nil && sp.Color == s.JSON.KeyColor() {
					r.KeyColored = true
				}
			}
		}
	})

	time.Sleep(settleDelay)
	onMain(func() {
		r.Shot = "theme-midnight.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})

	path := filepath.Join(dir, "smoke-vscode-theme.json")
	if err := os.WriteFile(path, []byte(smokeVSCodeTheme), 0o600); err != nil {
		r.ImportErr = err.Error()

		return r
	}

	onMain(func() {
		t, err := s.ImportVSCodeTheme(path)
		if err != nil {
			r.ImportErr = err.Error()

			return
		}

		r.Imported = s.Theme.Name
		_, statErr := os.Stat(t.Path)
		r.ImportSaved = statErr == nil
		r.Themes = len(s.Themes)
	})
	r.ImportEditor = editorTheme("bqui-light")
	onMain(func() { r.ImportDark = s.Dark() })

	onMain(func() { s.ApplyTheme("Default"); s.SelectTab(ui.TabResults) })
	r.DefaultEditor = s.Editor.AppliedTheme()

	return r
}

// prefsResult captures the Settings window and query guards.
type prefsResult struct {
	BadErr, LimitedErr, Shot string
	Limited, Unlimited       app.RunState
	WindowShown              bool
}

func prefsFlow(s *ui.Shell, dir string) prefsResult {
	var r prefsResult

	onMain(func() {
		s.ShowPreferences()
		r.WindowShown = objc.Send[bool](s.PreferencesWindow(), "isVisible")

		if err := s.ApplyPreferences(store.PreferenceText{MaxBytesBilled: "lots"}); err != nil {
			r.BadErr = err.Error()
		}
	})

	time.Sleep(settleDelay)
	onMain(func() {
		r.Shot = "settings.png"
		if err := appkit.WriteWindowPNG(s.PreferencesWindow(), filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}

		objc.Msg(s.PreferencesWindow(), "orderOut:", objc.Nil)
	})

	// The fake bills 10 MiB: a 1 MB guard must fail the run like BigQuery.
	onMain(func() { _ = s.ApplyPreferences(store.PreferenceText{MaxBytesBilled: "1 MB", Location: "US"}) })

	if run := waitRun(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 5") }); run != nil {
		snap := run.Snapshot()
		r.Limited = snap.State

		if snap.Err != nil {
			r.LimitedErr = snap.Err.Error()
		}
	}

	onMain(func() { _ = s.ApplyPreferences(store.PreferenceText{}) })

	if run := waitRun(s, func() { s.RunSQL("SELECT order_id FROM orders LIMIT 5") }); run != nil {
		r.Unlimited = run.Snapshot().State
	}

	return r
}

// inspectResult captures inspector previews and starred datasets.
type inspectResult struct {
	TablePreview, ViewPreview      app.RunState
	TableRows, ViewRows            int64
	ViewPrompt, StayedOnPreview    bool
	PromptShown                    bool
	PromptOver                     []string // text printed over the view prompt
	PromptShot                     string
	Prompt                         viewPromptResult
	Limit                          viewLimitResult
	Size                           previewSizeResult
	WarningTitle, Shot, Err        string
	StarredRoots, StarredDatasets  int
	StarredIcon, UnstarredRestored bool
}

func inspectFlow(s *ui.Shell, dir string) inspectResult {
	var r inspectResult

	m, out := s.Explorer.Model, s.Explorer.Outline

	load := func(project, dataset string) {
		var id uint64

		onMain(func() {
			id, _ = m.Find(project, dataset, "")
			m.Expand(id)
			out.Expand(id, false)
		})
		waitMain(loadTimeout, func() bool { return m.Loaded(id) })
	}

	sel := func(project, dataset, name string) bool {
		var (
			id uint64
			ok bool
		)

		onMain(func() {
			if id, ok = m.Find(project, dataset, name); ok {
				out.Select(id)
			}
		})

		return ok && waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == name && s.Inspector.TableLoaded() })
	}

	runDone := func() (app.RunState, int64) {
		waitMain(loadTimeout, func() bool {
			run := s.Inspector.PreviewPane().Current()

			return run != nil && run.Snapshot().State != app.RunRunning && run.Snapshot().State != app.RunFetching
		})

		run := s.Inspector.PreviewPane().Current()
		if run == nil {
			return app.RunCancelled, 0
		}

		snap := run.Snapshot()

		var rows int64
		if snap.Grid != nil {
			rows, _, _ = snap.Grid.Size()
		}

		return snap.State, rows
	}

	// The explorer lists a project's datasets and a dataset's tables only
	// when they open. The explorer flow usually opens them first, but
	// vm-smoke-only can run this flow alone, so open them here.
	load("bigquery-public-data", "")
	load("bigquery-public-data", "samples")

	// A table previews right away when the Preview tab is chosen.
	if !sel("bigquery-public-data", "samples", "shakespeare") {
		r.Err = "shakespeare not selectable"

		return r
	}

	onMain(func() { s.Inspector.SelectSegment(2) })
	r.TablePreview, r.TableRows = runDone()

	// A view keeps the Preview tab but asks before running its query.
	load(app.FakeProject, "")
	load(app.FakeProject, "analytics")

	if !sel(app.FakeProject, "analytics", "v_active_users") {
		r.Err = "view not selectable"

		return r
	}

	r.Prompt = readViewPrompt(s)

	// Nothing else prints over the prompt (the empty text is centered on
	// the same holder).
	onMain(func() {
		layoutWindow(s.Window)

		holder, prompt, _ := s.Inspector.ViewPromptViews()
		r.PromptShown = appkit.IsVisible(prompt)
		r.PromptOver = appkit.TextsOver(holder, prompt)
	})
	time.Sleep(settleDelay)
	onMain(func() {
		r.PromptShot = "inspector-view-prompt.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.PromptShot)); err != nil {
			r.PromptShot = "✕ " + err.Error()
		}
	})

	onMain(func() {
		r.StayedOnPreview = s.Inspector.Segment() == 2
		r.ViewPrompt = s.Inspector.ViewPromptVisible()
		objc.Msg(s.Inspector.ViewPromptButton(), "performClick:", objc.Nil)
	})
	r.ViewPreview, r.ViewRows = runDone()

	// Under Settings' byte limit, the prompt warns and the preview fails.
	r.Limit = viewLimitFlow(s, func() bool {
		return sel("bigquery-public-data", "samples", "shakespeare") && sel(app.FakeProject, "analytics", "v_active_users")
	}, runDone)

	// [ui.preview] rows bounds table and view previews alike.
	// The view is shown: selecting the table, then the view, previews
	// each again.
	r.Size = previewSizeFlow(s, dir, sel, runDone)

	// The timeout warning (the 10 s path itself is covered by unit tests).
	onMain(func() {
		s.Inspector.PreviewPane().ShowProblem(app.Explain(app.ErrPreviewTimeout))
		r.WarningTitle, _, _ = s.Inspector.PreviewPane().Banner.Text()
	})
	time.Sleep(settleDelay)
	onMain(func() {
		r.Shot = "inspector-preview.png"
		if err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, r.Shot)); err != nil {
			r.Shot = "✕ " + err.Error()
		}
	})

	// Star a dataset and show only starred ones.
	onMain(func() {
		id, _ := m.Find("bigquery-public-data", "samples", "")
		info, _ := m.Info(id)
		s.Explorer.ToggleStar(info)
		r.StarredIcon = m.IsStarred(id)
		s.Explorer.SetStarredOnly(true)
		r.StarredRoots = len(m.Children(0))

		pub, _ := m.Find("bigquery-public-data", "", "")
		r.StarredDatasets = len(m.Children(pub))

		s.Explorer.ToggleStar(info)
		s.Explorer.SetStarredOnly(false)
		r.UnstarredRestored = len(m.Children(0)) == 2 && !m.IsStarred(id)
	})

	return r
}

// definitionResult captures Go to Definition from the editor.
type definitionResult struct {
	Full, Partial       string // inspector object after each jump
	FullSeg, Selected   int
	SelectedName, Error string
}

func definitionFlow(s *ui.Shell) definitionResult {
	var r definitionResult

	// The first jump calls the action, the second presses F12, the
	// command's default key.
	viaKey := false
	jump := func(sql string, character int, want string) string {
		onMain(func() {
			s.Editor.SetTextAt(sql, 0, character)
			s.Editor.Focus()

			if viaKey {
				sendKey(s, keyF12, nsFunctionKey)
			} else {
				s.Editor.GoToDefinition()
			}
		})
		waitMain(loadTimeout, func() bool { return s.Inspector.Current().Name == want && s.Inspector.TableLoaded() })

		var got string

		onMain(func() { got = s.Inspector.Current().FullID() })

		return got
	}

	// Fully qualified, backticked: dataset loaded lazily, node selected.
	r.Full = jump("SELECT x FROM `bigquery-public-data.samples.natality` LIMIT 1", 25, "natality")
	onMain(func() {
		r.FullSeg = s.Inspector.Segment()

		if info, ok := s.Explorer.Model.Info(s.Explorer.Outline.Selected()); ok {
			r.SelectedName = info.Name
		}
	})

	// dataset.table after JOIN resolves in the billing project.
	viaKey = true
	r.Partial = jump("SELECT 1 FROM x JOIN analytics.users AS u ON TRUE", 30, "users")

	lookups, opens := s.Editor.ObjectRequests()
	_, boot := s.Editor.Diagnostics()
	r.Error = fmt.Sprintf("lookups %d, opens %d %s", lookups, opens, boot)

	return r
}

func definitionChecks(rep *Report, r definitionResult) {
	rep.check("definition-full", strings.HasSuffix(r.Full, "samples.natality") && r.FullSeg == 0 && r.SelectedName == "natality",
		"inspector %q (tab %d), explorer selected %q; %s", r.Full, r.FullSeg, r.SelectedName, r.Error)
	rep.check("definition-partial", r.Partial == app.FakeProject+".analytics.users", "inspector %q after F12", r.Partial)
}

func inspectChecks(rep *Report, r inspectResult) {
	rep.check("inspect-table-preview", r.Err == "" && r.TablePreview == app.RunDone && r.TableRows > 0,
		"table preview %v, %d rows %s", r.TablePreview, r.TableRows, r.Err)
	rep.check("inspect-view-preview", r.StayedOnPreview && r.ViewPrompt && r.ViewPreview == app.RunDone && r.ViewRows > 0 && r.ViewRows <= results.DefaultPreviewRows,
		"stayed on Preview %v, prompt %v, view preview %v with %d rows", r.StayedOnPreview, r.ViewPrompt, r.ViewPreview, r.ViewRows)
	if !strings.HasPrefix(r.PromptShot, "✕") && r.PromptShot != "" {
		rep.Screenshots = append(rep.Screenshots, r.PromptShot)
	}

	viewPromptChecks(rep, r.Prompt)
	viewLimitChecks(rep, r.Limit)
	previewSizeChecks(rep, r.Size)
	rep.check("inspect-view-prompt-clear", r.PromptShown && len(r.PromptOver) == 0 && !strings.HasPrefix(r.PromptShot, "✕"),
		"prompt shown %v, text over it %q, %s", r.PromptShown, r.PromptOver, r.PromptShot)
	rep.check("inspect-preview-warning", strings.Contains(r.WarningTitle, "10 seconds") && !strings.HasPrefix(r.Shot, "✕"),
		"warning %q, %s", r.WarningTitle, r.Shot)
	rep.check("explorer-starred", r.StarredIcon && r.StarredRoots == 1 && r.StarredDatasets == 1 && r.UnstarredRestored,
		"starred %v, starred-only roots %d datasets %d, restored %v", r.StarredIcon, r.StarredRoots, r.StarredDatasets, r.UnstarredRestored)
}

func prefsChecks(rep *Report, r prefsResult) {
	rep.check("prefs-window", r.WindowShown && !strings.HasPrefix(r.Shot, "✕") && strings.Contains(r.BadErr, "maximum bytes billed"),
		"shown %v, %s, invalid input: %q", r.WindowShown, r.Shot, r.BadErr)
	rep.check("prefs-bytes-guard", r.Limited == app.RunFailed && strings.Contains(r.LimitedErr, "bytes billed") && r.Unlimited == app.RunDone,
		"limited run %v (%s); unlimited run %v", r.Limited, r.LimitedErr, r.Unlimited)
}

func themeChecks(rep *Report, r themeResult) {
	rep.check("theme-switch", r.MidnightEditor == "bqui-dark" && r.MidnightDark && r.NullColored,
		"editor %q, app dark %v, grid null colored %v", r.MidnightEditor, r.MidnightDark, r.NullColored)
	rep.check("theme-json", r.JSONSpans > 1 && r.KeyColored, "%d spans, keys colored %v", r.JSONSpans, r.KeyColored)
	rep.check("theme-screenshot", !strings.HasPrefix(r.Shot, "✕"), "%s", r.Shot)
	rep.check("theme-import", r.Imported == "Smoke Light" && r.ImportSaved && r.ImportEditor == "bqui-light" && !r.ImportDark && r.ImportErr == "",
		"imported %q saved %v, editor %q, dark %v, %d themes %s", r.Imported, r.ImportSaved, r.ImportEditor, r.ImportDark, r.Themes, r.ImportErr)
}

func workspaceChecks(rep *Report, r workspaceResult) {
	rep.check("workbook-start", strings.HasPrefix(r.FirstQuery, "workbook-") && strings.HasSuffix(r.FirstQuery, "/Untitled-1") &&
		strings.HasSuffix(r.FirstTitle, " / Untitled-1"), "first query %q, title %q", r.FirstQuery, r.FirstTitle)
	rep.check("workbook-autosave", r.Autosaved && r.SwitchedBack && r.SecondSave,
		"autosaved %v, switched back %v, second query saved %v", r.Autosaved, r.SwitchedBack, r.SecondSave)
	rep.check("workbook-rename", r.Renamed == "smoke query" && strings.HasSuffix(r.RenamedTitle, "/ smoke query") &&
		r.NewWorkbook == "reports/Untitled-1" && r.WorkbookTitle == "reports / Untitled-1" && len(r.Workbooks) == 2,
		"query %q (%q); new workbook %q (%q); workbooks %q", r.Renamed, r.RenamedTitle, r.NewWorkbook, r.WorkbookTitle, r.Workbooks)
	first := ""
	if len(r.RenameConsole) > 0 {
		first = r.RenameConsole[0]
	}

	rep.check("workspace-swap-console", r.RenameFocused && len(r.RenameConsole) == 0,
		"editor focused %v; %d console errors after rename + new workbook in one turn; first %q",
		r.RenameFocused, len(r.RenameConsole), first)
	rep.check("workspace-session", r.SessionID != "" && r.SessionAfter == r.SessionID && r.SessionEnded,
		"session %q, after second run %q, ended %v", r.SessionID, r.SessionAfter, r.SessionEnded)
	rep.check("workbook-runs", r.FileRuns == 2 && r.RunsTab == "Runs (2)" && r.OtherFileRuns > 2,
		"runs of reports/Untitled-1 %d (tab %q); smoke query %d", r.FileRuns, r.RunsTab, r.OtherFileRuns)
	rep.check("history-menu", r.HistoryTab == ui.TabHistory, "View ▸ Bottom Pane ▸ History selected tab %d", r.HistoryTab)
	rep.check("history-scopes", len(r.HistoryScopes) == 3 && strings.HasPrefix(r.HistoryScopes[0], "Runs") &&
		slices.Equal(r.HistoryScopes[1:], []string{"My jobs", "Project jobs"}), "scopes %q", r.HistoryScopes)
	rep.check("history-runs-scope", r.HistoryRunsShown && r.HistoryRunsListed == r.OtherFileRuns &&
		r.HistoryRunsCount == app.CountInt(int64(r.HistoryRunsListed))+" runs",
		"runs list shown %v, %d runs listed (smoke query %d), count %q", r.HistoryRunsShown, r.HistoryRunsListed, r.OtherFileRuns, r.HistoryRunsCount)
	rep.check("history-columns", slices.Equal(r.HistoryColumns, []string{"state", "job", "created", "duration", "processed", "statement", "query", "user"}),
		"columns %q", r.HistoryColumns)
}

func exportChecks(rep *Report, r exportResult) {
	rep.check("export-csv", r.CSVLines == r.GridLines+1, "%d CSV lines for %d grid lines (+ header)", r.CSVLines, r.GridLines)
	rep.check("export-json", r.NDJSONLines == 5000 && strings.HasPrefix(r.Status, "✓ Exported") && r.Err == "",
		"%d NDJSON lines; status %q %s", r.NDJSONLines, r.Status, r.Err)
	exportReplacedChecks(rep, r.Replaced)
	exportButtonChecks(rep, r.Button)
	excelChecks(rep, r.Excel)
}

func planChecks(rep *Report, r planResult) {
	rep.check("plan-details", r.DetailRows == 13, "%d stage rows", r.DetailRows)
	rep.check("plan-graph", r.Nodes == 13 && strings.HasPrefix(r.Inspector, "S09: Join"), "%d nodes; inspector %q", r.Nodes, r.Inspector)
}

func valueChecks(rep *Report, r valueResult) {
	rep.check("json-view", r.JSONRows == 5000 && strings.HasPrefix(r.FirstJSON, `{"order_id":"1",`), "%d rows; first %.60s", r.JSONRows, r.FirstJSON)
	rep.check("value-inspector", r.SelectedPath == "items[0].tags[1]" && r.ValueRows >= 5, "selected %q, %d rows visible", r.SelectedPath, r.ValueRows)
}

// menuPingMax is the longest an objc.Main closure may wait while a
// context menu is open: a few run loop turns, far under the 1 s after
// which the watchdog reports a stall.
const menuPingMax = 250 * time.Millisecond

func jobsChecks(rep *Report, r jobsResult) {
	rep.check("jobs-information", r.JobRows > 5, "%d job information rows", r.JobRows)
	rep.check("jobs-history", r.HistoryMine > 0 && r.FirstJob == r.LastRun && r.FirstUser == "you@example.com",
		"%d personal jobs; newest %s by %s (last run %s)", r.HistoryMine, r.FirstJob, r.FirstUser, r.LastRun)
	rep.check("jobs-inspector", r.InspectorTitle == r.FirstJob && r.InspectorRows > 3, "inspector %q with %d rows", r.InspectorTitle, r.InspectorRows)
	rep.check("history-sql-highlight", r.SQLColors >= 2, "job SQL drawn in %d colors", r.SQLColors)
	rep.check("details-theme-expanded", r.RowsAfterTheme == r.RowsBeforeTheme && r.RowsBeforeTheme[0] > 3 && r.SQLColorsAfterTheme >= 2,
		"details and job rows %v before a theme change, %v after; SQL colors after %d",
		r.RowsBeforeTheme, r.RowsAfterTheme, r.SQLColorsAfterTheme)
	rep.check("menu-open-main-runs", r.MenuPing < menuPingMax && r.MenuStalls == 0,
		"main-thread closure waited %v with a context menu open for %v (want under %v); %d watchdog stalls",
		r.MenuPing.Round(time.Millisecond), historySQLMenuOpen, menuPingMax, r.MenuStalls)
	rep.check("jobs-reopen", r.ReopenedRows == 5000, "reopened %d rows; status %q", r.ReopenedRows, r.ReopenedStatus)
	rep.check("jobs-project", r.HistoryAll >= app.HistoryPage, "%d project jobs loaded", r.HistoryAll)
	rep.check("history-empty-states",
		r.NoteLoading == shownText{"Loading jobs…", true} && !r.NoteRows.Shown && r.NoteNoMatch == shownText{"No jobs match.", true},
		"note loading %+v, with rows %+v, no match %+v", r.NoteLoading, r.NoteRows, r.NoteNoMatch)
}

func resultsChecks(rep *Report, r resultsResult) {
	rep.check("results-error", strings.HasPrefix(r.ErrorStatus, "Failed after") && r.BannerTitle == "Syntax error" && strings.Contains(r.BannerDetail, "Syntax error"),
		"status %q, banner %q / %q", r.ErrorStatus, r.BannerTitle, r.BannerDetail)
	rep.check("project-choices", slices.Contains(r.ProjectChoices, app.FakeProject) && !slices.Contains(r.ProjectChoices, "bigquery-public-data"),
		"billing choices %q", r.ProjectChoices)
	rep.check("results-error-banner", r.AuthTitle == "Not signed in to Google Cloud" && strings.Contains(r.AuthHint, "gcloud auth application-default login") &&
		!strings.HasPrefix(r.BannerShot, "✕") && r.BannerHiddenAfter,
		"auth banner %q, hint %q, %s, hidden after next run %v", r.AuthTitle, r.AuthHint, r.BannerShot, r.BannerHiddenAfter)
	rep.check("results-cancel", strings.HasPrefix(r.CancelStatus, "Cancelled"), "status %q", r.CancelStatus)
	rep.check("explorer-preview", r.PreviewTab && r.PreviewRows == results.DefaultPreviewRows && strings.HasPrefix(r.PreviewStatus, "Cancelled"),
		"inspector Preview tab %v, %d rows; Results status %q", r.PreviewTab, r.PreviewRows, r.PreviewStatus)
	rep.check("results-done", strings.Contains(r.DoneStatus, "✓ 5,000 rows"), "status %q", r.DoneStatus)
	rep.check("results-grid", r.Rows == 5000 && r.Lines > r.Rows && int64(r.TableRows) == r.Lines,
		"%d rows → %d visual lines; table shows %d", r.Rows, r.Lines, r.TableRows)
	rep.check("results-nesting", r.NestedLines > 0 && len(r.Gutter) > 0 && r.Gutter[0] == "1",
		"gutter %q (%d continuation lines in the first 8)", r.Gutter, r.NestedLines)
	rep.check("results-null", r.NullText.Text == "null" && r.NullText.Italic && r.NullText.Secondary, "NULL cell %+v", r.NullText)
	rep.check("results-separator", r.SepInside, "%s", r.SepDetail)
	rep.check("results-json", strings.HasPrefix(r.JSONRow, `{"order_id":"4"`) && strings.Contains(r.JSONRow, `"items":[{`), "row 4 JSON %s", r.JSONRow)
}

func editorChecks(s *ui.Shell, rep *Report, ready bool, boot time.Duration, selfTest json.RawMessage, stErr error) {
	consoleErrs, bootErr := s.Editor.Diagnostics()

	rep.check("editor-ready", ready, "Monaco ready after %v (boot error: %q)", boot.Round(time.Millisecond), bootErr)

	if !ready {
		return
	}

	var st struct {
		Suggestions int      `json:"suggestions"`
		Labels      []string `json:"labels"`
		Markers     int      `json:"markers"`
		FirstMarker string   `json:"firstMarker"`
		Spans       int      `json:"spans"`
		FontLoaded  bool     `json:"fontLoaded"`
		FontFamily  string   `json:"fontFamily"`
		Features    string   `json:"fontFeatures"`
	}

	if stErr == nil {
		stErr = json.Unmarshal(selfTest, &st)
	}

	rep.check("editor-selftest", stErr == nil, "self-test: %v", errText(stErr))
	rep.check("editor-completion", st.Suggestions > 0, "%d suggestions, first: %s", st.Suggestions, strings.Join(st.Labels, " | "))
	rep.check("editor-diagnostics", st.Markers > 0, "%d markers, first: %q", st.Markers, st.FirstMarker)
	rep.check("editor-tokens", st.Spans > 0, "%d colored token spans", st.Spans)
	rep.check("editor-font", st.FontLoaded && strings.Contains(st.FontFamily, "bqui mono") && strings.Contains(st.Features, "calt"),
		"embedded font %s loaded=%v; family %q; features %q", editor.FontVersion(), st.FontLoaded, st.FontFamily, st.Features)

	first := ""
	if len(consoleErrs) > 0 {
		first = consoleErrs[0]
	}

	rep.check("editor-console", len(consoleErrs) == 0, "%d console errors; first: %q", len(consoleErrs), first)
}

func accessibilityChecks(ax *appkit.AXNode, rep *Report, costShown bool) {
	for _, role := range []string{"AXOutline", "AXSplitGroup", "AXToolbar"} {
		found := ax.Find(func(n *appkit.AXNode) bool { return n.Role == role }) != nil
		rep.check("ax-"+role, found, "role %s present: %v", role, found)
	}

	// The editor WKWebView is an AXGroup host as the first pane of the inner
	// (editor | results) split; its web content lives in WebKit's process.
	inner := ax.Find(func(n *appkit.AXNode) bool {
		return n.Role == "AXSplitGroup" && len(n.Children) > 0 && n.Children[0].Role == "AXGroup"
	})
	rep.check("ax-editor-host", inner != nil, "editor web view host present: %v", inner != nil)

	// The status bar is a labelled group. Its message is hidden while
	// empty; statusbar-message checks what VoiceOver reads from it. The
	// cost estimate is there exactly while it shows (hidden without one).
	bar := ax.Find(func(n *appkit.AXNode) bool { return n.Identifier == "statusbar" })
	cost := bar != nil && bar.Find(func(n *appkit.AXNode) bool { return n.Role == "AXStaticText" && n.Label == "Cost estimate" }) != nil
	billing := bar != nil && bar.Find(func(n *appkit.AXNode) bool {
		return (n.Role == "AXPopUpButton" || n.Role == "AXMenuButton") && n.Label == "Billing project"
	}) != nil
	rep.check("ax-statusbar", bar != nil && bar.Role == "AXGroup" && bar.Label == "Status bar" && cost == costShown && billing,
		"status bar group %+v, cost estimate %v (shown %v), billing project %v", bar, cost, costShown, billing)
}

// screenshots captures the window per appearance. The WindowServer capture
// shows real Liquid Glass; the offscreen render is a fallback that needs no
// compositor (materials render flat there).
func screenshots(s *ui.Shell, dir string, rep *Report, next func(error)) {
	// The frame view (content view's superview) includes titlebar and toolbar.
	frameView := objc.Msg(objc.Msg(s.Window, "contentView"), "superview")
	origFrame := objc.Send[appkit.Rect](s.Window, "frame")

	if err := appkit.WritePNG(s.Inspector.SegmentView(), filepath.Join(dir, "segmented.png")); err == nil {
		rep.Screenshots = append(rep.Screenshots, "segmented.png")
	}

	looks := []struct{ name, appearance string }{
		{"light", "NSAppearanceNameAqua"},
		{"dark", "NSAppearanceNameDarkAqua"},
	}

	var step func(i int)

	step = func(i int) {
		if i == len(looks) {
			objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String("NSAppearanceNameAqua")))
			appkit.WindowResize(s.Window, layoutNarrowWidth, layoutNarrowHeight)
			layoutWindow(s.Window)

			afterMain(settleDelay, func() {
				narrowName := "window-narrow.png"
				narrowPath := filepath.Join(dir, narrowName)

				err := appkit.WriteWindowPNG(s.Window, narrowPath)
				if errors.Is(err, appkit.ErrCaptureBlank) {
					err = appkit.WritePNG(frameView, narrowPath)
				}

				rep.check("capture-narrow", err == nil, "narrow capture: %v", errText(err))

				if err == nil {
					rep.Screenshots = append(rep.Screenshots, narrowName)
				}

				objc.Msg(s.Window, "setFrame:display:", origFrame, true)
				setInspectorWidth(s, layoutInspectorWide)
				objc.Msg(s.Window, "setAppearance:", objc.Nil)
				s.SelectTab(ui.TabResults)
				layoutWindow(s.Window)
				next(nil)
			})

			return
		}

		look := looks[i]
		objc.Msg(s.Window, "setAppearance:", objc.Msg(objc.Cls("NSAppearance"), "appearanceNamed:", objc.String(look.appearance)))
		objc.Msg(frameView, "layoutSubtreeIfNeeded")
		objc.Msg(s.Window, "displayIfNeeded")

		// Let the WindowServer composite the new appearance before capturing.
		afterMain(settleDelay, func() {
			name := "window-" + look.name + ".png"
			err := appkit.WriteWindowPNG(s.Window, filepath.Join(dir, name))

			switch {
			case errors.Is(err, appkit.ErrCaptureBlank):
				rep.skip("capture-"+look.name, "%v", err)
			default:
				rep.check("capture-"+look.name, err == nil, "WindowServer capture: %v", errText(err))
			}

			if err == nil {
				rep.Screenshots = append(rep.Screenshots, name)
			}

			offscreen := "offscreen-" + look.name + ".png"
			if err := appkit.WritePNG(frameView, filepath.Join(dir, offscreen)); err != nil {
				next(err)

				return
			}

			rep.Screenshots = append(rep.Screenshots, offscreen)
			step(i + 1)
		})
	}

	step(0)
}

const settleDelay = 600 * time.Millisecond

func afterMain(d time.Duration, fn func()) {
	go func() {
		time.Sleep(d)
		objc.Main(fn)
	}()
}

func errText(err error) string {
	if err == nil {
		return "ok"
	}

	return err.Error()
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("smoke: %w", err)
	}

	if err := os.WriteFile(path, append(data, '\n'), filePerm); err != nil {
		return fmt.Errorf("smoke: %w", err)
	}

	return nil
}

// smokeAuthError is the real error bqui got in a VM without credentials.
const smokeAuthError = `bq: list projects: Get "https://bigquery.googleapis.com/bigquery/v2/projects?alt=json&maxResults=1000&prettyPrint=false": ` +
	`bq: token: adc (find default credentials: google: could not find default credentials. See https://cloud.google.com/docs/authentication/external/set-up-adc for more information) ` +
	`and gcloud print-access-token failed: gcloud (gcloud) auth application-default print-access-token: exec: "gcloud": executable file not found in $PATH`
