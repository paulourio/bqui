package app

import "testing"

func TestLineageEnabled(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ui       map[string]any
		on, warn bool
	}{
		{"default", nil, true, false},
		{"on", map[string]any{"lineage": map[string]any{"enabled": true}}, true, false},
		{"off", map[string]any{"lineage": map[string]any{"enabled": false}}, false, false},
		{"invalid keeps the default", map[string]any{"lineage": map[string]any{"enabled": "no"}}, true, true},
		{"unknown key", map[string]any{"lineage": map[string]any{"enable": false}}, true, true},
	} {
		on, warnings := LineageEnabled(tc.ui)
		if on != tc.on || (len(warnings) > 0) != tc.warn {
			t.Errorf("%s: on %v, warnings %q", tc.name, on, warnings)
		}
	}
}
