//go:build darwin

package ui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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
