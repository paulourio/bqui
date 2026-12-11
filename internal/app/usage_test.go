package app

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func TestSlotHourPricingAndFormatting(t *testing.T) {
	def := DefaultPricing()

	// 1 slot-hour = 3,600,000 ms * $0.06 = $0.06.
	if got := def.Cost(3_600_000); math.Abs(got-0.06) > 1e-9 {
		t.Fatalf("Cost(1h) at 0.06 = %v, want 0.06", got)
	}

	for _, p := range []Pricing{
		{PerSlotHour: 0.06}, {PerSlotHour: 0}, {PerSlotHour: math.NaN()}, {PerSlotHour: math.Inf(1)},
	} {
		for _, ms := range []int64{0, -100, 3_600_000} {
			if got := p.Cost(ms); (got != 0) != (ms > 0 && p.PerSlotHour == 0.06) {
				t.Errorf("Pricing%+v.Cost(%d) = %v", p, ms, got)
			}
		}
	}

	for _, c := range []struct {
		p      Pricing
		amount float64
		want   string
	}{
		{def, 0, "$0.00"},
		{def, math.NaN(), "$0.00"},
		{def, 0.001, "<$0.01"},
		{def, 0.005, "$0.01"},
		{def, 1.234, "$1.23"},
		{def, 999.994, "$999.99"},
		{def, 1234.5, "$1234"},
		{Pricing{Symbol: "R$"}, 1.234, "R$1.23"},
		{Pricing{Symbol: "R$"}, 0.001, "<R$0.01"},
		{Pricing{Symbol: "€"}, 0, "€0.00"},
		{Pricing{Symbol: "EUR"}, 1.234, "EUR 1.23"},
		{Pricing{}, 1.234, "$1.23"}, // the zero value writes dollars
	} {
		if got := c.p.Format(c.amount); got != c.want {
			t.Errorf("Pricing{Symbol: %q}.Format(%v) = %q, want %q", c.p.Symbol, c.amount, got, c.want)
		}
	}

	if got := (Pricing{PerSlotHour: 0.33, Symbol: "R$"}).Rate(); got != "R$0.33/slot-h" {
		t.Errorf("Rate = %q", got)
	}

	for v, want := range map[float64]string{0: "R$0", 0.005: "R$0.005", 0.25: "R$0.25", 120: "R$120"} {
		if got := (Pricing{Symbol: "R$"}).Tick(v); got != want {
			t.Errorf("Tick(%v) = %q, want %q", v, got, want)
		}
	}

	if got := def.Tick(0.25); got != "$0.25" {
		t.Errorf("default Tick = %q", got)
	}
}

func TestReadPricing(t *testing.T) {
	usage := func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}

		return map[string]any{"usage": m}
	}

	for _, c := range []struct {
		name     string
		ui       map[string]any
		symbol   string
		want     Pricing
		warnings int
	}{
		{"unset", nil, "$", DefaultPricing(), 0},
		{"price", usage("price_per_slot_hour", 0.12), "$", Pricing{0.12, "$"}, 0},
		{"zero int price", usage("price_per_slot_hour", int64(0)), "$", Pricing{0, "$"}, 0},
		{"negative price", usage("price_per_slot_hour", -1.0), "$", DefaultPricing(), 1},
		{"price in the user file's currency", usage("price_per_slot_hour", 0.33), "R$", Pricing{0.33, "R$"}, 0},
	} {
		got, w := ReadPricing(c.ui, c.symbol)
		if got != c.want || len(w) != c.warnings {
			t.Errorf("%s: ReadPricing = %+v, warnings %q; want %+v and %d", c.name, got, w, c.want, c.warnings)
		}
	}
}

