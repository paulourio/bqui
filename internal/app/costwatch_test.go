package app

import (
	"math"
	"strings"
	"testing"
)

func TestCostWatcherJumpThreshold(t *testing.T) {
	var w CostWatcher

	// Initial estimate establishes baseline; no warning.
	d := w.OnCost(DocCost{
		URI:                 "file:///q1.sql",
		TotalBytesProcessed: 1 << 30, // 1 GiB
		FormattedBytes:      "1.00 GiB",
		FormattedCost:       "$0.01",
		Statements:          []CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
	})
	if d.Warning || d.Jump || d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("initial = %+v", d)
	}

	// Control: exactly 10× increase does NOT trigger (>10× required).
	d = w.OnCost(DocCost{
		URI:                 "file:///q1.sql",
		TotalBytesProcessed: 10 << 30, // 10 GiB
		Statements:          []CostStatement{{Label: "Est. 10.00 GiB ($0.06)", Source: "dry_run", BytesProcessed: 10 << 30}},
	})
	if d.Warning || d.Jump {
		t.Fatalf("exactly 10x should not warn: %+v", d)
	}

	// Back down to 1 GiB.
	_ = w.OnCost(DocCost{
		URI:                 "file:///q1.sql",
		TotalBytesProcessed: 1 << 30,
		Statements:          []CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
	})

	// Transient syntax error mid-edit must NOT erase the 1 GiB baseline.
	_ = w.OnCost(DocCost{
		URI:        "file:///q1.sql",
		ErrorCount: 1,
		Errors:     []CostError{{Line: 1, Message: "Syntax error"}},
	})

	// Finishing the edit increases scan to 340 GiB (>10×) -> warning!
	d = w.OnCost(DocCost{
		URI:                 "file:///q1.sql",
		TotalBytesProcessed: 340 << 30,
		Statements:          []CostStatement{{Label: "Est. 340 GiB ($2.07)", Source: "dry_run", BytesProcessed: 340 << 30}},
	})
	if !d.Warning || !d.Jump || !strings.Contains(d.Text, "→") || !strings.Contains(d.Text, "⚠") {
		t.Fatalf("jump warning = %+v", d)
	}

	// Another minor edit while still >10× keeps warning against original 1 GiB baseline.
	d = w.OnCost(DocCost{
		URI:                 "file:///q1.sql",
		TotalBytesProcessed: 400 << 30,
		Statements:          []CostStatement{{Label: "Est. 400 GiB ($2.44)", Source: "dry_run", BytesProcessed: 400 << 30}},
	})
	if !d.Warning || !d.Jump || !strings.Contains(d.Text, "1.00 GiB → 400.00 GiB") {
		t.Fatalf("sustained jump = %+v", d)
	}

	// Restoring the filter drops bytes back within 10× -> warning clears.
	d = w.OnCost(DocCost{
		URI:                 "file:///q1.sql",
		TotalBytesProcessed: 2 << 30,
		Statements:          []CostStatement{{Label: "Est. 2.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 2 << 30}},
	})
	if d.Warning || d.Jump || d.Text != "Est. 2.00 GiB ($0.01)" {
		t.Fatalf("after fix = %+v", d)
	}
}

// costOf is one statement's estimate as bqpls publishes it.
func costOf(gib int64, source string) DocCost {
	return DocCost{
		URI:                 "file:///events.sql",
		TotalBytesProcessed: gib << 30,
		Source:              source,
		Statements:          []CostStatement{{Label: "Est.", Source: source, BytesProcessed: gib << 30}},
	}
}

// After each edit bqpls publishes the offline upper bound (whole tables, no
// pruning) until the debounced dry run returns. The bound must not count
// against a dry-run baseline, or a pruned query warns after every edit.
func TestCostWatcherOfflineBoundWhileDryRunPending(t *testing.T) {
	var w CostWatcher

	steps := []struct {
		name string
		cost DocCost
		jump bool
	}{
		{"open: bound before the first dry run", costOf(340, "offline"), false},
		{"first dry run (pruned)", costOf(1, "dry_run"), false},
		{"edit: bound while the dry run is pending", costOf(340, "offline"), false},
		{"edit's dry run, still pruned", costOf(2, "dry_run"), false},
		{"filter dropped: bound while pending", costOf(340, "offline"), false},
		{"filter dropped: dry run", costOf(340, "dry_run"), true},
		{"next edit: bound while pending keeps the warning", costOf(340, "offline"), true},
		{"filter restored: dry run", costOf(1, "dry_run"), false},
	}

	for _, s := range steps {
		d := w.OnCost(s.cost)
		if d.Jump != s.jump {
			t.Fatalf("%s: jump = %v, want %v (%+v)", s.name, d.Jump, s.jump, d)
		}

		if s.jump && !strings.Contains(d.Text, "2.00 GiB → 340.00 GiB") {
			t.Fatalf("%s: text = %q", s.name, d.Text)
		}
	}
}

// Without dry runs (BigQuery API off) bounds are compared with bounds: a
// join to a much larger table still warns.
func TestCostWatcherOfflineOnly(t *testing.T) {
	var w CostWatcher

	if d := w.OnCost(costOf(1, "offline")); d.Jump {
		t.Fatalf("baseline: %+v", d)
	}

	if d := w.OnCost(costOf(50, "offline")); !d.Jump {
		t.Fatalf("bigger join: %+v", d)
	}

	if d := w.OnCost(costOf(2, "dry_run")); d.Jump {
		t.Fatalf("a dry run replaces an offline baseline: %+v", d)
	}
}

// mibCost is a dry run of n MiB.
func mibCost(n int64) DocCost {
	return DocCost{
		URI:                 "file:///events.sql",
		TotalBytesProcessed: n << 20,
		Statements:          []CostStatement{{Label: "Est.", Source: "dry_run", BytesProcessed: n << 20}},
	}
}

// A pruned query can read no partition at all (a day not loaded yet):
// its 0 B dry run is a baseline, not a missing estimate. Sizes under
// BigQuery's 10 MiB minimum count as 10 MiB, so tiny queries do not warn.
func TestCostWatcherZeroAndSmallBaselines(t *testing.T) {
	cases := []struct {
		name     string
		from, to int64 // MiB
		jump     bool
	}{
		{"0 B to a full scan", 0, 911, true},
		{"0 B to just over ten times the floor", 0, 101, true},
		{"0 B to exactly ten times the floor", 0, 100, false},
		{"2 MiB to 30 MiB", 2, 30, false},
		{"1 MiB to 200 MiB", 1, 200, true},
		{"10 GiB to 101 GiB", 10 << 10, 101 << 10, true},
	}

	for _, c := range cases {
		var w CostWatcher

		_ = w.OnCost(mibCost(c.from))
		if d := w.OnCost(mibCost(c.to)); d.Jump != c.jump {
			t.Errorf("%s: jump = %v, want %v (%+v)", c.name, d.Jump, c.jump, d)
		}
	}

	var w CostWatcher

	_ = w.OnCost(mibCost(0))

	d := w.OnCost(mibCost(911))
	if !strings.Contains(d.Text, "0 B → ") || strings.Contains(d.ToolTip, "Inf") {
		t.Errorf("from 0 B: %+v", d)
	}
}

// A report with SQL errors totals only the statements that parse, so it
// must not become the baseline.
func TestCostWatcherErroredReportKeepsBaseline(t *testing.T) {
	var w CostWatcher

	_ = w.OnCost(mibCost(1 << 10))

	partial := mibCost(1)
	partial.ErrorCount = 1
	partial.Errors = []CostError{{Line: 3, Message: "Syntax error"}}
	_ = w.OnCost(partial)

	if d := w.OnCost(mibCost(2 << 10)); d.Jump {
		t.Errorf("a partial total became the baseline: %+v", d)
	}
}

func TestCostWatcherDocumentSwitchAndAcknowledgeRun(t *testing.T) {
	var w CostWatcher

	_ = w.OnCost(DocCost{URI: "file:///small.sql", TotalBytesProcessed: 1 << 20})

	// Switching to a much bigger file must NOT trigger a jump warning.
	d := w.OnCost(DocCost{
		URI:                 "file:///big.sql",
		TotalBytesProcessed: 500 << 30,
		Statements:          []CostStatement{{Label: "Est. 500 GiB ($3.05)", Source: "dry_run", BytesProcessed: 500 << 30}},
	})
	if d.Warning || d.Jump {
		t.Fatalf("file switch should reset baseline: %+v", d)
	}

	// Trigger a jump on big.sql, then AcknowledgeRun clears the jump.
	w.SetDocument("file:///edit.sql")
	_ = w.OnCost(DocCost{URI: "file:///edit.sql", TotalBytesProcessed: 1 << 20, Statements: []CostStatement{{Label: "Est. 1 MiB", Source: "dry_run"}}})
	d = w.OnCost(DocCost{URI: "file:///edit.sql", TotalBytesProcessed: 200 << 20, Statements: []CostStatement{{Label: "Est. 200 MiB", Source: "dry_run"}}})

	if !d.Jump {
		t.Fatalf("expected jump: %+v", d)
	}

	d = w.AcknowledgeRun()
	if d.Warning || d.Jump {
		t.Fatalf("AcknowledgeRun should clear jump: %+v", d)
	}
}

// Without an estimate the display has no text (the status bar hides the
// segment), not a placeholder.
func TestCostWatcherNoEstimateIsEmpty(t *testing.T) {
	var w CostWatcher

	if d := w.Display(); d.Text != "" || d.Warning {
		t.Errorf("before any estimate: %+v", d)
	}

	if d := w.OnCost(DocCost{URI: "file:///a.sql"}); d.Text != "" {
		t.Errorf("an estimate with no statements: %+v", d)
	}

	if d := w.OnCost(DocCost{URI: "file:///a.sql", Statements: []CostStatement{{Label: "Est. 1 GiB", Source: "dry_run"}}}); d.Text == "" {
		t.Errorf("an estimate shows no text: %+v", d)
	}
}

func TestCostWatcherRequiredPartitionFilter(t *testing.T) {
	var w CostWatcher

	w.SetDocument("file:///events.sql")
	_ = w.OnCost(DocCost{
		URI:                 "file:///events.sql",
		TotalBytesProcessed: 1 << 30,
		Statements:          []CostStatement{{Label: "Est. 1.00 GiB ($0.01)", Source: "dry_run", BytesProcessed: 1 << 30}},
	})

	// Diagnostics for another URI are ignored.
	if _, ok := w.OnPartitionFilter("file:///other.sql", []string{"missing"}); ok {
		t.Fatal("other URI diagnostic should be ignored")
	}

	// BQP001 diagnostic triggers warning.
	d, ok := w.OnPartitionFilter("file:///events.sql", []string{"Table events requires a filter on event_date"})
	if !ok || !d.Warning || !d.MissingPartitionFilter || !strings.Contains(d.Text, "Partition filter required ⚠") {
		t.Fatalf("partition filter warning = %+v (ok=%v)", d, ok)
	}

	// AcknowledgeRun does NOT clear a missing required partition filter.
	d = w.AcknowledgeRun()
	if !d.Warning || !d.MissingPartitionFilter {
		t.Fatalf("AcknowledgeRun should preserve partition filter warning: %+v", d)
	}

	// Restoring the filter clears the warning.
	d, ok = w.OnPartitionFilter("file:///events.sql", nil)
	if !ok || d.Warning || d.MissingPartitionFilter {
		t.Fatalf("clearing BQP001 should clear warning: %+v", d)
	}

	// Dry-run error fallback when BQP001 hasn't fired.
	d = w.OnCost(DocCost{
		URI:        "file:///events.sql",
		ErrorCount: 1,
		Errors:     []CostError{{Message: "Cannot query over table 'p.d.events' without a filter over column(s) 'event_date' that can be used for partition elimination"}},
	})
	if !d.Warning || !d.MissingPartitionFilter {
		t.Fatalf("dry-run partition error should warn: %+v", d)
	}
}

func TestExceedsJumpOverflowSafe(t *testing.T) {
	if exceedsJump(math.MaxInt64, math.MaxInt64/2) {
		t.Error("2x near MaxInt64 must not overflow into a false jump")
	}

	if exceedsJump(100, 10) {
		t.Error("exact 10x must be false")
	}

	if !exceedsJump(101, 10) {
		t.Error("10.1x must be true")
	}

	if exceedsJump(1000, 0) {
		t.Error("baseline 0 must be false")
	}
}

func TestCostWatcherPendingOfflineDoesNotFlicker(t *testing.T) {
	var w CostWatcher

	uri := "file:///q.sql"

	// Establish a live dry-run baseline.
	d := w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1 << 30,
		Statements: []CostStatement{{
			Label:          "Est. 1.00 GiB ($0.01)",
			Source:         costSourceDryRun,
			BytesProcessed: 1 << 30,
		}},
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("initial live = %+v", d)
	}

	// Single-statement offline bound while dry run is pending must not flicker.
	d = w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 2300 << 20,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 2.30 GiB ($0.01, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 2300 << 20,
		}},
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" || strings.Contains(d.Text, "offline") || strings.Contains(d.Text, "≤") {
		t.Fatalf("pending single offline flickered = %+v", d)
	}

	// Multi-statement offline bound while dry run is pending must not flicker.
	d = w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 2300 << 20,
		FormattedBytes:      "2.30 GiB",
		FormattedCost:       "$0.01",
		Statements: []CostStatement{
			{Label: "Est. 1.00 GiB ($0.01)", Source: costSourceDryRun, BytesProcessed: 1 << 30},
			{Label: "Est. ≤ 1.30 GiB ($0.01, offline)", Source: costSourceOffline, BytesProcessed: 1300 << 20},
		},
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" || strings.Contains(d.Text, "offline") {
		t.Fatalf("pending multi offline flickered = %+v", d)
	}

	// Status "pending" without statements must not clear or replace shown estimate.
	d = w.OnCost(DocCost{
		URI:     uri,
		Status:  "pending",
		Summary: "Estimating...",
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("pending without statements flickered = %+v", d)
	}

	// Live dry run completes -> displayed estimate updates.
	d = w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 2 << 30,
		Statements: []CostStatement{{
			Label:          "Est. 2.00 GiB ($0.01)",
			Source:         costSourceDryRun,
			BytesProcessed: 2 << 30,
		}},
	})
	if d.Text != "Est. 2.00 GiB ($0.01)" {
		t.Fatalf("settled live = %+v", d)
	}

	// With active BQP001 warning, pending offline still keeps the live estimate.
	d, ok := w.OnPartitionFilter(uri, []string{"Table events requires a filter on event_date"})
	if !ok || !d.Warning || !d.MissingPartitionFilter {
		t.Fatalf("partition filter = %+v (ok=%v)", d, ok)
	}

	d = w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 3 << 30,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 3.00 GiB ($0.02, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 3 << 30,
		}},
	})
	if d.Text != "Est. 2.00 GiB ($0.01) · Partition filter required ⚠" {
		t.Fatalf("pending offline with partition warning = %+v", d)
	}
}

