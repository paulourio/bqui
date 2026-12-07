package smoke

import (
	"maps"
	"strings"
	"testing"
)

// testFlows is a registry in run order: chart-more needs chart (both
// slow), toggles needs inspect, which needs results.
var testFlows = []flowInfo{
	{name: "explorer"},
	{name: "results"},
	{name: "inspect", needs: []string{"results"}},
	{name: "toggles", needs: []string{"inspect"}},
	{name: "chart", slow: true},
	{name: "chart-more", slow: true, needs: []string{"chart"}},
	{name: "windows", slow: true},
}

// runSet turns names into the map selectFlows returns for testFlows.
func runSet(names ...string) map[string]bool {
	out := make(map[string]bool, len(testFlows))
	for _, f := range testFlows {
		out[f.name] = false
	}

	for _, n := range names {
		out[n] = true
	}

	return out
}

func TestSelectFlows(t *testing.T) {
	all := runSet("explorer", "results", "inspect", "toggles", "chart", "chart-more", "windows")
	quick := []string{"explorer", "results", "inspect", "toggles"}

	for _, c := range []struct {
		spec string
		want map[string]bool
	}{
		{"", all},
		{"full", all},
		{"quick", runSet(quick...)},
		{"quick,windows", runSet(append(quick, "windows")...)},
		{" quick , windows ", runSet(append(quick, "windows")...)},
		// A named flow brings what it needs, transitively.
		{"quick,chart-more", runSet(append(quick, "chart", "chart-more")...)},
		{"only,explorer", runSet("explorer")},
		{"only,toggles", runSet("results", "inspect", "toggles")},
		{"only,chart-more,explorer", runSet("explorer", "chart", "chart-more")},
		{"only,windows,windows", runSet("windows")},
	} {
		got, err := selectFlows(c.spec, testFlows)
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%q: %v, %v; want %v", c.spec, got, err, c.want)
		}
	}

	for _, spec := range []string{"compose", "fast", "quick,nope", "only", "only,", "only,nope"} {
		if _, err := selectFlows(spec, testFlows); err == nil || !strings.Contains(err.Error(), "BQUI_SMOKE") {
			t.Errorf("%q: error %v", spec, err)
		}
	}

	if _, err := selectFlows("only,nope,chart", testFlows); err == nil ||
		!strings.Contains(err.Error(), "unknown flows nope;") ||
		!strings.Contains(err.Error(), "the flows are chart, chart-more, explorer, inspect, results, toggles, windows") {
		t.Errorf("unknown flow: %v", err)
	}
}

func TestSelectFlowsBadNeeds(t *testing.T) {
	for name, flows := range map[string][]flowInfo{
		"unknown": {{name: "a", needs: []string{"zz"}}},
		"self":    {{name: "a", needs: []string{"a"}}},
		"later":   {{name: "a", needs: []string{"b"}}, {name: "b"}},
		"cycle":   {{name: "a", needs: []string{"b"}}, {name: "b", needs: []string{"a"}}},
	} {
		if _, err := selectFlows("full", flows); err == nil || !strings.Contains(err.Error(), "needs") {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

func TestRunName(t *testing.T) {
	for spec, want := range map[string]string{"": "full", "  ": "full", "quick": "quick", "quick,compose": "quick,compose", "only,plan": "only,plan"} {
		if got := runName(spec); got != want {
			t.Errorf("runName(%q) = %q, want %q", spec, got, want)
		}
	}
}
