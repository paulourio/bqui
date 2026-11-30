package smoke

import (
	"maps"
	"strings"
	"testing"
)

func TestSelectFlows(t *testing.T) {
	flows := map[string]bool{"explorer": false, "results": false, "compose": true, "windows": true}
	all := map[string]bool{"explorer": true, "results": true, "compose": true, "windows": true}

	for _, c := range []struct {
		spec string
		want map[string]bool
	}{
		{"", all},
		{"full", all},
		{"quick", map[string]bool{"explorer": true, "results": true, "compose": false, "windows": false}},
		{"quick,compose", map[string]bool{"explorer": true, "results": true, "compose": true, "windows": false}},
		{" quick , compose ", map[string]bool{"explorer": true, "results": true, "compose": true, "windows": false}},
	} {
		got, err := selectFlows(c.spec, flows)
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%q: %v, %v; want %v", c.spec, got, err, c.want)
		}
	}

	for _, spec := range []string{"compose", "fast", "quick,nope"} {
		if _, err := selectFlows(spec, flows); err == nil || !strings.Contains(err.Error(), "BQUI_SMOKE") {
			t.Errorf("%q: error %v", spec, err)
		}
	}

	if _, err := selectFlows("quick,nope", flows); !strings.Contains(err.Error(), "the flows are compose, explorer, results, windows") {
		t.Errorf("unknown flow: %v", err)
	}
}

func TestRunName(t *testing.T) {
	for spec, want := range map[string]string{"": "full", "  ": "full", "quick": "quick", "quick,compose": "quick,compose"} {
		if got := runName(spec); got != want {
			t.Errorf("runName(%q) = %q, want %q", spec, got, want)
		}
	}
}
