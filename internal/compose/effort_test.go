package compose

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/acp"
)

// agyModels is part of what Antigravity 1.5.23 listed in session/new on
// 2026-12-04, plus the Haiku levels the corporate account lists.
var agyModels = []acp.Model{
	{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
	{ID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
	{ID: "gemini-4-neon-medium", Name: "Gemini 4 Neon (Medium)"},
	{ID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
	{ID: "gemini-4-hydrogen-low", Name: "Gemini 4 Hydrogen (Low)"},
	{ID: "gemini-pro-orchestrator-neon", Name: "Orchestrator (Neon)"},
	{ID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)"},
	{ID: "claude-opus-5-5-medium", Name: "Claude Opus 5.5 (Medium)"},
	{ID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)"},
	{ID: "claude-haiku-5-5-low", Name: "Claude Haiku 5.5 (Low)"},
	{ID: "claude-haiku-5-5-high", Name: "Claude Haiku 5.5 (High)"},
}

func familyText(fs []Family) string {
	parts := make([]string, 0, len(fs))

	for _, f := range fs {
		var b strings.Builder

		b.WriteString(f.ID + "=" + f.Name)

		for _, l := range f.Levels {
			fmt.Fprintf(&b, " %s:%s:%s", l.Effort, l.ID, l.Name)
		}

		parts = append(parts, b.String())
	}

	return strings.Join(parts, "\n")
}

func TestFamilies(t *testing.T) {
	want := strings.Join([]string{
		"gemini-4-neon=Gemini 4 Neon low:gemini-4-neon-low:Low medium:gemini-4-neon-medium:Medium" +
			" high:gemini-4-neon-high:High xhigh:gemini-4-neon-xhigh:XHigh",
		"gemini-4-hydrogen=Gemini 4 Hydrogen low:gemini-4-hydrogen-low:Low",
		"gemini-pro-orchestrator-neon=Orchestrator (Neon)",
		"claude-opus-5-5=Claude Opus 5.5 low:claude-opus-5-5-low:Low medium:claude-opus-5-5-medium:Medium" +
			" high:claude-opus-5-5-high:High",
		"claude-haiku-5-5=Claude Haiku 5.5 low:claude-haiku-5-5-low:Low high:claude-haiku-5-5-high:High",
	}, "\n")

	if got := familyText(Families(agyModels)); got != want {
		t.Errorf("Families:\n%s\nwant:\n%s", got, want)
	}

	// Kiro's IDs and names carry no level; an ID ending in a level word
	// whose name does not say it stays a model of its own.
	other := []acp.Model{
		{ID: "claude-haiku-4.5", Name: "claude-haiku-4.5"},
		{ID: "auto"},
		{ID: "think-high", Name: "Think"},
		{ID: "x-low", Name: "X (Medium)"},
	}
	if got := familyText(Families(other)); got != "claude-haiku-4.5=claude-haiku-4.5\nauto=auto\nthink-high=Think\nx-low=X (Medium)" {
		t.Errorf("Families(other):\n%s", got)
	}
}

// kiroModels is what Kiro 3.8.2 lists in its model option, with think-5
// standing in for a model whose choice carries effort levels in
// _meta.kiro (none on the Linux host's account had them on 2026-12-04).
var kiroModels = []acp.Model{
	{ID: "auto", Name: "auto"},
	{ID: "claude-haiku-4.5", Name: "claude-haiku-4.5"},
	{ID: "think-5", Name: "think-5", Efforts: []string{"low", "medium", "high", "max"}, DefaultEffort: "medium"},
}

func TestFamiliesKiro(t *testing.T) {
	want := "auto=auto\nclaude-haiku-4.5=claude-haiku-4.5\n" +
		"think-5=think-5 low:think-5:Low medium:think-5:Medium high:think-5:High max:think-5:Max"
	if got := familyText(Families(kiroModels)); got != want {
		t.Errorf("Families:\n%s\nwant:\n%s", got, want)
	}
}

func TestResolveModel(t *testing.T) {
	for _, c := range []struct {
		models              []acp.Model
		model, effort, want string // want is "model" or "model@effort"
		ok                  bool
	}{
		{agyModels, "claude-haiku-5-5", "high", "claude-haiku-5-5-high", true},
		{agyModels, "claude-haiku-5-5", "low", "claude-haiku-5-5-low", true},
		{agyModels, "claude-haiku-5-5", "", "claude-haiku-5-5-high", true},          // "" is high
		{agyModels, "claude-haiku-5-5", "medium", "claude-haiku-5-5-low", true},     // tie: the lower
		{agyModels, "claude-opus-5-5", "xhigh", "claude-opus-5-5-high", true},       // nearest
		{agyModels, "gemini-4-hydrogen-low", "high", "gemini-4-hydrogen-low", true}, // a listed ID as it is
		{agyModels, "gemini-pro-orchestrator-neon", "low", "gemini-pro-orchestrator-neon", true},
		{agyModels, "claude-sonnet-5-5", "high", "", false},
		{agyModels, "", "high", "", false},
		// Kiro: the level goes with the model's own ID.
		{kiroModels, "think-5", "high", "think-5@high", true},
		{kiroModels, "think-5", "", "think-5@medium", true},    // the model's default
		{kiroModels, "think-5", "xhigh", "think-5@high", true}, // nearest
		{kiroModels, "claude-haiku-4.5", "high", "claude-haiku-4.5", true},
		{kiroModels, "claude-haiku-5.5", "high", "", false},
	} {
		got, ok := ResolveModel(c.models, c.model, c.effort)
		if s := pickText(got); s != c.want || ok != c.ok {
			t.Errorf("ResolveModel(%q, %q) = %q, %v; want %q, %v", c.model, c.effort, s, ok, c.want, c.ok)
		}
	}
}

func pickText(p Pick) string {
	if p.Effort == "" {
		return p.Model
	}

	return p.Model + "@" + p.Effort
}

func TestSettingModel(t *testing.T) {
	for _, c := range []struct {
		models []acp.Model
		pick   Pick
		want   string
	}{
		{agyModels, Pick{Model: "claude-haiku-5-5-high"}, "claude-haiku-5-5/high"},
		{agyModels, Pick{Model: "gemini-4-neon-xhigh", Effort: "xhigh"}, "gemini-4-neon/xhigh"},
		{agyModels, Pick{Model: "gemini-pro-orchestrator-neon"}, "gemini-pro-orchestrator-neon/"},
		{agyModels, Pick{Model: "unlisted-high"}, "unlisted-high/"},
		{kiroModels, Pick{Model: "think-5", Effort: "max"}, "think-5/max"},
		{kiroModels, Pick{Model: "claude-haiku-4.5", Effort: "high"}, "claude-haiku-4.5/"},
	} {
		if m, e := SettingModel(c.models, c.pick); m+"/"+e != c.want {
			t.Errorf("SettingModel(%+v) = %s/%s, want %s", c.pick, m, e, c.want)
		}
	}
}

func TestPickName(t *testing.T) {
	for p, want := range map[Pick]string{
		{Model: "think-5", Effort: "xhigh"}: "think-5 (XHigh)",
		{Model: "claude-haiku-4.5"}:         "claude-haiku-4.5",
		{Model: "gone"}:                     "gone",
	} {
		if got := pickName(kiroModels, p); got != want {
			t.Errorf("pickName(%+v) = %q, want %q", p, got, want)
		}
	}
}

// TestProfileModel covers Antigravity's built-in default: Claude Haiku
// 5.5 High where the account lists it, else Gemini 4 Hydrogen Low with
// no warning; a model the settings name has no fallback.
func TestProfileModel(t *testing.T) {
	agy := profile(DefaultSettings(), "agy")
	if agy.Model != "claude-haiku-5-5" || agy.Effort != "high" {
		t.Fatalf("agy default %+v", agy)
	}

	if got := profileModel(agyModels, agy); got.Model != "claude-haiku-5-5-high" {
		t.Errorf("with Haiku 5.5: %+v", got)
	}

	noHaiku := agyModels[:len(agyModels)-2]
	if got := profileModel(noHaiku, agy); got.Model != "gemini-4-hydrogen-low" {
		t.Errorf("without Haiku 5.5: %+v", got)
	}

	if got := profileModel(nil, agy); got.Model != "claude-haiku-5-5" {
		t.Errorf("no list: %+v", got)
	}

	set := DefaultSettings()
	set.Agents = map[string]AgentSettings{"agy": {Model: "claude-sonnet-5-5"}}

	if got := profileModel(noHaiku, profile(set, "agy")); got.Model != "claude-sonnet-5-5" {
		t.Errorf("configured, unlisted: %+v", got)
	}

	// An effort alone applies to the built-in model.
	set.Agents = map[string]AgentSettings{"agy": {Effort: "low"}}

	if got := profileModel(agyModels, profile(set, "agy")); got.Model != "claude-haiku-5-5-low" {
		t.Errorf("effort only: %+v", got)
	}
}
