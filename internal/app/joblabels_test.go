package app

import (
	"maps"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func TestAutoLabelsSetting(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ui       map[string]any
		on, warn bool
	}{
		{"default", nil, true, false},
		{"on", map[string]any{"labels": map[string]any{"automatic": true}}, true, false},
		{"off", map[string]any{"labels": map[string]any{"automatic": false}}, false, false},
		{"invalid keeps the default", map[string]any{"labels": map[string]any{"automatic": "no"}}, true, true},
		{"unknown key", map[string]any{"labels": map[string]any{"autmatic": false}}, true, true},
	} {
		on, warnings := AutoLabels(tc.ui)
		if on != tc.on || (len(warnings) > 0) != tc.warn {
			t.Errorf("%s: on %v, warnings %q", tc.name, on, warnings)
		}
	}
}

func TestApplyConfigAutoLabels(t *testing.T) {
	// No configuration at all: the default is on.
	req := bq.QueryRequest{Project: "p"}
	if err := ApplyConfig(nil, &req, ConfigScope{Workbook: "Sales"}); err != nil {
		t.Fatal(err)
	}

	if want := map[string]string{LabelRunBy: RunByBqui, LabelWorkbook: "sales"}; !maps.Equal(req.Labels, want) {
		t.Errorf("no config: labels %v, want %v", req.Labels, want)
	}

	// The user's own keys win; no workbook adds run-by only.
	cfg := loadConfig(t, "[labels]\nrun-by = \"airflow\"\n", "")

	req = bq.QueryRequest{Project: "p"}
	if err := ApplyConfig(cfg, &req, ConfigScope{}); err != nil {
		t.Fatal(err)
	}

	if want := map[string]string{LabelRunBy: "airflow"}; !maps.Equal(req.Labels, want) {
		t.Errorf("user run-by: labels %v, want %v", req.Labels, want)
	}

	// Off: nothing added, and a request without labels keeps none.
	cfg = loadConfig(t, "[ui.labels]\nautomatic = false\n", "")

	req = bq.QueryRequest{Project: "p"}
	if err := ApplyConfig(cfg, &req, ConfigScope{Workbook: "Sales"}); err != nil {
		t.Fatal(err)
	}

	if req.Labels != nil {
		t.Errorf("off: labels %v, want none", req.Labels)
	}
}

func TestAddAutoLabelsLimit(t *testing.T) {
	user := func(n int) map[string]string {
		m := make(map[string]string, n)
		for i := range n {
			m["k"+strconv.Itoa(i)] = "v"
		}

		return m
	}

	for _, tc := range []struct {
		user            int
		runBy, workbook bool
	}{
		{maxJobLabels - 2, true, true}, // control: both fit
		{maxJobLabels - 1, true, false},
		{maxJobLabels, false, false},
	} {
		got := addAutoLabels(user(tc.user), "wb")
		_, runBy := got[LabelRunBy]
		_, workbook := got[LabelWorkbook]

		if len(got) > maxJobLabels || runBy != tc.runBy || workbook != tc.workbook {
			t.Errorf("%d user labels: %d labels, run-by %v, workbook %v", tc.user, len(got), runBy, workbook)
		}
	}
}

func TestWorkbookLabel(t *testing.T) {
	long := strings.Repeat("a", maxLabelValue)

	for _, tc := range []struct{ in, want string }{
		{"Q4 Revenue", "q4_revenue"},
		{"run-2024.11", "run-2024-11"},
		{"Ünïcödé 表", "ünïcödé_表"},
		{long, long},         // control: 63, kept whole
		{long + "XYZ", long}, // longer: the first 63 stay
		{strings.Repeat("é", 80), strings.Repeat("é", maxLabelValue)}, // cut on characters
	} {
		if got := WorkbookLabel(tc.in); got != tc.want {
			t.Errorf("WorkbookLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
