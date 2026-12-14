//go:build darwin

package ui

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/sqlorder"
)

const (
	deriveTestRows = 1000
	deriveSQLOrder = "SELECT order_id, created_at, customer, items, total FROM orders_storage ORDER BY order_id"
	deriveSQLNoOrd = "SELECT order_id, created_at, customer, items, total FROM orders_storage"
)

type deriveHarness struct {
	s    *Shell
	fake *app.FakeBackend
	fs   *app.FakeStorage
	q    store.Query
}

func newDeriveHarness(t *testing.T, sql string, waitEditor bool) *deriveHarness {
	t.Helper()

	tmp := t.TempDir()

	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb, err := lib.CreateWorkbook("wb", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	q, err := lib.CreateQuery(wb.Name, sql)
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	fs, err := app.NewFakeStorage(tmp, deriveTestRows, 250)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	fake := &app.FakeBackend{StorageResults: true}

	var (
		s    *Shell
		serr error
	)

	onMain(t, func() {
		s, serr = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: fake, Jobs: fake, Workspace: w, Storage: fs.Opener(),
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: app.FakeProject},
		})
		if serr != nil {
			return
		}

		s.Results.SetDeriveConfirm(func(int64) bool { return true })
		s.SelectTab(TabResults)
		objc.Msg(s.Window, "orderFront:", objc.Nil)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
		s.OpenLibraryQuery(q.Path)
	})
	if serr != nil {
		t.Fatal(serr)
	}

	t.Cleanup(func() {
		onMain(t, func() {
			s.Results.CloseDerivePopover()
			s.Results.Reset()
			objc.Msg(s.Window, "close")
		})
	})

	if waitEditor {
		if !s.Editor.WaitReady(20 * time.Second) {
			t.Fatal("editor page not ready")
		}
		runDeriveFromEditor(t, s, sql)
	} else {
		onMain(t, func() { s.RunSQL(sql) })
		waitDeriveQueryDone(t, s.Results)
	}

	return &deriveHarness{s: s, fake: fake, fs: fs, q: q}
}

func runDeriveFromEditor(t *testing.T, s *Shell, sql string) {
	t.Helper()

	var before *app.Run

	onMain(t, func() {
		before = s.Results.Current()
		s.Editor.SetTextAt(sql, 0, 0)
	})

	time.Sleep(250 * time.Millisecond)

	onMain(t, func() { s.Editor.RequestRun(true) })

	if !waitSorted(t, func() bool {
		r := s.Results.Current()

		return r != nil && r != before
	}) {
		t.Fatal("editor run never started")
	}

	waitDeriveQueryDone(t, s.Results)
}

func waitDeriveQueryDone(t *testing.T, p *ResultsPane) {
	t.Helper()

	if !waitSorted(t, func() bool {
		return p.snap.State == app.RunDone && p.grid != nil && p.snap.ResultTable != nil && p.allLoaded()
	}) {
		t.Fatalf("query never finished: state=%v grid=%v table=%v", p.snap.State, p.grid != nil, p.snap.ResultTable)
	}
}

func menuHasSubItem(titles []string, parent, sub string) bool {
	inParent := false
	for _, line := range titles {
		switch {
		case line == parent:
			inParent = true
		case !strings.HasPrefix(line, "  "):
			inParent = false
		case inParent && strings.TrimSpace(line) == sub:
			return true
		}
	}

	return false
}

