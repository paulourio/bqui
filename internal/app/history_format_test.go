package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func TestSumJobSlotMs(t *testing.T) {
	t.Run("plain jobs", func(t *testing.T) {
		rows := []JobRow{
			{Ref: bq.JobRef{JobID: "j1"}, SlotMs: 3_600_000},
			{Ref: bq.JobRef{JobID: "j2"}, SlotMs: 0},
			{Ref: bq.JobRef{JobID: "j3"}, SlotMs: 1_800_000},
			{Ref: bq.JobRef{JobID: "j4"}, SlotMs: -10},
		}
		got := SumJobSlotMs(rows)
		if got.SlotMs != 5_400_000 || got.Priced != 2 || got.SkippedChildren != 0 {
			t.Fatalf("got %+v, want SlotMs=5400000 Priced=2 SkippedChildren=0", got)
		}
	})

	t.Run("skips child jobs when parent script is also listed", func(t *testing.T) {
		rows := []JobRow{
			{Ref: bq.JobRef{JobID: "script1"}, SlotMs: 10_000},
			{Ref: bq.JobRef{JobID: "child1"}, ParentJobID: "script1", SlotMs: 4_000},
			{Ref: bq.JobRef{JobID: "child2"}, ParentJobID: "script1", SlotMs: 6_000},
			{Ref: bq.JobRef{JobID: "orphan_child"}, ParentJobID: "script_not_listed", SlotMs: 2_500},
		}
		got := SumJobSlotMs(rows)
		if got.SlotMs != 12_500 || got.Priced != 2 || got.SkippedChildren != 2 {
			t.Fatalf("got %+v, want SlotMs=12500 Priced=2 SkippedChildren=2", got)
		}
	})
}

func TestSumRunSlotMs(t *testing.T) {
	runs := []store.Run{
		{JobID: "r1", SlotMs: 3_600_000},
		{JobID: "r2", SlotMs: 0},
		{JobID: "r3", SlotMs: 7_200_000},
	}
	got := SumRunSlotMs(runs)
	if got.SlotMs != 10_800_000 || got.Priced != 2 {
		t.Fatalf("got %+v, want SlotMs=10800000 Priced=2", got)
	}
}

func TestFormatHistoryHeaderCount(t *testing.T) {
	pr := Pricing{PerSlotHour: 0.06, Symbol: "$"}
	totals := JobCostTotals{SlotMs: 36_000_000, Priced: 2, SkippedChildren: 1} // 10 slot-h = $0.60

	text, tip := FormatHistoryHeaderCount(50, true, "cut at 2026-12-16 10:00", "cut tip", totals, pr)
	wantText := "50+ jobs · $0.60+ · cut at 2026-12-16 10:00"
	if text != wantText {
		t.Fatalf("text = %q, want %q", text, wantText)
	}
	for _, want := range []string{"50 listed jobs", "$0.60", "10.00 slot-h", "$0.06/slot-h", "scroll to load more", "1 script child", "cut tip"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tip %q missing %q", tip, want)
		}
	}

	// Pricing hidden (price_per_slot_hour = 0): no cost suffix.
	hidden := Pricing{PerSlotHour: 0, Symbol: "$"}
	text, tip = FormatHistoryHeaderCount(12, false, "", "", totals, hidden)
	if text != "12 jobs" || tip != "" {
		t.Fatalf("hidden pricing: text=%q tip=%q", text, tip)
	}

	// Zero rows: no cost suffix.
	text, tip = FormatHistoryHeaderCount(0, false, "", "", JobCostTotals{}, pr)
	if text != "0 jobs" || tip != "" {
		t.Fatalf("zero rows: text=%q tip=%q", text, tip)
	}
}

func TestFormatRunsHeaderCount(t *testing.T) {
	pr := Pricing{PerSlotHour: 0.06, Symbol: "$"}

	// No runs have slot_ms recorded (older runs only): omit cost.
	text, tip := FormatRunsHeaderCount(5, false, RunCostTotals{}, pr)
	if text != "5 runs" || tip != "" {
		t.Fatalf("unpriced runs: text=%q tip=%q", text, tip)
	}

	// Partial recorded runs + capped list.
	text, tip = FormatRunsHeaderCount(200, true, RunCostTotals{SlotMs: 36_000_000, Priced: 3}, pr)
	if text != "200+ runs · $0.60+" {
		t.Fatalf("text = %q, want %q", text, "200+ runs · $0.60+")
	}
	for _, want := range []string{"$0.60", "10.00 slot-h", "3 of 200 runs", "capped"} {
		if !strings.Contains(tip, want) {
			t.Errorf("tip %q missing %q", tip, want)
		}
	}

	// Hidden pricing omits cost even when slot_ms > 0.
	text, tip = FormatRunsHeaderCount(3, false, RunCostTotals{SlotMs: 36_000_000, Priced: 3}, Pricing{PerSlotHour: 0, Symbol: "$"})
	if text != "3 runs" || tip != "" {
		t.Fatalf("hidden pricing runs: text=%q tip=%q", text, tip)
	}
}