func TestReadUserCurrencySymbol(t *testing.T) {
	dir := t.TempDir()

	for _, c := range []struct {
		name     string
		file     string
		want     string
		warnings int
	}{
		{"no cost table", "[labels]\nteam = \"x\"\n", "$", 0},
		{"symbol", "[cost]\ncurrency_symbol = \"R$\"\n", "R$", 0},
		{"code", "[cost]\ncurrency_symbol = \"BRL\"\n", "BRL", 0},
		{"trimmed", "[cost]\ncurrency_symbol = \"  €  \"\n", "€", 0},
		{"empty", "[cost]\ncurrency_symbol = \"\"\n", "$", 1},
		{"too long", "[cost]\ncurrency_symbol = \"" + strings.Repeat("$", 9) + "\"\n", "$", 1},
		{"control character", "[cost]\ncurrency_symbol = \"R\\u0007\"\n", "$", 1},
		// bqlang takes an inner space; the Currency format writes none.
		{"inner space", "[cost]\ncurrency_symbol = \"R $\"\n", "$", 1},
		{"not a string", "[cost]\ncurrency_symbol = 1\n", "$", 0},
		{"earlier key", "[ui.usage]\ncurrency_symbol = \"R$\"\n", "R$", 1},
		{"earlier key under [cost]", "[cost]\ncurrency_symbol = \"€\"\n[ui.usage]\ncurrency_symbol = \"R$\"\n", "€", 0},
		{"earlier key with a space", "[ui.usage]\ncurrency_symbol = \"R $\"\n", "$", 2},
		{"does not decode", "[cost\n", "$", 0},
	} {
		path := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(path, []byte(c.file), 0o600); err != nil {
			t.Fatal(err)
		}

		got, w := ReadUserCurrencySymbol(path)
		if got != c.want || len(w) != c.warnings {
			t.Errorf("%s: ReadUserCurrencySymbol = %q, warnings %q; want %q and %d", c.name, got, w, c.want, c.warnings)
		}
	}

	if got, w := ReadUserCurrencySymbol(filepath.Join(dir, "missing.toml")); got != "$" || w != nil {
		t.Errorf("missing file: got %q, warnings %q", got, w)
	}

	if got, w := ReadUserCurrencySymbol(""); got != "$" || w != nil {
		t.Errorf("disabled user file: got %q, warnings %q", got, w)
	}
}

func TestUsageTrackerPricing(t *testing.T) {
	tr := NewUsageTracker(nil, nil)
	if got := tr.Pricing(); got != DefaultPricing() {
		t.Fatalf("new tracker pricing = %+v", got)
	}

	tr.SetPricing(Pricing{PerSlotHour: 0.33, Symbol: "R$"})

	if sum := tr.Summary(); sum.Pricing.Symbol != "R$" || !strings.HasPrefix(sum.StatusLabel(), "Today R$") ||
		!strings.Contains(sum.ToolTip(), "Rate: R$0.33/slot-h") {
		t.Errorf("summary in R$: label %q, tooltip %q", sum.StatusLabel(), sum.ToolTip())
	}

	tr.SetPricing(Pricing{PerSlotHour: math.NaN(), Symbol: "a b"})

	if got := tr.Pricing(); got != DefaultPricing() {
		t.Errorf("invalid pricing kept as %+v, want the default", got)
	}
}