// TestDeriveMenuEligibility verifies column, pane, duplicate, and row-limit
// gating for the Add Column to Right header menu.
func TestDeriveMenuEligibility(t *testing.T) {
	h := newDeriveHarness(t, deriveSQLOrder, false)
	p := h.s.Results

	onMain(t, func() {
		// Numeric scalar columns enable all four actions.
		for _, name := range []string{"order_id", "total"} {
			idx := p.ColumnIndex(name)
			if idx < 0 {
				t.Errorf("missing column %q", name)

				return
			}

			titles := p.HeaderMenuTitles(idx)
			for _, sub := range []string{"Rolling Mean…", "Rolling Max…", "Acc. Sum", "ECDF"} {
				if !menuHasSubItem(titles, AddColumnMenuTitle, sub) {
					t.Errorf("column %q missing submenu item %q in %q", name, sub, titles)
				}
			}
		}

		// Non-numeric and repeated columns keep the parent menu item disabled.
		for _, name := range []string{"created_at", "customer.name", "items.qty"} {
			idx := p.ColumnIndex(name)
			if idx < 0 {
				t.Errorf("missing column %q", name)

				return
			}

			titles := p.HeaderMenuTitles(idx)
			if !slices.Contains(titles, "["+AddColumnMenuTitle+"]") {
				t.Errorf("column %q should disable %q, got %q", name, AddColumnMenuTitle, titles)
			}
		}

		// Preview pane has Deriver == nil and keeps the menu item disabled.
		pp := h.s.Inspector.PreviewPane()
		if pp.Deriver != nil {
			t.Error("preview pane should not attach a ColumnDeriver")
		}

		// Detached ResultsWindow has Deriver == nil and disables Add Column to Right.
		rw := h.s.OpenResultsWindow(TabResults)
		if rw == nil {
			t.Error("failed to open ResultsWindow")

			return
		}
		defer rw.Close()

		rp := rw.Results()
		if rp.Deriver != nil {
			t.Error("detached ResultsWindow should not attach a ColumnDeriver")
		}

		if idx := rp.ColumnIndex("total"); !slices.Contains(rp.HeaderMenuTitles(idx), "["+AddColumnMenuTitle+"]") {
			t.Errorf("detached ResultsWindow menu should disable Add Column: %q", rp.HeaderMenuTitles(idx))
		}

		// Row counts above MaxServerSortRows disable via the row-limit reason.
		origKnown, origRows := p.sort.probe.known, p.sort.probe.res.Rows
		p.sort.probe.known = true
		p.sort.probe.res.Rows = app.MaxServerSortRows + 1
		titles := p.HeaderMenuTitles(p.ColumnIndex("total"))
		p.sort.probe.known, p.sort.probe.res.Rows = origKnown, origRows

		wantTooBig := "Adding a column needs at most " + app.CountInt(app.MaxServerSortRows) + " rows"
		if !menuHasSubItem(titles, AddColumnMenuTitle, "["+wantTooBig+"]") {
			t.Errorf("over-limit menu = %q, want [%s]", titles, wantTooBig)
		}
	})

	// Duplicate column names disable with "Column name is ambiguous".
	dupRun := newDuplicateColRun(t)

	onMain(t, func() {
		p2, win := styledPane(dupRun, nil)
		defer objc.Msg(win, "close")

		p2.Deriver = resultsSorter{h.s}
		p2.sort.probe.known = true
		p2.sort.probe.res = app.TableProbe{Rows: 10}
		p2.snap.ResultTable = &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}

		if titles := p2.HeaderMenuTitles(0); !menuHasSubItem(titles, AddColumnMenuTitle, "[Column name is ambiguous]") {
			t.Errorf("duplicate columns menu = %q", titles)
		}
	})
}

func newDuplicateColRun(t *testing.T) *app.Run {
	t.Helper()

	runner := app.NewRunner(app.RunnerOptions{
		Backend: &stubQueryBackend{
			schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
				{Name: "total", Type: "FLOAT"},
				{Name: "total", Type: "FLOAT"},
			}},
			rows: []*bigquery.TableRow{{F: []*bigquery.TableCell{{V: "1.0"}, {V: "2.0"}}}},
		},
		Post:     func(fn func()) { fn() },
		SpillDir: t.TempDir(),
	})
	run := runner.Start(bq.QueryRequest{SQL: "SELECT 1 AS total, 2 AS total"})
	<-run.Done()
	t.Cleanup(run.Close)

	return run
}

