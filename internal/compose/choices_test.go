package compose

import (
	"slices"
	"testing"
	"time"
)

func TestAgentChoices(t *testing.T) {
	s := DefaultSettings()
	s.Agents = map[string]AgentSettings{"kiro": {Model: "x"}, "local": {Command: []string{"x"}}, "alpha": {Command: []string{"y"}}}

	var got []string
	for _, c := range AgentChoices(s) {
		got = append(got, c.Value+"="+c.Title)
	}

	want := []string{"auto=Automatic", "kiro=Kiro", "agy=Antigravity", "codex=Codex", "alpha=alpha", "local=local", "off=Off"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestKeepWarmChoices(t *testing.T) {
	titles := func(cs []Choice) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Value+"="+c.Title)
		}

		return out
	}

	got := titles(KeepWarmChoices(DefaultKeepWarm))
	want := []string{"0s=Stop when the box closes", "2m=2 minutes", "10m=10 minutes", "30m=30 minutes", "1h=1 hour", "4h=4 hours"}

	if !slices.Equal(got, want) {
		t.Errorf("presets %q", got)
	}

	// A value from the file that is not a preset is listed in order.
	got = titles(KeepWarmChoices(45 * time.Second))
	if len(got) != 7 || got[1] != "45s=45s" {
		t.Errorf("custom %q", got)
	}

	// Every choice parses back to its duration.
	for _, c := range KeepWarmChoices(90 * time.Minute) {
		s, w := ParseSettings(map[string]any{"compose": map[string]any{"keep_warm": c.Value}})
		if len(w) > 0 || FormatDuration(s.KeepWarm) != c.Value {
			t.Errorf("%s: %v %q", c.Value, s.KeepWarm, w)
		}
	}
}

func TestFormatMiB(t *testing.T) {
	for b, want := range map[int64]string{0: "0 MiB", 404 << 20: "404 MiB", 404<<20 + 600<<10: "405 MiB"} {
		if got := FormatMiB(b); got != want {
			t.Errorf("FormatMiB(%d) = %q, want %q", b, got, want)
		}
	}
}
