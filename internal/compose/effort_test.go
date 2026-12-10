package compose

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/acp"
)

// agyModels is part of what Antigravity 1.5.23 listed in session/new on
// 2026-12-04 (Claude Sonnet 5.5 without its Medium level).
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
	{ID: "claude-sonnet-5-5-low", Name: "Claude Sonnet 5.5 (Low)"},
	{ID: "claude-sonnet-5-5-high", Name: "Claude Sonnet 5.5 (High)"},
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
		"claude-sonnet-5-5=Claude Sonnet 5.5 low:claude-sonnet-5-5-low:Low high:claude-sonnet-5-5-high:High",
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

// codexModels is the shape codex-acp 2.13 gives session/new's models
// (createModelState): each model once per level as model[effort], named
// with the level in lower case. The model names are invented.
var codexModels = []acp.Model{
	{ID: "gpt-9-mini[minimal]", Name: "9 Mini (minimal)"},
	{ID: "gpt-9-mini[low]", Name: "9 Mini (low)"},
	{ID: "gpt-9-mini[high]", Name: "9 Mini (high)"},
	{ID: "gpt-9[none]", Name: "9 (none)"},
	{ID: "gpt-9[xhigh]", Name: "9 (xhigh)"},
	{ID: "gpt-9[ultra]", Name: "9 (ultra)"},
	{ID: "local[odd]", Name: "local (odd)"}, // a level bqui does not know
}

func TestFamiliesCodex(t *testing.T) {
	want := strings.Join([]string{
		"gpt-9-mini=9 Mini minimal:gpt-9-mini[minimal]:minimal low:gpt-9-mini[low]:low high:gpt-9-mini[high]:high",
		"gpt-9=9 none:gpt-9[none]:none xhigh:gpt-9[xhigh]:xhigh ultra:gpt-9[ultra]:ultra",
		"local[odd]=local (odd)",
	}, "\n")

	if got := familyText(Families(codexModels)); got != want {
		t.Errorf("Families:\n%s\nwant:\n%s", got, want)
	}

	for _, c := range []struct{ model, effort, want string }{
		{"gpt-9-mini", "low", "gpt-9-mini[low]"},
		{"gpt-9-mini", "none", "gpt-9-mini[minimal]"}, // nearest
		{"gpt-9-mini", "", "gpt-9-mini[high]"},
		{"gpt-9", "medium", "gpt-9[xhigh]"}, // xhigh is two levels away, none three, ultra four
		{"gpt-9", "ultra", "gpt-9[ultra]"},
		{"gpt-9-mini[low]", "high", "gpt-9-mini[low]"}, // a listed ID as it is
	} {
		if got, ok := ResolveModel(codexModels, c.model, c.effort); !ok || pickText(got) != c.want {
			t.Errorf("ResolveModel(%q, %q) = %q, %v; want %q", c.model, c.effort, pickText(got), ok, c.want)
		}
	}

	if m, e := SettingModel(codexModels, Pick{Model: "gpt-9-mini[minimal]"}); m != "gpt-9-mini" || e != "minimal" {
		t.Errorf("SettingModel = %q, %q", m, e)
	}
}

