//go:build darwin

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// showPartitions inspects the fake's object name and opens the
// Partitions tab.
func showPartitions(t *testing.T, s *Shell, fake *app.FakeBackend, kind app.NodeKind, name string) {
	t.Helper()

	ref := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: name}

	tbl, err := fake.GetTable(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		s.Inspector.ShowTable(app.ObjectInfo{Kind: kind, Project: ref.Project, Dataset: ref.Dataset, Name: ref.Table}, tbl)

		if !s.Inspector.SegmentEnabled(segPartitions) {
			t.Fatalf("the Partitions tab is disabled for %s", name)
		}

		s.Inspector.SelectSegment(segPartitions)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
	})
}

// partitionsDone waits for the Partitions tab's listing to finish and
// returns it.
func partitionsDone(t *testing.T, s *Shell, what string) app.RunSnapshot {
	t.Helper()

	var snap app.RunSnapshot

	waitPreview(t, what, func() bool {
		var ok bool
		snap, ok = s.Inspector.PartitionsPane().Snapshot()

		return ok && (snap.State == app.RunDone || snap.State == app.RunFailed)
	})

	return snap
}

func firstPartition(t *testing.T, snap app.RunSnapshot) any {
	t.Helper()

	if snap.Grid == nil {
		t.Fatalf("no grid: %v %v", snap.State, snap.Err)
	}

	row, err := snap.Grid.Row(0)
	if err != nil {
		t.Fatal(err)
	}

	return row[0]
}

// A partitioned table lists its partitions newest first, from its
// INFORMATION_SCHEMA; showing it again shows the same listing without a
// query, and Refresh runs it again. A table without partitioning has no
// Partitions tab.
func TestInspectorPartitionsOfTable(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	showPartitions(t, s, fake, app.KindTable, "events")
	snap := partitionsDone(t, s, "the listing of events")

	if snap.State != app.RunDone || firstPartition(t, snap) != "2026-12-10" {
		t.Fatalf("listing = %v %v, first %v", snap.State, snap.Err, firstPartition(t, snap))
	}

	if n, _, _ := snap.Grid.Size(); n != app.FakePartitions {
		t.Errorf("rows = %d, want %d", n, app.FakePartitions)
	}

	onMain(t, func() {
		msg, tables, _, source := s.Inspector.PartitionsState()
		if msg != "" || len(tables) != 1 || source != partitionsSchemaSource || appkit.IsVisible(s.Inspector.PartitionsPicker()) {
			t.Errorf("state = %q %v %q, picker shown %v", msg, tables, source, appkit.IsVisible(s.Inspector.PartitionsPicker()))
		}

		// Row counts and sizes have default formats; other columns none.
		pane := s.Inspector.PartitionsPane()
		for col, want := range map[string]colstyle.Format{
			"total_rows":           {Kind: colstyle.FormatQuantity},
			"total_logical_bytes":  {Kind: colstyle.FormatBytes, Precision: colstyle.Decimals(0)},
			"total_billable_bytes": {Kind: colstyle.FormatBytes, Precision: colstyle.Decimals(0)},
			"storage_tier":         {Kind: colstyle.FormatDefault},
		} {
			if got := pane.styleOf(pane.ColumnIndex(col)).Format; got != want {
				t.Errorf("%s format = %+v, want %+v", col, got, want)
			}
		}

		// The first partition's 120,000 bytes read as a whole-unit size
		// (0 decimals), and Precision ▸ Auto restores fractional units.
		bytes := pane.ColumnIndex("total_logical_bytes")
		if row, err := snap.Grid.Row(0); err != nil {
			t.Errorf("row 0: %v", err)
		} else {
			if got := pane.cellText(bytes, row[bytes]); got != "117 KiB" {
				t.Errorf("size cell %v shows %q, want %q", row[bytes], got, "117 KiB")
			}

			wantAuto, _ := pane.style.formatter.Text(colstyle.Format{Kind: colstyle.FormatBytes}, results.TypeInt64, row[bytes])
			if !pane.RunHeaderMenuItem(bytes, precisionTitle, colstyle.PrecisionTitle(colstyle.PrecisionAuto)) {
				t.Error("Precision ▸ Auto not offered on total_logical_bytes")
			} else if got := pane.cellText(bytes, row[bytes]); got == "117 KiB" || got != wantAuto {
				t.Errorf("after Precision Auto, size cell shows %q, want %q", got, wantAuto)
			}
		}
	})

	users := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "users"}
	tbl, _ := fake.GetTable(context.Background(), users)

	onMain(t, func() {
		s.Inspector.ShowTable(app.ObjectInfo{Kind: app.KindTable, Project: users.Project, Dataset: users.Dataset, Name: users.Table}, tbl)

		if s.Inspector.SegmentEnabled(segPartitions) || s.Inspector.Segment() == segPartitions {
			t.Errorf("users is not partitioned: tab enabled %v, shown %v", s.Inspector.SegmentEnabled(segPartitions), s.Inspector.Segment())
		}
	})

	showPartitions(t, s, fake, app.KindTable, "events")

	if again := partitionsDone(t, s, "events again"); again.ID != snap.ID {
		t.Errorf("showing events again ran listing %d, want the kept %d", again.ID, snap.ID)
	}

	onMain(t, func() { s.Inspector.RefreshPartitions() })

	if fresh := partitionsDone(t, s, "the refreshed listing"); fresh.ID == snap.ID || fresh.State != app.RunDone {
		t.Errorf("refresh kept listing %d (%v)", fresh.ID, fresh.State)
	}
}

