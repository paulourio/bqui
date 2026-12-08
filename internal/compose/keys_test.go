package compose

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The key list and ParseSettings must agree: each default passes its check
// and parses to DefaultSettings, and each key's bad value fails both.
func TestKeysMatchParseSettings(t *testing.T) {
	table := map[string]any{}

	for _, k := range Keys() {
		if k.Default == nil {
			continue
		}

		if err := k.Check(k.Default); err != nil {
			t.Errorf("%s: default %v fails its check: %v", k.Name, k.Default, err)
		}

		table[k.Name] = k.Default
	}

	got, warnings := ParseSettings(map[string]any{"compose": table})
	if len(warnings) != 0 || !reflect.DeepEqual(got, DefaultSettings()) {
		t.Errorf("defaults parse to %+v, warnings %q; want %+v", got, warnings, DefaultSettings())
	}

	bad := map[string]any{
		"agent": 7, "keep_warm": "25h", "send_schemas": "yes", "format_result": 1, "tools": "yes",
		"first_text_timeout": "0s", "silence_timeout": "31m", "total_timeout": 5, "rules": false, "path": []any{"bin"}, "agents": "x",
	}

	for _, k := range Keys() {
		v, ok := bad[k.Name]
		if !ok {
			t.Fatalf("no bad value for %s", k.Name)
		}

		if k.Check(v) == nil {
			t.Errorf("%s: check accepts %v", k.Name, v)
		}

		if _, w := ParseSettings(map[string]any{"compose": map[string]any{k.Name: v}}); !slices.ContainsFunc(w, func(s string) bool {
			return strings.Contains(s, k.Name)
		}) {
			t.Errorf("%s: ParseSettings accepts %v (warnings %q)", k.Name, v, w)
		}
	}

	// Control: a key outside the list is unknown to ParseSettings too.
	if _, w := ParseSettings(map[string]any{"compose": map[string]any{"nope": true}}); len(w) != 1 || !strings.Contains(w[0], "unknown") {
		t.Errorf("unknown key: warnings %q", w)
	}
}

func TestAgentValues(t *testing.T) {
	got := AgentValues(map[string]any{"compose": map[string]any{
		"agents": map[string]any{"mine": map[string]any{"command": []any{"/bin/mine", "acp"}}},
	}})
	if got[0] != AgentAuto || got[len(got)-1] != AgentOff || !slices.Contains(got, "kiro") || !slices.Contains(got, "mine") {
		t.Errorf("AgentValues = %q", got)
	}

	if slices.Contains(AgentValues(nil), "mine") {
		t.Error("a profile the file does not define is listed")
	}
}
