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

func TestResolveModel(t *testing.T) {
	for _, c := range []struct {
		model, effort, want string
		ok                  bool
	}{
		{"claude-haiku-5-5", "high", "claude-haiku-5-5-high", true},
		{"claude-haiku-5-5", "low", "claude-haiku-5-5-low", true},
		{"claude-haiku-5-5", "", "claude-haiku-5-5-high", true},          // "" is high
		{"claude-haiku-5-5", "medium", "claude-haiku-5-5-low", true},     // tie: the lower
		{"claude-opus-5-5", "xhigh", "claude-opus-5-5-high", true},       // nearest
		{"gemini-4-hydrogen-low", "high", "gemini-4-hydrogen-low", true}, // a listed ID as it is
		{"gemini-pro-orchestrator-neon", "low", "gemini-pro-orchestrator-neon", true},
		{"claude-sonnet-5-5", "high", "", false},
		{"", "high", "", false},
	} {
		if got, ok := ResolveModel(agyModels, c.model, c.effort); got != c.want || ok != c.ok {
			t.Errorf("ResolveModel(%q, %q) = %q, %v; want %q, %v", c.model, c.effort, got, ok, c.want, c.ok)
		}
	}
}

func TestSettingModel(t *testing.T) {
	for id, want := range map[string]string{
		"claude-haiku-5-5-high":        "claude-haiku-5-5/high",
		"gemini-4-neon-xhigh":          "gemini-4-neon/xhigh",
		"gemini-pro-orchestrator-neon": "gemini-pro-orchestrator-neon/",
		"unlisted-high":                "unlisted-high/",
	} {
		if m, e := SettingModel(agyModels, id); m+"/"+e != want {
			t.Errorf("SettingModel(%q) = %s/%s, want %s", id, m, e, want)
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

	if got := profileModel(agyModels, agy); got != "claude-haiku-5-5-high" {
		t.Errorf("with Haiku 5.5: %q", got)
	}

	noHaiku := agyModels[:len(agyModels)-2]
	if got := profileModel(noHaiku, agy); got != "gemini-4-hydrogen-low" {
		t.Errorf("without Haiku 5.5: %q", got)
	}

	if got := profileModel(nil, agy); got != "claude-haiku-5-5" {
		t.Errorf("no list: %q", got)
	}

	set := DefaultSettings()
	set.Agents = map[string]AgentSettings{"agy": {Model: "claude-sonnet-5-5"}}

	if got := profileModel(noHaiku, profile(set, "agy")); got != "claude-sonnet-5-5" {
		t.Errorf("configured, unlisted: %q", got)
	}

	// An effort alone applies to the built-in model.
	set.Agents = map[string]AgentSettings{"agy": {Effort: "low"}}

	if got := profileModel(agyModels, profile(set, "agy")); got != "claude-haiku-5-5-low" {
		t.Errorf("effort only: %q", got)
	}
}
