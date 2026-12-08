//go:build darwin

package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func TestUsageStatusBarAndPopover(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	usage := app.NewUsageTracker(db, nil)
	fake := &app.FakeBackend{}

	var s *Shell

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
			Usage:         usage,
		})
		if serr != nil {
			t.Fatal(serr)
		}

		objc.Msg(s.Window, "orderFront:", objc.Nil)
	})
	t.Cleanup(func() { onMain(t, func() { s.Close() }) })

	var r *app.Run
	onMain(t, func() { r = s.startRun("SELECT 1", nil, "") })

	if r == nil {
		t.Fatal("run did not start")
	}

	waitDone(t, r)

	if !usage.Wait(5 * time.Second) {
		t.Fatal("timed out waiting for usage DB write")
	}

	onMain(t, func() {
		sum := s.UsageSummary()
		if sum.TodayJobs < 1 || sum.TodaySlotMs <= 0 || len(sum.Days) != app.UsageChartDays {
			t.Fatalf("usage summary after run = %+v", sum)
		}

		if lbl := s.UsageLabel(); !strings.HasPrefix(lbl, "Today ") {
			t.Errorf("UsageLabel = %q, want prefix Today", lbl)
		}

		// Open popover, exercise canvas drawing and hover, then close.
		s.ToggleUsagePopover()
		if !s.UsagePopoverShown() {
			t.Fatal("usage popover did not open")
		}

		s.usageBar.chart.Draw(appkit.MakeRect(0, 0, 376, usageChartH))
		s.usageBar.chart.MouseMoved(appkit.Point{X: 350, Y: 60})
		s.usageBar.chart.Draw(appkit.MakeRect(0, 0, 376, usageChartH))
		s.usageBar.chart.MouseExited()

		s.ToggleUsagePopover()
		if s.UsagePopoverShown() {
			t.Fatal("usage popover did not close")
		}
	})
}

func TestUsageScopeToggleAndPersistence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "usage-scope.db")

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	fake := &app.FakeBackend{}
	now := time.Now().UTC()
	// Add an external job run today by the signed-in user (e.g. Console/bq CLI, not bqui)
	// and a control job by another user (must be excluded by AllUsers: false).
	fake.AddJob(&bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: app.FakeProject, JobId: "ext_today_1", Location: "US"},
		UserEmail:     "you@example.com",
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY"},
		Status:        &bigquery.JobStatus{State: "DONE"},
		Statistics: &bigquery.JobStatistics{
			CreationTime: now.UnixMilli(),
			TotalSlotMs:  3_600_000, // 1 slot-hour = $0.06
			Query:        &bigquery.JobStatistics2{TotalBytesBilled: 10 << 20},
		},
	})
	fake.AddJob(&bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: app.FakeProject, JobId: "other_user_today", Location: "US"},
		UserEmail:     "ana@example.com",
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY"},
		Status:        &bigquery.JobStatus{State: "DONE"},
		Statistics: &bigquery.JobStatistics{
			CreationTime: now.UnixMilli(),
			TotalSlotMs:  90_000_000,
		},
	})

	usage := app.NewUsageTracker(db, nil)

	var s *Shell

	onMain(t, func() {
		var serr error

		s, serr = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
			Usage:         usage,
		})
		if serr != nil {
			t.Fatal(serr)
		}

		objc.Msg(s.Window, "orderFront:", objc.Nil)
	})

	// Default scope is All my jobs and cold-loads the external job (excluding other users).
	waitMain(t, "external job cold-loaded into usage", func() bool {
		sum := s.UsageSummary()

		return sum.Scope == app.UsageScopeAll && !sum.Loading && sum.TodaySlotMs == 3_600_000 && sum.TodayJobs == 1
	})

	onMain(t, func() {
		if s.UsageScope() != app.UsageScopeAll {
			t.Fatalf("default scope = %v, want UsageScopeAll", s.UsageScope())
		}

		s.ToggleUsagePopover()
		if !s.UsagePopoverShown() {
			t.Fatal("usage popover did not open")
		}

		u := s.usageBar
		if u.scope.Selected() != int(app.UsageScopeAll) {
			t.Errorf("scope segmented = %d, want %d", u.scope.Selected(), app.UsageScopeAll)
		}

		if objc.Send[bool](u.refreshBtn, "isHidden") {
			t.Error("refresh button hidden in All my jobs mode")
		}

		if meta := appkit.StringValue(u.metaLbl); !strings.Contains(meta, app.FakeProject) {
			t.Errorf("meta label = %q, want project %q", meta, app.FakeProject)
		}

		// Toggle to bqui only: external job disappears, Refresh & meta hide, Session appears.
		s.SetUsageScope(app.UsageScopeBqui)

		if sum := s.UsageSummary(); sum.Scope != app.UsageScopeBqui || sum.TodayJobs != 0 {
			t.Fatalf("bqui-only summary = %+v, want 0 bqui jobs", sum)
		}

		if u.scope.Selected() != int(app.UsageScopeBqui) {
			t.Errorf("scope segmented after toggle = %d, want %d", u.scope.Selected(), app.UsageScopeBqui)
		}

		if !objc.Send[bool](u.refreshBtn, "isHidden") {
			t.Error("refresh button visible in bqui-only mode")
		}

		if !objc.Send[bool](u.metaLbl, "isHidden") {
			t.Error("meta label visible in bqui-only mode")
		}

		if today := appkit.StringValue(u.todayLbl); !strings.Contains(today, "Session:") {
			t.Errorf("bqui-only today label = %q, want Session:", today)
		}

		s.ToggleUsagePopover()
		s.Close()
	})

	// Wait briefly for the async SetMeta write, then reopen and verify persistence.
	waitMain(t, "usage_scope persisted", func() bool {
		v, merr := db.Meta(t.Context(), usageScopeMetaKey)

		return merr == nil && v == "bqui"
	})

	_ = db.Close()

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	var s2 *Shell

	onMain(t, func() {
		var serr error

		s2, serr = NewShell(Options{
			Deterministic: true,
			Backend:       fake,
			Queries:       fake,
			Jobs:          fake,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
			Usage:         app.NewUsageTracker(db2, nil),
		})
		if serr != nil {
			t.Fatal(serr)
		}
	})
	t.Cleanup(func() { onMain(t, func() { s2.Close() }) })

	onMain(t, func() {
		if got := s2.UsageScope(); got != app.UsageScopeBqui {
			t.Errorf("restored UsageScope = %v, want UsageScopeBqui", got)
		}
	})
}