// A view reading several partitioned tables offers them in a pop-up; an
// hourly table's partitions read as hours.
func TestInspectorPartitionsViewPicker(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	showPartitions(t, s, fake, app.KindView, "v_joined")

	if first := firstPartition(t, partitionsDone(t, s, "the hourly listing")); first != "2026-12-10 23:00" {
		t.Fatalf("first hourly partition = %v", first)
	}

	onMain(t, func() {
		_, tables, chosen, _ := s.Inspector.PartitionsState()
		want := []string{app.FakeProject + ".analytics.sessions_hourly", app.FakeProject + ".analytics.events"}

		if len(tables) != 2 || tables[0] != want[0] || tables[1] != want[1] || chosen != 0 {
			t.Fatalf("tables %v, chosen %d; want %v", tables, chosen, want)
		}

		if !appkit.IsVisible(s.Inspector.PartitionsPicker()) {
			t.Error("the pop-up of base tables is hidden")
		}

		appkit.ChoosePopUpItem(s.Inspector.PartitionsPicker(), 1)
	})

	waitPreview(t, "the daily listing", func() bool {
		snap, ok := s.Inspector.PartitionsPane().Snapshot()

		return ok && snap.State == app.RunDone && strings.HasSuffix(snap.Title, ".events")
	})

	var snap app.RunSnapshot

	onMain(t, func() { snap, _ = s.Inspector.PartitionsPane().Snapshot() })

	if first := firstPartition(t, snap); first != "2026-12-10" {
		t.Errorf("first daily partition = %v", first)
	}
}

// A view's base table the caller cannot read is listed from the copy of
// INFORMATION_SCHEMA.PARTITIONS the user file names; without one, the
// listing says which key to set.
func TestInspectorPartitionsAuthorizedView(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	showPartitions(t, s, fake, app.KindView, "v_authorized")

	if snap := partitionsDone(t, s, "the failed listing"); snap.State != app.RunFailed ||
		!strings.Contains(snap.Err.Error(), "information_schema_partitions_table") {
		t.Fatalf("listing = %v, %v", snap.State, snap.Err)
	}

	err := app.SetUserKeys(s.opts.Config.UserConfigPath(), "ui.catalog", []app.UserKey{
		{Name: "information_schema_partitions_table", Value: app.FakePartitionsCopy},
	})
	if err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		s.applyUserSettings()
		s.Inspector.RefreshPartitions()
	})

	snap := partitionsDone(t, s, "the listing from the copy")
	if snap.State != app.RunDone || !strings.HasSuffix(snap.Title, ", from "+app.FakePartitionsCopy) {
		t.Fatalf("listing = %v %v %q", snap.State, snap.Err, snap.Title)
	}

	onMain(t, func() {
		if _, _, _, source := s.Inspector.PartitionsState(); !strings.HasPrefix(source, "From "+app.FakePartitionsCopy) {
			t.Errorf("source = %q", source)
		}

		pane := s.Inspector.PartitionsPane()
		bytes := pane.ColumnIndex("bytes")
		want := colstyle.Format{Kind: colstyle.FormatBytes, Precision: colstyle.Decimals(0)}
		if got := pane.styleOf(bytes).Format; got != want {
			t.Errorf("bytes format = %+v, want %+v", got, want)
		}

		if row, err := snap.Grid.Row(0); err != nil || pane.cellText(bytes, row[bytes]) != "117 KiB" {
			t.Errorf("copy size cell %v shows %q, want %q", row, pane.cellText(bytes, row[bytes]), "117 KiB")
		}
	})
}