// TestDerivePopoverValidationAndFocus exercises the popover's initial focus,
// live window-size validation (red border + inline message), empty/invalid
// ORDER BY validation, lazy ORDER BY acceptance, and Acc. Sum branching.
func TestDerivePopoverValidationAndFocus(t *testing.T) {
	h := newDeriveHarness(t, deriveSQLOrder, false)
	p := h.s.Results

	var ran bool

	onMain(t, func() {
		ran = p.RunHeaderMenuItem(p.ColumnIndex("total"), AddColumnMenuTitle, "Rolling Mean…")
	})
	if !ran {
		t.Fatal("Rolling Mean… not enabled")
	}

	if !waitSorted(t, p.DerivePopoverOpen) {
		t.Fatal("Rolling Mean popover never opened")
	}

	onMain(t, func() {
		winFocused, ordFocused := p.DerivePopoverFocus()
		if !winFocused || ordFocused {
			t.Errorf("initial focus = (%v, %v), want (true, false)", winFocused, ordFocused)
		}

		if got := appkitString(p.derive.pop.ordField.Field); got != "order_id" {
			t.Errorf("inferred order by = %q, want %q", got, "order_id")
		}

		// Invalid window sizes trigger red border and message.
		for _, bad := range []string{"abc", "0", "-3", "+4", strconv.Itoa(sqlorder.MaxWindowSize + 1)} {
			p.SetDeriveInputs(bad, "order_id")
			if p.DeriveWindowBorderWidth() <= 0 || p.DeriveWindowError() == "" {
				t.Errorf("window %q: border=%v err=%q, want >0 and non-empty",
					bad, p.DeriveWindowBorderWidth(), p.DeriveWindowError())
			}
		}

		// Valid window size and empty (unbounded) clear border and message.
		for _, good := range []string{"4", ""} {
			p.SetDeriveInputs(good, "order_id")
			if p.DeriveWindowBorderWidth() != 0 || p.DeriveWindowError() != "" {
				t.Errorf("window %q: border=%v err=%q, want 0 and empty",
					good, p.DeriveWindowBorderWidth(), p.DeriveWindowError())
			}
		}

		// Empty Order by shows required error on submit.
		p.SetDeriveInputs("4", "   ")
		p.SubmitDerivePopover()

		if p.DeriveOrderBorderWidth() <= 0 || p.DeriveOrderError() != "Order by is required" {
			t.Errorf("empty order by: border=%v err=%q", p.DeriveOrderBorderWidth(), p.DeriveOrderError())
		}

		// Unknown column in Order by rejects asynchronously on submit.
		p.SetDeriveInputs("4", "does_not_exist")
		p.SubmitDerivePopover()
	})

	if !waitSorted(t, func() bool { return p.DeriveOrderError() != "" }) {
		t.Fatal("unknown Order by error never appeared")
	}

	onMain(t, func() {
		if p.DeriveOrderBorderWidth() <= 0 {
			t.Errorf("unknown Order by borderWidth = %v, want > 0", p.DeriveOrderBorderWidth())
		}

		// Lazy Order by ("order_id desc,total ") is accepted and starts the derive.
		p.SetDeriveInputs("4", "order_id desc,total ")
		p.SubmitDerivePopover()
	})

	if !waitSorted(t, func() bool { return p.ColumnIndex("avg_total") >= 0 && !p.DerivePending() }) {
		t.Fatal("derived column avg_total never appeared from lazy ORDER BY")
	}

	// Query without ORDER BY: Acc. Sum opens popover focused on Order by;
	// query with ORDER BY: Acc. Sum skips popover and applies immediately.
	checkAccSumBranching(t)
}

func appkitString(id objc.ID) string {
	return objc.GoString(objc.Msg(id, "stringValue"))
}

func checkAccSumBranching(t *testing.T) {
	t.Helper()

	hNoOrd := newDeriveHarness(t, deriveSQLNoOrd, false)
	pNo := hNoOrd.s.Results

	var ran bool

	onMain(t, func() {
		ran = pNo.RunHeaderMenuItem(pNo.ColumnIndex("total"), AddColumnMenuTitle, "Acc. Sum")
	})
	if !ran {
		t.Fatal("Acc. Sum disabled")
	}

	if !waitSorted(t, pNo.DerivePopoverOpen) {
		t.Fatal("Acc. Sum without inferred ORDER BY did not open popover")
	}

	onMain(t, func() {
		winFocused, ordFocused := pNo.DerivePopoverFocus()
		if winFocused || !ordFocused {
			t.Errorf("Acc. Sum popover focus = (%v, %v), want (false, true)", winFocused, ordFocused)
		}

		pNo.SetDeriveInputs("", "created_at nulls last")
		pNo.SubmitDerivePopover()
	})

	if !waitSorted(t, func() bool { return pNo.ColumnIndex("acc_total") >= 0 && !pNo.DerivePending() }) {
		t.Fatal("Acc. Sum via popover never produced acc_total")
	}

	// With ORDER BY present, Acc. Sum runs immediately without opening popover.
	hWithOrd := newDeriveHarness(t, deriveSQLOrder, false)
	pWith := hWithOrd.s.Results

	ran = false
	onMain(t, func() {
		ran = pWith.RunHeaderMenuItem(pWith.ColumnIndex("total"), AddColumnMenuTitle, "Acc. Sum")
	})
	if !ran {
		t.Fatal("Acc. Sum disabled")
	}

	if !waitSorted(t, func() bool { return pWith.ColumnIndex("acc_total") >= 0 && !pWith.DerivePending() }) {
		t.Fatal("Acc. Sum with inferred ORDER BY never produced acc_total")
	}

	onMain(t, func() {
		if pWith.DerivePopoverOpen() {
			t.Error("Acc. Sum with inferred ORDER BY should not open popover")
		}
	})
}