func TestCostWatcherMidEditErrorKeepsShownCostAndUpdatesErrors(t *testing.T) {
	var w CostWatcher

	uri := "file:///edit.sql"

	// Establish live estimate.
	d := w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1 << 30,
		Statements: []CostStatement{{
			Label:          "Est. 1.00 GiB ($0.01)",
			Source:         costSourceDryRun,
			BytesProcessed: 1 << 30,
		}},
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("initial = %+v", d)
	}

	// Mid-edit syntax error with no statements must not flash empty.
	d = w.OnCost(DocCost{
		URI:        uri,
		Status:     "error",
		Summary:    "Invalid SQL (Ln 1)",
		ErrorCount: 1,
		Errors:     []CostError{{Line: 1, Message: "Syntax error"}},
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" || d.Warning {
		t.Fatalf("syntax error flashed = %+v", d)
	}

	// Mid-edit partial error with remaining statement must keep established estimate.
	d = w.OnCost(DocCost{
		URI:                 uri,
		Status:              "error",
		Summary:             "Invalid SQL (Ln 2)",
		TotalBytesProcessed: 10 << 20,
		ErrorCount:          1,
		Errors:              []CostError{{Line: 2, Message: "Syntax error"}},
		Statements: []CostStatement{{
			Label:          "Est. 10.00 MiB (<$0.01)",
			Source:         costSourceDryRun,
			BytesProcessed: 10 << 20,
		}},
	})
	if d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("partial error replaced shownCost = %+v", d)
	}

	// Mid-edit dry-run partition-filter error keeps shownCost AND updates Errors.
	d = w.OnCost(DocCost{
		URI:        uri,
		Status:     "error",
		ErrorCount: 1,
		Errors: []CostError{{
			Message: "Cannot query over table 'p.d.t' without a filter over column(s) 'dt' that can be used for partition elimination",
		}},
	})
	if !d.Warning || !d.MissingPartitionFilter || d.Text != "Est. 1.00 GiB ($0.01) · Partition filter required ⚠" {
		t.Fatalf("partition error = %+v", d)
	}

	// Fixing filter sends pending offline bound with cleared Errors -> warning clears, live estimate preserved.
	d = w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 3 << 30,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 3.00 GiB ($0.02, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 3 << 30,
		}},
	})
	if d.Warning || d.MissingPartitionFilter || d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("after fix pending offline = %+v", d)
	}

	// Live dry run settles -> new estimate is displayed.
	d = w.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1500 << 20,
		Statements: []CostStatement{{
			Label:          "Est. 1.50 GiB ($0.01)",
			Source:         costSourceDryRun,
			BytesProcessed: 1500 << 20,
		}},
	})
	if d.Text != "Est. 1.50 GiB ($0.01)" {
		t.Fatalf("settled live = %+v", d)
	}
}

