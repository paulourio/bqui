package ui

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/plan"
)

func TestNodeDetail(t *testing.T) {
	t.Parallel()

	st := plan.Stage{SlotMs: 87, RecordsWritten: 164656, ShuffleBytes: 6 << 20, StartMs: 1000, EndMs: 2200}

	cases := map[plan.Metric]string{
		plan.MetricSlot:           "87 ms slot · 164,656 rows",
		plan.MetricDuration:       "1.2 s · 87 ms slot",
		plan.MetricRecordsWritten: "164,656 rows · 87 ms slot",
		plan.MetricShuffle:        "6.00 MiB shuffle · 87 ms slot",
		plan.MetricSpilled:        "0 B spilled · 87 ms slot",
	}
	for m, want := range cases {
		if got := nodeDetail(m, st); got != want {
			t.Errorf("metric %d: %q, want %q", m, got, want)
		}
	}

	if got := metricTitles(); len(got) != len(plan.Metrics) || got[0] != "Slot time" || got[3] != "Shuffle output" {
		t.Errorf("titles %q", got)
	}
}

func TestEdgeLabel(t *testing.T) {
	t.Parallel()

	for in, want := range map[int64]string{164656: "164,656 records", 1: "1 record", 0: "0 records", -1: ""} {
		if got := edgeLabel(in, false); got != want {
			t.Errorf("edgeLabel(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestNodePills(t *testing.T) {
	t.Parallel()

	three := []string{"SUM", "COUNT", "INNER JOIN"}
	if got := nodePills(three); !reflect.DeepEqual(got, three) {
		t.Errorf("at the cap: %q", got)
	}

	five := append(append([]string(nil), three...), "ROW_NUMBER", "ARRAY_AGG")
	if got := nodePills(five); !reflect.DeepEqual(got, []string{"SUM", "COUNT", "INNER JOIN", "+2"}) {
		t.Errorf("past the cap: %q", got)
	}

	if callsTip(five) != "Calls SUM, COUNT, INNER JOIN, ROW_NUMBER, ARRAY_AGG" || callsTip(nil) != "" {
		t.Errorf("tip %q", callsTip(five))
	}
}

func TestCallsNote(t *testing.T) {
	t.Parallel()

	if got := callsNote("SUM", []string{"S00", "S01"}); got != "Stages calling SUM: S00, S01" {
		t.Errorf("note %q", got)
	}

	var many []string
	for range graphMaxNoteStages + 2 {
		many = append(many, "S00")
	}

	if got := callsNote("SUM", many); !strings.HasSuffix(got, " and 2 more") || strings.Count(got, "S00") != graphMaxNoteStages {
		t.Errorf("long note %q", got)
	}

	under := many[:graphMaxNoteStages]
	if got := callsNote("SUM", under); strings.Contains(got, "more") {
		t.Errorf("note at the cap %q", got)
	}
}

func TestCutLeft(t *testing.T) {
	t.Parallel()

	fits := func(n int) func(string) bool {
		return func(s string) bool { return utf8.RuneCountInString(s) <= n }
	}

	name := "bigquery-public-data.samples.shakespeare"
	if got := cutLeft(name, fits(100)); got != name {
		t.Errorf("fitting name cut: %q", got)
	}

	if got := cutLeft(name, fits(20)); got != "…samples.shakespeare" {
		t.Errorf("cut %q", got)
	}

	if got := cutLeft(name, fits(1)); got != "…" {
		t.Errorf("nothing fits: %q", got)
	}
}

func TestTableTip(t *testing.T) {
	t.Parallel()

	got := tableTip(plan.TableNode{Name: "p.d.t", Stage: 9, Records: 5}, "S09: Join+")
	if got != "p.d.t\nData source read by S09: Join+" {
		t.Errorf("tip %q", got)
	}
}

func TestTablesNote(t *testing.T) {
	t.Parallel()

	if tablesNote(500, 0) != "" || tablesNote(500, 112) != "Showing 500 of 612 data sources" {
		t.Error("tablesNote")
	}

	if joinNotes("a", "") != "a" || joinNotes("", "b") != "b" || joinNotes("a", "b") != "a; b" {
		t.Error("joinNotes")
	}
}