// TestDeriveEndToEndRewriteStylesAndChain verifies Rolling Mean (schema end,
// inherited Currency format, editor pipe rewrite dropping redundant ORDER BY,
// JSON & Chart sync), ECDF (no popup, Percentage + MinAvgMax background),
// and chaining multiple derived columns.
func TestDeriveEndToEndRewriteStylesAndChain(t *testing.T) {
	h := newDeriveHarness(t, deriveSQLOrder, true)
	p := h.s.Results

	var (
		fmtOK  bool
		meanOK bool
	)

	onMain(t, func() {
		totalIdx := p.ColumnIndex("total")
		fmtOK = p.RunHeaderMenuItem(totalIdx, formatTitle, p.style.formatter.Title(colstyle.FormatCurrency))
		if !fmtOK {
			return
		}

		meanOK = p.RunHeaderMenuItem(totalIdx, AddColumnMenuTitle, "Rolling Mean…")
	})
	if !fmtOK {
		t.Fatal("could not format total as Currency")
	}
	if !meanOK {
		t.Fatal("Rolling Mean… disabled")
	}

	if !waitSorted(t, p.DerivePopoverOpen) {
		t.Fatal("Rolling Mean popover never opened")
	}

	onMain(t, func() {
		p.SetDeriveInputs("4", "order_id")
		p.SubmitDerivePopover()
	})

	if !waitSorted(t, func() bool { return p.ColumnIndex("avg_total") >= 0 && !p.DerivePending() }) {
		t.Fatalf("avg_total never added (status=%q)", p.StatusText())
	}

	wantPipe1 := "SELECT order_id, created_at, customer, items, total FROM orders_storage" +
		" |> EXTEND AVG(total) OVER (ORDER BY order_id ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total" +
		" |> ORDER BY order_id"
	if !waitSorted(t, func() bool { return h.s.Workspace.Tab().SQL == wantPipe1 }) {
		var got string

		onMain(t, func() { got = h.s.Workspace.Tab().SQL })
		t.Fatalf("rewritten SQL:\n%s\nwant:\n%s", got, wantPipe1)
	}

	var ecdfOK bool

	onMain(t, func() {
		cols := p.cols
		avgIdx := p.ColumnIndex("avg_total")
		if avgIdx != len(cols)-1 {
			t.Errorf("avg_total index = %d, want last column %d", avgIdx, len(cols)-1)
		}

		if gotFmt := p.styleOf(avgIdx).Format.Kind; gotFmt != colstyle.FormatCurrency {
			t.Errorf("avg_total inherited format %q, want %q", gotFmt, colstyle.FormatCurrency)
		}

		if jsonLine := h.s.JSON.Line(0); !strings.Contains(jsonLine, `"avg_total"`) {
			t.Errorf("JSON pane did not update with avg_total: %s", jsonLine)
		}

		// Chain ECDF on total (no popup).
		ecdfOK = p.RunHeaderMenuItem(p.ColumnIndex("total"), AddColumnMenuTitle, "ECDF")

		if p.DerivePopoverOpen() {
			t.Error("ECDF should not open a popover")
		}
	})
	if !ecdfOK {
		t.Fatal("ECDF disabled")
	}

	if !waitSorted(t, func() bool {
		return p.ColumnIndex("ecdf_total") >= 0 && !p.DerivePending() && p.ScalesReady()
	}) {
		t.Fatalf("ecdf_total never finished with background scales ready (status=%q)", p.StatusText())
	}

	wantPipe2 := "SELECT order_id, created_at, customer, items, total FROM orders_storage" +
		" |> EXTEND AVG(total) OVER (ORDER BY order_id ROWS BETWEEN 3 PRECEDING AND CURRENT ROW) AS avg_total" +
		" |> EXTEND IF(total IS NULL, NULL, CUME_DIST() OVER (PARTITION BY total IS NULL ORDER BY total)) AS ecdf_total" +
		" |> ORDER BY order_id"
	if !waitSorted(t, func() bool { return h.s.Workspace.Tab().SQL == wantPipe2 }) {
		var got string

		onMain(t, func() { got = h.s.Workspace.Tab().SQL })
		t.Fatalf("chained SQL:\n%s\nwant:\n%s", got, wantPipe2)
	}

	onMain(t, func() {
		ecdfIdx := p.ColumnIndex("ecdf_total")
		if ecdfIdx != len(p.cols)-1 {
			t.Errorf("ecdf_total index = %d, want last %d", ecdfIdx, len(p.cols)-1)
		}

		st := p.styleOf(ecdfIdx)
		if st.Format.Kind != colstyle.FormatPercent {
			t.Errorf("ecdf_total format = %q, want %q", st.Format.Kind, colstyle.FormatPercent)
		}

		if st.Background.Kind != colstyle.BackgroundMinAvgMax {
			t.Errorf("ecdf_total background = %q, want %q", st.Background.Kind, colstyle.BackgroundMinAvgMax)
		}

		if _, ok := p.CellShade(0, ecdfIdx); !ok {
			t.Error("ecdf_total cell 0 missing background shade")
		}

		if _, ok := p.CellShade(deriveTestRows-1, ecdfIdx); !ok {
			t.Error("ecdf_total last cell missing background shade")
		}

		if h.s.Chart.run != p.Current() {
			t.Error("Chart pane was not updated to promoted derived run")
		}
	})

	// Background column budget: when MaxBackgroundColumns columns are already
	// coloured, ECDF keeps FormatPercent without exceeding the budget.
	checkECDFBackgroundCap(t)
}