// A Partitions tab restored at launch waits for Refresh instead of
// running a billed query unasked; Refresh lists, and zooming the preview
// zooms the listing too.
func TestInspectorPartitionsRestoredWaits(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	events := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "events"}
	tbl, _ := fake.GetTable(context.Background(), events)

	onMain(t, func() {
		s.Inspector.wantSeg = segPartitions // as restoreLayout sets it
		s.Inspector.ShowTable(app.ObjectInfo{Kind: app.KindTable, Project: events.Project, Dataset: events.Dataset, Name: events.Table}, tbl)

		msg, _, _, _ := s.Inspector.PartitionsState()
		if _, ran := s.Inspector.PartitionsPane().Snapshot(); s.Inspector.Segment() != segPartitions || msg != partitionsWaiting || ran {
			t.Fatalf("restored tab: shown %d, message %q, listing ran %v", s.Inspector.Segment(), msg, ran)
		}

		s.Inspector.RefreshPartitions()
	})

	if snap := partitionsDone(t, s, "the listing after Refresh"); snap.State != app.RunDone {
		t.Fatalf("listing = %v %v", snap.State, snap.Err)
	}

	onMain(t, func() {
		rowHeight := func(p *ResultsPane) float64 { return objc.Send[float64](p.Table.View, "rowHeight") }
		before := rowHeight(s.Inspector.PartitionsPane())

		s.setZoom(app.ZoomPreview, s.zoom.Level(app.ZoomPreview)+4)

		if got, want := rowHeight(s.Inspector.PartitionsPane()), rowHeight(s.Inspector.PreviewPane()); got == before || got != want {
			t.Errorf("listing row height %v → %v, preview's %v", before, got, want)
		}
	})
}

// Opening a job while a view's tables are being found drops the plan:
// no listing runs for the view the inspector no longer shows.
func TestInspectorPartitionsJobDropsPlan(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	view := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_joined"}
	tbl, _ := fake.GetTable(context.Background(), view)

	onMain(t, func() {
		s.Inspector.ShowTable(app.ObjectInfo{Kind: app.KindView, Project: view.Project, Dataset: view.Dataset, Name: view.Table}, tbl)
		s.Inspector.SelectSegment(segPartitions) // starts the plan
		s.Inspector.ShowJobDetails(bq.JobRef{Project: app.FakeProject, JobID: "job_1", Location: "US"},
			&bigquery.Job{Status: &bigquery.JobStatus{State: "DONE"}}, nil)
	})

	time.Sleep(time.Second) // the plan's answer, if any, lands meanwhile

	onMain(t, func() {
		if snap, ran := s.Inspector.PartitionsPane().Snapshot(); ran {
			t.Errorf("a listing ran after the job opened: %q", snap.Title)
		}
	})
}