func TestJobQueryBadge(t *testing.T) {
	cases := []struct {
		name      string
		row       JobRow
		summary   string
		wantLabel string
		wantKind  StatementBadgeKind
	}{
		{
			name:    "plain SELECT suppressed",
			row:     JobRow{Type: "QUERY", Statement: "SELECT", SQL: "SELECT a FROM t"},
			summary: "SELECT a FROM t",
		},
		{
			name:    "lowercase parenthesized select suppressed",
			row:     JobRow{Type: "QUERY", Statement: "SELECT", SQL: "(select 1) union all (select 2)"},
			summary: "(select 1) union all (select 2)",
		},
		{
			name:    "short WITH showing SELECT suppressed",
			row:     JobRow{Type: "QUERY", Statement: "SELECT", SQL: "WITH x AS (SELECT 1) SELECT * FROM x"},
			summary: "WITH x AS (SELECT 1) SELECT * FROM x",
		},
		{
			name:      "long comment hides SELECT so badge shows",
			row:       JobRow{Type: "QUERY", Statement: "SELECT", SQL: "-- daily revenue rollup for analytics team across all regions\nSELECT * FROM t"},
			summary:   "-- daily revenue rollup for analytics team across all regions SELECT * FROM t",
			wantLabel: "SELECT",
			wantKind:  BadgeRead,
		},
		{
			name:      "identifier substrings selected_id and from_date do not suppress SELECT",
			row:       JobRow{Type: "QUERY", Statement: "SELECT"},
			summary:   "-- check selected_id and from_date across all active partitions before aggregating",
			wantLabel: "SELECT",
			wantKind:  BadgeRead,
		},
		{
			name:      "long WITH hides SELECT and FROM so badge shows",
			row:       JobRow{Type: "QUERY", Statement: "SELECT"},
			summary:   "WITH very_long_common_table_expression_for_daily_metrics AS (/* body */ ...",
			wantLabel: "SELECT",
			wantKind:  BadgeRead,
		},
		{
			name:      "SCRIPT always badged even if starting with SELECT",
			row:       JobRow{Type: "QUERY", Statement: "SCRIPT", SQL: "SELECT 1; SELECT 2;"},
			summary:   "SELECT 1; SELECT 2;",
			wantLabel: "SCRIPT",
			wantKind:  BadgeScript,
		},
		{
			name:      "CTAS compacted",
			row:       JobRow{Type: "QUERY", Statement: "CREATE_TABLE_AS_SELECT"},
			summary:   "CREATE OR REPLACE TABLE p.d.t AS SELECT 1",
			wantLabel: "CTAS",
			wantKind:  BadgeDDL,
		},
		{
			name:      "CREATE_MATERIALIZED_VIEW compacted",
			row:       JobRow{Type: "QUERY", Statement: "CREATE_MATERIALIZED_VIEW"},
			summary:   "CREATE MATERIALIZED VIEW p.d.v AS SELECT 1",
			wantLabel: "CREATE MV",
			wantKind:  BadgeDDL,
		},
		{
			name:      "MERGE badged DML",
			row:       JobRow{Type: "QUERY", Statement: "MERGE"},
			summary:   "MERGE INTO p.d.t USING s ON ...",
			wantLabel: "MERGE",
			wantKind:  BadgeDML,
		},
		{
			name:      "DELETE badged destructive",
			row:       JobRow{Type: "QUERY", Statement: "DELETE"},
			summary:   "DELETE FROM p.d.t WHERE x = 1",
			wantLabel: "DELETE",
			wantKind:  BadgeDestructive,
		},
		{
			name:      "DROP_TABLE badged destructive",
			row:       JobRow{Type: "QUERY", Statement: "DROP_TABLE"},
			summary:   "DROP TABLE p.d.t",
			wantLabel: "DROP",
			wantKind:  BadgeDestructive,
		},
		{
			name:      "LOAD job with no SQL shows LOAD badge",
			row:       JobRow{Type: "LOAD"},
			summary:   "",
			wantLabel: "LOAD",
			wantKind:  BadgeData,
		},
		{
			name:    "bqui resort label suppressed",
			row:     JobRow{Type: "QUERY", Statement: "SELECT", SQL: "-- bqui: re-sort of job p:US.job_1 by col ASC\nSELECT * FROM t"},
			summary: "Re-sort of job_1 by col ▲",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := JobQueryBadge(tc.row, tc.summary)
			if got.Label != tc.wantLabel || got.Kind != tc.wantKind {
				t.Errorf("got %+v, want Label=%q Kind=%d", got, tc.wantLabel, tc.wantKind)
			}
		})
	}
}

func TestBytesRound(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1023, "1023 B"},
		{1024, "1 KiB"},
		{1536, "2 KiB"},
		{1024*1024 - 400, "1 MiB"},
		{6*(1<<20) + 130*(1<<10), "6 MiB"},
		{4*(1<<30) + 700*(1<<20), "5 GiB"},
	}

	for _, tc := range cases {
		if got := BytesRound(tc.n); got != tc.want {
			t.Errorf("BytesRound(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}