func TestServiceHealthStatusBarAndPopover(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		objc.Msg(s.Window, "orderFront:", objc.Nil)

		snap := s.HealthSnapshot()
		if len(snap.Services) != 5 {
			t.Fatalf("services = %+v, want 5", snap.Services)
		}

		wantNames := []string{"BigQuery", "bqpls", "Compose", "Autocomplete", "Catalog"}
		for i, want := range wantNames {
			if snap.Services[i].Name != want {
				t.Errorf("service[%d].Name = %q, want %q", i, snap.Services[i].Name, want)
			}
		}

		s.ToggleHealthPopover()
		if !s.HealthPopoverShown() {
			t.Fatal("health popover did not open")
		}

		// Opening the usage popover closes the health popover.
		s.ToggleUsagePopover()
		if s.HealthPopoverShown() {
			t.Error("opening usage popover should close health popover")
		}

		if !s.UsagePopoverShown() {
			t.Error("usage popover should be shown")
		}

		s.ToggleUsagePopover()
	})
}

func TestCostChangeWarningStatusBar(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		uri := "file:///cost-test.sql"

		// Initial 1 GiB estimate: no warning.
		s.ApplyCost(app.DocCost{
			URI:                 uri,
			TotalBytesProcessed: 1 << 30,
			Statements:          []app.CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
		})

		if d := s.CostDisplay(); d.Warning || s.CostText() != "Est. 1.00 GiB ($0.01)" {
			t.Fatalf("initial cost = %+v, text=%q", d, s.CostText())
		}

		// >10x increase triggers jump warning in status bar.
		s.ApplyCost(app.DocCost{
			URI:                 uri,
			TotalBytesProcessed: 340 << 30,
			Statements:          []app.CostStatement{{Label: "Est. 340 GiB ($2.07)", Source: "dry_run", BytesProcessed: 340 << 30}},
		})

		if d := s.CostDisplay(); !d.Warning || !d.Jump || !strings.Contains(s.CostText(), "→") || !strings.Contains(s.CostText(), "⚠") {
			t.Fatalf("jump warning = %+v, text=%q", d, s.CostText())
		}

		// Restoring filter clears jump warning.
		s.ApplyCost(app.DocCost{
			URI:                 uri,
			TotalBytesProcessed: 1 << 30,
			Statements:          []app.CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
		})

		if d := s.CostDisplay(); d.Warning || d.Jump {
			t.Fatalf("after restore = %+v, text=%q", d, s.CostText())
		}

		// Dropped required partition filter (BQP001) triggers warning and clears on fix.
		s.ApplyPartitionFilter(uri, []string{"Table events requires a filter on dt"})
		if d := s.CostDisplay(); !d.Warning || !d.MissingPartitionFilter || !strings.Contains(s.CostText(), "Partition filter required ⚠") {
			t.Fatalf("partition filter warning = %+v, text=%q", d, s.CostText())
		}

		s.ApplyPartitionFilter(uri, nil)
		if d := s.CostDisplay(); d.Warning || d.MissingPartitionFilter {
			t.Fatalf("cleared partition filter = %+v, text=%q", d, s.CostText())
		}
	})
}