// Query Partitions writes the selected partitions' filter into the
// editor's SELECT * of the same table, or appends a new query when the
// statement at the cursor is another, formatted either way; a base table
// behind an authorized view is queried through the view, with the column
// its copy's listing names.
func TestInspectorQueryPartitions(t *testing.T) {
	var fake *app.FakeBackend

	// query is the explorer's Query template, filtered by where ("": none),
	// and formatted is the same query as bqfmt writes it.
	query := func(table, where string) string {
		if where != "" {
			where = "\nWHERE " + where
		}

		return "SELECT *\nFROM `" + app.FakeProject + ".analytics." + table + "`" + where + "\nLIMIT 1000;" //nolint:unqueryvet // the template
	}
	formatted := func(table, where string) string {
		//nolint:unqueryvet // the template, formatted
		return "SELECT *\n  FROM `" + app.FakeProject + ".analytics." + table + "`\n WHERE " + where + "\n LIMIT 1000;"
	}

	s, _, _ := newLibraryShellWith(t, func(o *Options) {
		fake, _ = o.Backend.(*app.FakeBackend)
		o.Config = userFileLoader(t)
	}, query("events", ""))

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor page not ready")
	}

	showPartitions(t, s, fake, app.KindTable, "events")
	partitionsDone(t, s, "the listing of events")

	onMain(t, func() {
		pane := s.Inspector.PartitionsPane()
		pane.Table.SelectRows(1, 2)

		if got := menuTitles(pane.menu(1, "")); got[0] != queryPartitionsTitle {
			t.Errorf("menu on the selection = %v", got)
		}

		if got := menuTitles(pane.menu(5, "")); got[0] != queryPartitionTitle {
			t.Errorf("menu outside the selection = %v", got)
		}

		s.Inspector.QueryPartitions(1)
	})

	// Rows 1 and 2 follow each other: one BETWEEN over the DATE of the
	// TIMESTAMP column, placed in the open statement.
	filtered := formatted("events", "DATE(created_at) BETWEEN '2026-12-08' AND '2026-12-09'")
	waitSQL(t, s, "the filter in the statement", func(sql string) bool { return sql == filtered+"\n" }) // the file ends with a newline

	// The statement has a WHERE now: the next query is a new one.
	onMain(t, func() { s.Inspector.QueryPartitions(5) })

	day := formatted("events", "DATE(created_at) = '2026-12-05'")
	waitSQL(t, s, "the appended query", func(sql string) bool { return sql == filtered+"\n\n"+day })

	// Behind an authorized view, from the copy.
	if err := app.SetUserKeys(s.opts.Config.UserConfigPath(), "ui.catalog", []app.UserKey{
		{Name: "information_schema_partitions_table", Value: app.FakePartitionsCopy},
	}); err != nil {
		t.Fatal(err)
	}

	onMain(t, func() { s.applyUserSettings() })
	showPartitions(t, s, fake, app.KindView, "v_authorized")

	if snap := partitionsDone(t, s, "the listing from the copy"); snap.State != app.RunDone {
		t.Fatalf("listing = %v %v", snap.State, snap.Err)
	}

	onMain(t, func() { s.Inspector.QueryPartitions(0) })

	view := formatted("v_authorized", "DATE(created_at) = '2026-12-10'")
	waitSQL(t, s, "the query of the view", func(sql string) bool { return strings.HasSuffix(sql, "\n\n"+view) })
}

// waitSQL waits for the open query's text to satisfy ok, and fails with
// the text and the status bar when it does not.
func waitSQL(t *testing.T, s *Shell, what string, ok func(sql string) bool) {
	t.Helper()

	var sql, status string

	if waitFor(20*time.Second, func() bool {
		var done bool

		onMain(t, func() { sql, status = s.Workspace.Tab().SQL, s.Status(); done = ok(sql) })

		return done
	}) {
		return
	}

	t.Fatalf("timed out waiting for %s: the query holds %q; status %q", what, sql, status)
}

// The inspector's Refresh button shows for an object and a job, not for
// a result row, and reloads every tab: the preview and the partitions
// run again.
func TestInspectorRefreshButton(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	showPartitions(t, s, fake, app.KindTable, "events")
	before := partitionsDone(t, s, "the listing of events")

	onMain(t, func() {
		if !appkit.IsVisible(s.Inspector.RefreshButton()) {
			t.Error("Refresh is hidden for a table")
		}

		objc.Msg(s.Inspector.RefreshButton(), "performClick:", objc.Nil)
	})

	waitPreview(t, "the listing after Refresh", func() bool {
		snap, ok := s.Inspector.PartitionsPane().Snapshot()

		return ok && snap.ID != before.ID && snap.State == app.RunDone
	})

	onMain(t, func() {
		s.Inspector.ShowRow([]results.Field{{Name: "a", Type: "STRING"}}, []any{"x"}, 0, "")

		if appkit.IsVisible(s.Inspector.RefreshButton()) {
			t.Error("Refresh shows for a result row")
		}

		s.Inspector.ShowJobDetails(bq.JobRef{Project: app.FakeProject, JobID: "job_1", Location: "US"},
			&bigquery.Job{Status: &bigquery.JobStatus{State: "DONE"}}, nil)

		if !appkit.IsVisible(s.Inspector.RefreshButton()) {
			t.Error("Refresh is hidden for a job")
		}
	})
}