func TestCostWatcherShownCostNegativeControls(t *testing.T) {
	uri := "file:///neg.sql"
	live := DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1 << 30,
		Statements: []CostStatement{{
			Label:          "Est. 1.00 GiB ($0.01)",
			Source:         costSourceDryRun,
			BytesProcessed: 1 << 30,
		}},
	}

	// 1. Clearing document (no statements, no errors) clears shownCost.
	var w CostWatcher
	if d := w.OnCost(live); d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("setup = %+v", d)
	}

	if d := w.OnCost(DocCost{URI: uri}); d.Text != "" || d.Warning {
		t.Fatalf("clearing document did not clear shownCost: %+v", d)
	}

	// 2. Reset() clears shownCost.
	_ = w.OnCost(live)
	w.Reset()

	if d := w.Display(); d.Text != "" || d.Warning {
		t.Fatalf("Reset did not clear shownCost: %+v", d)
	}

	// 3. SetDocument() clears shownCost.
	_ = w.OnCost(live)
	w.SetDocument("file:///other.sql")

	if d := w.Display(); d.Text != "" || d.Warning {
		t.Fatalf("SetDocument did not clear shownCost: %+v", d)
	}

	// 4. Offline baseline updates on subsequent offline estimates and keeps estimate on mid-edit error.
	var off CostWatcher

	d := off.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 1 << 30,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 1.00 GiB ($0.01, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 1 << 30,
		}},
	})
	if d.Text != "Est. ≤ 1.00 GiB ($0.01, offline)" {
		t.Fatalf("offline baseline = %+v", d)
	}

	d = off.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 2 << 30,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 2.00 GiB ($0.01, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 2 << 30,
		}},
	})
	if d.Text != "Est. ≤ 2.00 GiB ($0.01, offline)" {
		t.Fatalf("offline baseline should update on offline edit = %+v", d)
	}

	d = off.OnCost(DocCost{
		URI:        uri,
		Status:     "error",
		ErrorCount: 1,
		Errors:     []CostError{{Line: 1, Message: "Syntax error"}},
	})
	if d.Text != "Est. ≤ 2.00 GiB ($0.01, offline)" {
		t.Fatalf("offline baseline should not flash empty on error = %+v", d)
	}

	// 5. Pending status before any estimate shows nothing (not a placeholder).
	var fresh CostWatcher
	if d := fresh.OnCost(DocCost{URI: uri, Status: "pending", Summary: "Estimating..."}); d.Text != "" {
		t.Fatalf("fresh pending should be empty: %+v", d)
	}

	// 6. Clearing document while a >10x jump warning is active clears both shownCost and Jump.
	var jumpW CostWatcher
	_ = jumpW.OnCost(live)
	if d := jumpW.OnCost(DocCost{
		URI:                 uri,
		TotalBytesProcessed: 340 << 30,
		Statements: []CostStatement{{
			Label:          "Est. 340.00 GiB ($2.13)",
			Source:         costSourceDryRun,
			BytesProcessed: 340 << 30,
		}},
	}); !d.Jump || !d.Warning {
		t.Fatalf("expected active jump: %+v", d)
	}

	if d := jumpW.OnCost(DocCost{URI: uri}); d.Text != "" || d.Warning || d.Jump {
		t.Fatalf("clearing document left stale jump warning: %+v", d)
	}

	// 7. Terminal BigQuery dry_run error (e.g. missing table) and unavailable/config error clear stale shownCost.
	var errW CostWatcher
	_ = errW.OnCost(live)
	if d := errW.OnCost(DocCost{
		URI:        uri,
		Status:     "error",
		Summary:    "Dry run error",
		ErrorCount: 1,
		Errors:     []CostError{{Line: 1, Source: costSourceDryRun, Message: "Not found: Table p:d.missing"}},
	}); d.Text != "" || d.Warning {
		t.Fatalf("terminal dry_run error retained stale cost: %+v", d)
	}

	_ = errW.OnCost(live)
	if d := errW.OnCost(DocCost{
		URI:        uri,
		Status:     "unavailable",
		ErrorCount: 1,
		Errors:     []CostError{{Line: 1, Source: "config", Message: "bigquery_project is not configured"}},
	}); d.Text != "" || d.Warning {
		t.Fatalf("unavailable config error retained stale cost: %+v", d)
	}

	// 8. Settled final offline estimate (Status=="ok", Pending==false, e.g. Jinja template) replaces prior dry_run cost,
	// whereas intermediate pending offline estimate (Status=="ok", Pending==true) keeps prior dry_run cost without flicker.
	var settledW CostWatcher
	_ = settledW.OnCost(live)
	if d := settledW.OnCost(DocCost{
		URI:                 uri,
		Status:              "ok",
		Pending:             true,
		TotalBytesProcessed: 10 << 40,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 10.00 TiB ($62.50, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 10 << 40,
		}},
	}); d.Text != "Est. 1.00 GiB ($0.01)" {
		t.Fatalf("pending Status==ok offline flickered: %+v", d)
	}

	if d := settledW.OnCost(DocCost{
		URI:                 uri,
		Status:              "ok",
		Pending:             false,
		TotalBytesProcessed: 10 << 40,
		Source:              costSourceOffline,
		Statements: []CostStatement{{
			Label:          "Est. ≤ 10.00 TiB ($62.50, offline)",
			Source:         costSourceOffline,
			BytesProcessed: 10 << 40,
		}},
	}); d.Text != "Est. ≤ 10.00 TiB ($62.50, offline)" || d.Warning {
		t.Fatalf("settled final offline estimate blocked: %+v", d)
	}
}

