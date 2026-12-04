package smoke

import (
	"maps"
	"strings"
	"testing"
)

func TestSelectProfilePhases(t *testing.T) {
	got, err := selectProfilePhases("", true)
	if err != nil || len(got) != len(profilePhases()) || !got["query-storage"] || !got["settings-closed"] {
		t.Fatalf("empty spec (storage) = (%d phases, %v), want all %d phases", len(got), err, len(profilePhases()))
	}

	got, err = selectProfilePhases("   ", false)
	if err != nil || got["query-storage"] || !got["query"] || !got["idle-after"] {
		t.Fatalf("blank spec (no storage) = (%v, %v), want non-storage phases only", got, err)
	}

	for _, c := range []struct {
		spec       string
		hasStorage bool
		want       map[string]bool
	}{
		{
			spec:       "job-details,history-sql,history-select",
			hasStorage: false,
			want:       map[string]bool{"job-details": true, "history-sql": true, "history-select": true},
		},
		{
			spec:       " query , scroll-seq , json ",
			hasStorage: false,
			want:       map[string]bool{"query": true, "scroll-seq": true, "json": true},
		},
		{
			spec:       "query-storage,scroll-random-storage,json-storage",
			hasStorage: true,
			want:       map[string]bool{"query-storage": true, "scroll-random-storage": true, "json-storage": true},
		},
		{
			spec:       "settings-open,settings-closed",
			hasStorage: false,
			want:       map[string]bool{"settings-open": true, "settings-closed": true},
		},
		{
			spec:       "window-2,window-2-closed",
			hasStorage: false,
			want:       map[string]bool{"window-2": true, "window-2-closed": true},
		},
	} {
		got, err := selectProfilePhases(c.spec, c.hasStorage)
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("selectProfilePhases(%q, %v) = (%v, %v), want (%v, nil)", c.spec, c.hasStorage, got, err, c.want)
		}
	}
}

func TestSelectProfilePhasesErrors(t *testing.T) {
	for _, c := range []struct {
		spec       string
		hasStorage bool
		wantSubstr string
	}{
		{"nope", true, "unknown phases nope"},
		{"query,typo", true, "unknown phases typo"},
		{"query,", true, "unknown phases"},
		{"settings-closed", true, `"settings-closed" requires "settings-open"`},
		{"scroll-seq", true, `"scroll-seq" requires "query"`},
		{"json", true, `"json" requires "query"`},
		{"scroll-random-storage", true, `"scroll-random-storage" requires "query-storage"`},
		{"json-storage", true, `"json-storage" requires "query-storage"`},
		{"window-2-closed", true, `"window-2-closed" requires "window-2"`},
		{"query-storage", false, `"query-storage" requires FakeStorage`},
	} {
		_, err := selectProfilePhases(c.spec, c.hasStorage)
		if err == nil || !strings.Contains(err.Error(), profileOnlyEnv) || !strings.Contains(err.Error(), c.wantSubstr) {
			t.Errorf("selectProfilePhases(%q, %v) err = %v, want substring %q", c.spec, c.hasStorage, err, c.wantSubstr)
		}
	}
}