func TestResolveModel(t *testing.T) {
	for _, c := range []struct {
		models              []acp.Model
		model, effort, want string // want is "model" or "model@effort"
		ok                  bool
	}{
		{agyModels, "claude-sonnet-5-5", "high", "claude-sonnet-5-5-high", true},
		{agyModels, "claude-sonnet-5-5", "low", "claude-sonnet-5-5-low", true},
		{agyModels, "claude-sonnet-5-5", "", "claude-sonnet-5-5-high", true},        // "" is high
		{agyModels, "claude-sonnet-5-5", "medium", "claude-sonnet-5-5-low", true},   // tie: the lower
		{agyModels, "claude-opus-5-5", "xhigh", "claude-opus-5-5-high", true},       // nearest
		{agyModels, "gemini-4-hydrogen-low", "high", "gemini-4-hydrogen-low", true}, // a listed ID as it is
		{agyModels, "gemini-pro-orchestrator-neon", "low", "gemini-pro-orchestrator-neon", true},
		{agyModels, "claude-haiku-5-5", "high", "", false},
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
		{agyModels, Pick{Model: "claude-sonnet-5-5-high"}, "claude-sonnet-5-5/high"},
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

// TestProfileModel covers the built-in defaults: Kiro starts on Claude
// Haiku 5.5 High where the account lists it, else on Claude Haiku 4.5
// with no warning, and Antigravity on Gemini 4 Hydrogen Low. A model the
// settings name has no fallback.
func TestProfileModel(t *testing.T) {
	kiro := profile(DefaultSettings(), "kiro")
	if kiro.Model != "claude-haiku-5.5" || kiro.Effort != "high" || kiro.Fallback != "claude-haiku-4.5" {
		t.Fatalf("kiro default %+v", kiro)
	}

	withHaiku := append(slices.Clone(kiroModels), acp.Model{
		ID: "claude-haiku-5.5", Name: "claude-haiku-5.5", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "low",
	})
	if got := profileModel(withHaiku, kiro); got != (Pick{Model: "claude-haiku-5.5", Effort: "high"}) {
		t.Errorf("with Haiku 5.5: %+v", got)
	}

	if got := profileModel(kiroModels, kiro); got != (Pick{Model: "claude-haiku-4.5"}) {
		t.Errorf("without Haiku 5.5: %+v", got)
	}

	if got := profileModel(nil, kiro); got != (Pick{Model: "claude-haiku-5.5"}) {
		t.Errorf("no list: %+v", got)
	}

	if got := profileModel(agyModels, profile(DefaultSettings(), "agy")); got != (Pick{Model: "gemini-4-hydrogen-low"}) {
		t.Errorf("agy default: %+v", got)
	}

	set := DefaultSettings()
	set.Agents = map[string]AgentSettings{"kiro": {Model: "claude-sonnet-4.5"}}

	if got := profileModel(kiroModels, profile(set, "kiro")); got != (Pick{Model: "claude-sonnet-4.5"}) {
		t.Errorf("configured, unlisted: %+v", got)
	}

	// An effort alone applies to the built-in model.
	set.Agents = map[string]AgentSettings{"kiro": {Effort: "medium"}}

	if got := profileModel(withHaiku, profile(set, "kiro")); got != (Pick{Model: "claude-haiku-5.5", Effort: "medium"}) {
		t.Errorf("effort only: %+v", got)
	}
	// Codex starts on GPT-6 Luna at its highest level, else on GPT-5.6
	// Luna at its highest, else on the agent's own default.
	codex := profile(DefaultSettings(), "codex")
	luna := []acp.Model{
		{ID: "gpt-6-sol[low]", Name: "6 Sol (low)"},
		{ID: "gpt-6-sol[ultra]", Name: "6 Sol (ultra)"},
		{ID: "gpt-6-luna[low]", Name: "6 Luna (low)"},
		{ID: "gpt-6-luna[max]", Name: "6 Luna (max)"},
		{ID: "gpt-5.6-luna[low]", Name: "5.6 Luna (low)"},
		{ID: "gpt-5.6-luna[max]", Name: "5.6 Luna (max)"},
	}

	for _, c := range []struct {
		name   string
		models []acp.Model
		want   Pick
	}{
		{"GPT-6 Luna", luna, Pick{Model: "gpt-6-luna[max]"}},
		{"GPT-5.6 Luna", slices.Delete(slices.Clone(luna), 2, 4), Pick{Model: "gpt-5.6-luna[max]"}},
		{"neither", luna[:2], Pick{Model: "gpt-6-luna"}},
	} {
		if got := profileModel(c.models, codex); got != c.want {
			t.Errorf("codex, %s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestGhostLevel checks the level ghost text takes from a model's levels:
// low, else the nearest below it, else the lowest, whatever their order.
func TestGhostLevel(t *testing.T) {
	levels := func(efforts ...string) []Level {
		out := make([]Level, 0, len(efforts))
		for _, e := range efforts {
			out = append(out, Level{Effort: e, ID: "m-" + e})
		}

		return out
	}

	for _, c := range []struct {
		name   string
		levels []Level
		want   string
	}{
		{"has low", levels("low", "medium", "high"), "low"},
		{"low last", levels("max", "high", "low", "minimal"), "low"},
		{"minimal and high", levels("minimal", "high"), "minimal"},
		{"none and medium", levels("none", "medium"), "none"},
		{"none and minimal", levels("none", "minimal", "max"), "minimal"},
		{"only above low", levels("xhigh", "high", "max"), "high"},
		{"one level", levels("max"), "max"},
		{"unknown and high", levels("turbo", "high"), "high"},
		{"unknown and minimal", levels("turbo", "minimal"), "minimal"},
		{"only unknown", levels("turbo", "eco"), "turbo"},
		{"no levels", nil, ""},
	} {
		got, ok := ghostLevel(c.levels)
		if got.Effort != c.want || ok != (c.want != "") {
			t.Errorf("%s: %q, %v; want %q", c.name, got.Effort, ok, c.want)
		}
	}
}

// TestGhostPick checks ghost text's pick for each way agents list levels:
// the model stays and only the level drops to low or the nearest below.
func TestGhostPick(t *testing.T) {
	codex := []acp.Model{
		{ID: "gpt-6-luna[minimal]", Name: "6 Luna (minimal)"},
		{ID: "gpt-6-luna[high]", Name: "6 Luna (high)"},
		{ID: "gpt-6-luna[max]", Name: "6 Luna (max)"},
		{ID: "gpt-9-mini[low]", Name: "9 Mini (low)"},
	}
	kiro := []acp.Model{
		{ID: "auto", Name: "Auto"},
		{ID: "think-1", Name: "Think 1", Efforts: []string{"medium", "high"}},
		{ID: "claude-haiku-5.5", Name: "Haiku", Efforts: []string{"low", "medium", "high"}},
	}

	for _, c := range []struct {
		name   string
		models []acp.Model
		p      Pick
		want   string
	}{
		{"agy high to low", agyModels, Pick{Model: "claude-opus-5-5-high"}, "claude-opus-5-5-low"},
		{"agy low stays", agyModels, Pick{Model: "gemini-4-hydrogen-low"}, "gemini-4-hydrogen-low"},
		{"agy no levels", agyModels, Pick{Model: "gemini-pro-orchestrator-neon"}, "gemini-pro-orchestrator-neon"},
		{"codex max to minimal", codex, Pick{Model: "gpt-6-luna[max]"}, "gpt-6-luna[minimal]"},
		{"kiro high to low", kiro, Pick{Model: "claude-haiku-5.5", Effort: "high"}, "claude-haiku-5.5@low"},
		{"kiro default level", kiro, Pick{Model: "claude-haiku-5.5"}, "claude-haiku-5.5@low"},
		{"kiro lowest is medium", kiro, Pick{Model: "think-1", Effort: "high"}, "think-1@medium"},
		{"kiro no levels", kiro, Pick{Model: "auto"}, "auto"},
		{"unlisted", kiro, Pick{Model: "gone-1", Effort: "high"}, "gone-1@high"},
	} {
		if got := pickText(ghostPick(c.models, c.p)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