func checkECDFBackgroundCap(t *testing.T) {
	t.Helper()

	run := styledRun(t, 12, colstyle.MaxBackgroundColumns+4)

	onMain(t, func() {
		p, win := styledPane(run, app.NewColumnStyles(nil, nil, nil))
		defer objc.Msg(win, "close")

		coloured := 0
		for i, c := range p.cols {
			if c.Numeric() && coloured < colstyle.MaxBackgroundColumns {
				p.RunHeaderMenuItem(i, "Background", colstyle.BackgroundTitle(colstyle.BackgroundMinAvgMax))
				coloured++
			}
		}

		if got := p.colouredCount(); got != colstyle.MaxBackgroundColumns {
			t.Errorf("colouredCount = %d, want %d", got, colstyle.MaxBackgroundColumns)

			return
		}

		p.applyDerivedStyle(colstyle.Format{}, sqlorder.ExtendSpec{Kind: sqlorder.ExtendECDF, Alias: "ecdf_cap"})
		st := p.style.styles.Get("ecdf_cap")
		if st.Format.Kind != colstyle.FormatPercent || st.Background.Kind != colstyle.BackgroundNone {
			t.Errorf("ECDF at background cap got style %+v, want FormatPercent without Background", st)
		}
	})
}

// TestDeriveCancellationDeclineAndExpiry checks Stop() cancellation, declined
// cost confirmation, and expired result table handling without mutating query
// or grid.
func TestDeriveCancellationDeclineAndExpiry(t *testing.T) {
	h := newDeriveHarness(t, deriveSQLOrder, false)
	p := h.s.Results

	var origRun *app.Run

	onMain(t, func() { origRun = p.Current() })

	// 1. Declined cost confirmation leaves grid, styles, and SQL unchanged.
	var asked bool

	onMain(t, func() {
		h.fake.DryRunBytes = 2 << 30
		p.SetDeriveConfirm(func(int64) bool {
			asked = true

			return false
		})
		p.RunHeaderMenuItem(p.ColumnIndex("total"), AddColumnMenuTitle, "ECDF")
	})

	if !waitSorted(t, func() bool { return asked && !p.DerivePending() }) {
		t.Fatal("declined derive never asked or stayed pending")
	}

	onMain(t, func() {
		if p.Current() != origRun || p.ColumnIndex("ecdf_total") >= 0 {
			t.Error("declined derive altered results grid")
		}

		if p.style.styles.Get("ecdf_total") != (colstyle.Style{}) {
			t.Error("declined derive recorded style")
		}
	})

	// 2. Stop() cancels an in-flight derive without mutating grid or SQL.
	hold := make(chan struct{})
	onMain(t, func() {
		h.fake.DryRunBytes = 0
		p.SetDeriveConfirm(func(int64) bool { return true })
		h.fake.QueryHold = hold
		p.RunHeaderMenuItem(p.ColumnIndex("total"), AddColumnMenuTitle, "ECDF")
	})

	if !waitSorted(t, p.DerivePending) {
		t.Fatal("held derive never became pending")
	}

	onMain(t, func() { h.s.Stop() })
	close(hold)

	if !waitSorted(t, func() bool { return !p.DerivePending() }) {
		t.Fatal("cancelled derive stayed pending")
	}

	onMain(t, func() {
		h.fake.QueryHold = nil
		if p.Current() != origRun || p.ColumnIndex("ecdf_total") >= 0 {
			t.Error("cancelled derive altered results grid")
		}

		if p.style.styles.Get("ecdf_total") != (colstyle.Style{}) {
			t.Error("cancelled derive recorded style")
		}
	})

	// 3. Expired result table triggers expiry handling without mutating grid.
	var notes []string

	onMain(t, func() {
		origNotify := p.Notify
		p.Notify = func(msg string) {
			notes = append(notes, msg)
			if origNotify != nil {
				origNotify(msg)
			}
		}
		h.fake.ExpireTable(p.snap.ResultTable.Table)
		p.RunHeaderMenuItem(p.ColumnIndex("total"), AddColumnMenuTitle, "ECDF")
	})

	if !waitSorted(t, func() bool { return len(notes) > 0 && !p.DerivePending() }) {
		t.Fatal("expired derive never notified or stayed pending")
	}

	onMain(t, func() {
		if p.Current() != origRun || p.ColumnIndex("ecdf_total") >= 0 {
			t.Error("expired derive altered results grid")
		}

		if !slices.Contains(notes, app.ReasonExpired) {
			t.Errorf("notes = %q, want %q", notes, app.ReasonExpired)
		}

		if !p.sort.probe.known || !p.sort.probe.res.Gone {
			t.Errorf("probe = %+v, want Gone=true", p.sort.probe)
		}
	})
}