func TestUsageTrackerPersistenceDedupeAndChartSeries(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bqui.db")

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC)

	// Seed a prior day 5 days ago directly in SQLite.
	prior := now.AddDate(0, 0, -5)
	if _, err = db.RecordUsage(context.Background(), prior, time.UTC, "p:US.prior", 7_200_000, 20<<20); err != nil {
		t.Fatal(err)
	}

	tr := NewUsageTracker(db, nil)
	tr.now = func() time.Time { return now }
	tr.zone = time.UTC
	tr.reload()

	// 1. Successful query counts.
	if !tr.Record(RunSnapshot{
		ID:      1,
		Kind:    RunKindQuery,
		SQL:     "SELECT 1",
		State:   RunDone,
		Started: now,
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "j1"},
		SlotMs:  3_600_000,
		Result:  &bq.QueryResult{BytesBilled: 10 << 20},
	}) {
		t.Fatal("expected first query to be recorded")
	}

	// 2. Duplicate job is ignored.
	if tr.Record(RunSnapshot{
		ID:      2,
		Kind:    RunKindQuery,
		SQL:     "SELECT 1",
		State:   RunDone,
		Started: now,
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "j1"},
		SlotMs:  3_600_000,
	}) {
		t.Fatal("duplicate job should not be recorded twice")
	}

	// 3. Failed and cancelled runs count too (decided 2026-11-29).
	if !tr.Record(RunSnapshot{
		ID:         3,
		Kind:       RunKindQuery,
		SQL:        "SELECT bad",
		State:      RunFailed,
		Started:    now,
		Job:        &bq.JobRef{Project: "p", Location: "US", JobID: "j2"},
		JobDetails: &bigquery.Job{Statistics: &bigquery.JobStatistics{TotalSlotMs: 1_800_000}},
	}) {
		t.Fatal("failed job should be recorded")
	}

	if !tr.Record(RunSnapshot{
		ID:      4,
		Kind:    RunKindQuery,
		SQL:     "SELECT slow",
		State:   RunCancelled,
		Started: now,
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "j3"},
		SlotMs:  1_800_000,
	}) {
		t.Fatal("cancelled job should be recorded")
	}

	// 4. Negative controls: History Show Results (RunKindJob), Storage preview,
	//    EndSessionSQL, and still-running snapshots are never counted.
	for _, skip := range []RunSnapshot{
		{ID: 5, Kind: RunKindJob, State: RunDone, Started: now, Job: &bq.JobRef{Project: "p", Location: "US", JobID: "hist"}, SlotMs: 9_000_000},
		{ID: 6, Kind: RunKindPreview, State: RunDone, Started: now},
		{ID: 7, Kind: RunKindQuery, SQL: EndSessionSQL, State: RunDone, Started: now, SlotMs: 100},
		{ID: 8, Kind: RunKindQuery, SQL: "SELECT 1", State: RunRunning, Started: now, SlotMs: 500},
	} {
		if tr.Record(skip) {
			t.Errorf("snapshot %+v should not be counted", skip)
		}
	}

	if !tr.Wait(5 * time.Second) {
		t.Fatal("timed out waiting for usage persistence")
	}

	sum := tr.Summary()
	if len(sum.Days) != UsageChartDays {
		t.Fatalf("len(Days) = %d, want %d", len(sum.Days), UsageChartDays)
	}

	// Today: j1 (3.6M) + j2 (1.8M) + j3 (1.8M) = 7.2M ms = 2 slot-hours = $0.12.
	if sum.TodaySlotMs != 7_200_000 || sum.TodayJobs != 3 || math.Abs(sum.TodayCost-0.12) > 1e-9 {
		t.Fatalf("today = %+v, want 7.2M ms, 3 jobs, $0.12", sum)
	}

	if sum.StatusLabel() != "Today $0.12" {
		t.Errorf("StatusLabel = %q, want %q", sum.StatusLabel(), "Today $0.12")
	}

	// 30-day total includes prior day (7.2M) + today (7.2M) = 14.4M ms = $0.24.
	if sum.Total30SlotMs != 14_400_000 || sum.Total30Jobs != 4 || math.Abs(sum.Total30Cost-0.24) > 1e-9 {
		t.Fatalf("total30 = %d ms, %d jobs, $%v", sum.Total30SlotMs, sum.Total30Jobs, sum.Total30Cost)
	}

	// Prior day sits at index 24 (29 - 5); zero days have 0 slot_ms.
	if sum.Days[24].SlotMs != 7_200_000 || sum.Days[23].SlotMs != 0 || sum.Days[29].Day != "2026-12-01" {
		t.Errorf("days[23..29] unexpected: d23=%+v d24=%+v d29=%+v", sum.Days[23], sum.Days[24], sum.Days[29])
	}

	// Reopen on a fresh tracker: prior DB totals load, and re-recording j1 does not double count.
	_ = db.Close()

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	tr2 := NewUsageTracker(db2, nil)
	tr2.now = func() time.Time { return now }
	tr2.zone = time.UTC
	tr2.reload()

	tr2.Record(RunSnapshot{
		ID:      99,
		Kind:    RunKindQuery,
		SQL:     "SELECT 1",
		State:   RunDone,
		Started: now,
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "j1"},
		SlotMs:  3_600_000,
	})

	if !tr2.Wait(5 * time.Second) {
		t.Fatal("timed out waiting for tr2")
	}

	if got := tr2.Summary(); got.TodaySlotMs != 7_200_000 || got.TodayJobs != 3 {
		t.Fatalf("after restart dedup, today = %d ms, %d jobs; want 7200000, 3", got.TodaySlotMs, got.TodayJobs)
	}

	// Price = 0 switches label to slot time.
	tr2.SetPricing(Pricing{Symbol: "$"})
	if lbl := tr2.Summary().StatusLabel(); !strings.Contains(lbl, "slot-h") {
		t.Errorf("price=0 StatusLabel = %q, want slot-h", lbl)
	}
}

func TestJobSectionsSlotTimeCost(t *testing.T) {
	j := &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: "p", Location: "US", JobId: "j1"},
		Statistics:   &bigquery.JobStatistics{TotalSlotMs: 3_600_000},
	}

	// Without a price, Slot-time cost is omitted.
	secs := (Formatter{Loc: time.UTC}).JobSections(j)
	for _, s := range secs {
		for _, r := range s.Rows {
			if r.Key == "Slot-time cost" {
				t.Fatalf("unexpected Slot-time cost row when price is 0: %+v", r)
			}
		}
	}

	// At R$0.33 per slot-hour, Slot-time cost shows R$0.33.
	secs = (Formatter{Loc: time.UTC, Pricing: Pricing{PerSlotHour: 0.33, Symbol: "R$"}}).JobSections(j)
	found := false

	for _, s := range secs {
		for _, r := range s.Rows {
			if r.Key == "Slot-time cost" && r.Value == "R$0.33" {
				found = true
			}
		}
	}

	if !found {
		t.Fatalf("Slot-time cost row not found in %+v", secs)
	}
}