// A document whose URI has capitals (file:///Users/…) keeps its partition
// filter warning and its jump baseline: setting the same document again
// changes nothing, whatever the case of the URIs the reports carry. The
// control: another document resets both.
func TestCostWatcherMixedCaseURI(t *testing.T) {
	const uri = "file:///Users/Alice/Queries/report.sql"

	cost := func(v int, gib int64) DocCost {
		label := "Est. " + strings.Repeat("x", v)

		return DocCost{
			URI: uri, Version: v, Source: "dry_run", TotalBytesProcessed: gib << 30,
			Statements: []CostStatement{{Label: label, Source: "dry_run", BytesProcessed: gib << 30}},
		}
	}

	var w CostWatcher

	w.SetDocument(uri)

	if _, ok := w.OnPartitionFilter(uri, []string{"Table events requires a partition filter"}); !ok {
		t.Fatal("the partition filter warning was dropped for a mixed-case URI")
	}

	w.OnCost(cost(1, 1))

	if d := w.OnCost(cost(2, 20)); !d.Jump {
		t.Fatalf("no jump warning from 1 GiB to 20 GiB: %+v", d)
	}

	w.SetDocument(uri)

	if d := w.Display(); !d.Jump || !d.MissingPartitionFilter {
		t.Fatalf("setting the same document again cleared the warnings: %+v", d)
	}

	w.SetDocument("file:///Users/Alice/Queries/other.sql")

	if d := w.Display(); d.Jump || d.MissingPartitionFilter || d.Text != "" {
		t.Fatalf("another document kept the warnings: %+v", d)
	}
}