// rebindResultsRun rebinds only the run it replaces: a derived column on a
// History or Open Job run leaves an earlier saved query's file ID alone,
// and one on a saved query keeps its file ID for the results and the
// chart.
func TestRebindResultsRunKeepsOtherQueriesFileID(t *testing.T) {
	s, _, _ := newLibraryShell(t, "SELECT 1")
	defer onMain(t, s.Close)

	onMain(t, func() {
		origFileID := s.Workspace.FileID()
		if origFileID == "" {
			t.Error("expected non-empty FileID")

			return
		}
		s.RunSQL("SELECT 1")
		firstRun := s.Results.Current()
		if firstRun == nil || s.resultsFileOf(firstRun.Snapshot().ID) != origFileID {
			t.Error("expected first run bound to origFileID")

			return
		}

		// Open an unrelated History job (showRunCore clears s.resultsFile).
		histRun := s.Runner.OpenJob(bq.JobRef{Project: "p", Location: "US", JobID: "j1"})
		s.showRun(histRun)
		if got := s.resultsFileOf(histRun.Snapshot().ID); got != "" {
			t.Errorf("histRun should have no fileID initially, got %q", got)
		}

		// Promoting a derived column on histRun must not steal origFileID.
		derivedRun := s.Runner.OpenJob(bq.JobRef{Project: "p", Location: "US", JobID: "j2"})
		s.promoteDerivedRun(histRun.Snapshot().ID, derivedRun)
		if got := s.resultsFileOf(derivedRun.Snapshot().ID); got != "" {
			t.Errorf("derived history run stole fileID %q, got %q", origFileID, got)
		}
		derivedRun.Release()

		// Promoting a derived column on firstRun must preserve origFileID on
		// both resultsFileOf and Chart.SourceFileID().
		s.showRun(firstRun)
		s.noteResultsFile(firstRun, origFileID)
		derivedFromFirst := s.Runner.OpenJob(bq.JobRef{Project: "p", Location: "US", JobID: "j3"})
		s.promoteDerivedRun(firstRun.Snapshot().ID, derivedFromFirst)
		if got := s.resultsFileOf(derivedFromFirst.Snapshot().ID); got != origFileID {
			t.Errorf("expected promoted derived run to keep fileID %q, got %q", origFileID, got)
		}
		if got := s.Chart.SourceFileID(); got != origFileID {
			t.Errorf("expected Chart.SourceFileID() == %q after promoteDerivedRun, got %q", origFileID, got)
		}
		derivedFromFirst.Release()
	})
}