func TestFormatSlotSeconds(t *testing.T) {
	unit := "\u00a0" + SlotSecondUnit
	hours := "\u00a0" + SlotHourUnit

	for _, c := range []struct {
		ms   int64
		want string
	}{
		{0, "<0.1" + unit},
		{49, "<0.1" + unit},
		{50, "0.1" + unit},
		{640, "0.6" + unit},
		{3_200, "3.2" + unit},
		{9_940, "9.9" + unit},
		{9_949, "9.9" + unit},
		{9_950, "10" + unit}, // rounds into whole seconds, never "10.0"
		{9_960, "10" + unit},
		{10_499, "10" + unit},
		{10_500, "11" + unit},
		{45_000, "45" + unit},
		{45_999, "46" + unit}, // rounded, not truncated
		{1_250_000, "1,250" + unit},
		{3_599_499, "3,599" + unit},
		{3_599_500, "1.00" + hours},
		{9_000_000, "2.50" + hours},
	} {
		if got := FormatSlotSeconds(c.ms); got != c.want {
			t.Errorf("FormatSlotSeconds(%d) = %q, want %q", c.ms, got, c.want)
		}
	}
}

func TestJobUsage(t *testing.T) {
	def := DefaultPricing()
	slot := "3.2\u00a0" + SlotSecondUnit

	for _, c := range []struct {
		name string
		p    Pricing
		ms   int64
		want []string
	}{
		{"default", def, 3_200, []string{slot, "<$0.01"}},
		{"hour", def, 3_600_000, []string{"1.00\u00a0" + SlotHourUnit, "$0.06"}},
		{"reais", Pricing{PerSlotHour: 0.33, Symbol: "R$"}, 3_600_000, []string{"1.00\u00a0" + SlotHourUnit, "R$0.33"}},
		{"no price", Pricing{Symbol: "R$"}, 3_200, []string{slot}},
		{"no slot time", def, 0, nil},
	} {
		if got := c.p.JobUsage(c.ms); !slices.Equal(got, c.want) {
			t.Errorf("%s: JobUsage(%d) = %q, want %q", c.name, c.ms, got, c.want)
		}
	}
}

// TestUsageTrackerTodayFollowsLocalMidnight checks that Today and the chart's
// days start at midnight in the tracker's zone. UTC is the control: there the
// evening job belongs to the next day.
func TestUsageTrackerTodayFollowsLocalMidnight(t *testing.T) {
	brt := time.FixedZone("BRT", -3*3600)
	now := time.Date(2026, 12, 2, 1, 30, 0, 0, time.UTC) // 22:30 on Dec 1 in BRT

	jobs := []struct {
		id     string
		at     time.Time
		slotMs int64
	}{
		{"morning", time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC), 1_000},  // Dec 1 10:00 BRT
		{"evening", time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC), 2_000},   // Dec 1 22:00 BRT
		{"lastNight", time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC), 4_000}, // Nov 30 23:00 BRT
	}

	cases := []struct {
		zone          *time.Location
		today         string
		todaySlotMs   int64
		yesterdaySlot int64
	}{
		{brt, "2026-12-01", 3_000, 4_000},
		{time.UTC, "2026-12-02", 2_000, 5_000},
	}

	for _, tc := range cases {
		t.Run(tc.zone.String(), func(t *testing.T) {
			db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()

			tr := NewUsageTracker(db, nil)
			tr.now = func() time.Time { return now }
			tr.zone = tc.zone

			for i, j := range jobs {
				tr.Record(RunSnapshot{
					ID: i + 1, Kind: RunKindQuery, SQL: "SELECT 1", State: RunDone, Started: j.at,
					Job: &bq.JobRef{Project: "p", Location: "US", JobID: j.id}, SlotMs: j.slotMs,
				})
			}

			check := func(label string, s UsageSummary) {
				t.Helper()

				last, prev := s.Days[len(s.Days)-1], s.Days[len(s.Days)-2]
				if s.TodayDay != tc.today || s.TodaySlotMs != tc.todaySlotMs || last.Day != tc.today || last.SlotMs != tc.todaySlotMs {
					t.Errorf("%s: today %s %d ms, last bar %s %d ms; want %s %d ms",
						label, s.TodayDay, s.TodaySlotMs, last.Day, last.SlotMs, tc.today, tc.todaySlotMs)
				}

				if prev.SlotMs != tc.yesterdaySlot {
					t.Errorf("%s: yesterday %s %d ms, want %d", label, prev.Day, prev.SlotMs, tc.yesterdaySlot)
				}

				if !last.Date.Equal(usageToday(now, tc.zone)) || last.Date.In(tc.zone).Hour() != 0 {
					t.Errorf("%s: last bar date %v, want midnight in %s", label, last.Date, tc.zone)
				}
			}

			check("live", tr.Summary())

			if !tr.Wait(5 * time.Second) {
				t.Fatal("usage writes did not finish")
			}

			// A new launch reads the same days back from SQLite.
			tr2 := NewUsageTracker(db, nil)
			tr2.now = func() time.Time { return now }
			tr2.zone = tc.zone
			tr2.reload()
			check("reloaded", tr2.Summary())
		})
	}
}
