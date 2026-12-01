package app

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/bq"
)

func TestLabelValue(t *testing.T) {
	long := strings.Repeat("a", maxLabelValue-len("p-d-")) // "p-d-" + long: exactly 63

	for _, tc := range []struct{ in, want string }{
		{"my-project.analytics.v_active_users", "my-project-analytics-v_active_users"},
		{"Proj.DataSet.Orders2024", "proj-dataset-orders2024"},
		{"p.d.events$20240101", "p-d-events_20240101"},
		{"p.d.events_*", "p-d-events__"},
		{"example.com:proj.d.t", "example-com_proj-d-t"},
		{"p.d.Ünïcödé表", "p-d-ünïcödé表"},
		{"p.d.a b/c", "p-d-a_b_c"},
		{"p.d." + long, "p-d-" + long},                                         // control: 63, kept whole
		{"p.d.x" + long, "-d-x" + long},                                        // 64: the first one goes
		{"p.d." + strings.Repeat("é", 80), strings.Repeat("é", maxLabelValue)}, // cut on characters
	} {
		got := labelValue(tc.in)
		if got != tc.want {
			t.Errorf("labelValue(%q) = %q, want %q", tc.in, got, tc.want)
		}

		if n := utf8.RuneCountInString(got); n > maxLabelValue {
			t.Errorf("labelValue(%q) has %d characters", tc.in, n)
		}

		for _, r := range got {
			if r != '-' && r != '_' && !strings.ContainsRune("0123456789", r) && strings.ToLower(string(r)) != string(r) {
				t.Errorf("labelValue(%q) holds %q", tc.in, r)
			}
		}
	}
}

func TestPreviewLabels(t *testing.T) {
	ref := bq.TableRef{Project: "p", Dataset: "d", Table: "V"}

	got := PreviewLabels(map[string]string{"team": "data", LabelOp: "mine", LabelObject: "x"}, ref)
	want := map[string]string{"team": "data", LabelOp: "preview", LabelObject: "p-d-v"}

	if len(got) != len(want) {
		t.Errorf("labels %v, want %v", got, want)
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("label %s = %q, want %q (bqui's keys override the user's)", k, got[k], v)
		}
	}

	if got := PreviewLabels(nil, ref); len(got) != 2 {
		t.Errorf("no user labels: %v", got)
	}

	// A user file near the 64-label limit keeps every label: bqui adds
	// what fits, bqui-op first.
	for _, tc := range []struct {
		user      int
		op, other bool
	}{
		{maxJobLabels - 2, true, true}, // control: both fit
		{maxJobLabels - 1, true, false},
		{maxJobLabels, false, false},
	} {
		user := map[string]string{}
		for i := range tc.user {
			user["k"+strconv.Itoa(i)] = "v"
		}

		got := PreviewLabels(user, ref)
		_, op := got[LabelOp]
		_, obj := got[LabelObject]

		if op != tc.op || obj != tc.other || len(got) > max(tc.user, maxJobLabels) || len(got) < tc.user {
			t.Errorf("%d user labels: %d labels, bqui-op %v, bqui-object %v", tc.user, len(got), op, obj)
		}
	}
}
