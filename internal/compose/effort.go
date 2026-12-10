package compose

import (
	"cmp"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/acp"
)

// Efforts are the reasoning effort levels an agent can offer for a model,
// lowest first; bqui-compose.js keeps a copy (TestPageEfforts).
// Antigravity lists each model once per level it supports, such as
// claude-opus-5-5-high named "Claude Opus 5.5 (High)", and Codex does too,
// such as gpt-9-mini[low] named "9 Mini (low)". Kiro lists each
// model once, with its levels (acp.Model.Efforts), and takes the level
// through its effort option. Only Codex offers none, minimal and ultra.
var Efforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}

// defaultEffort is the level used for a model set without an effort when
// the agent names no default of its own.
const defaultEffort = "high"

// Pick is a model as a session selects it: the agent's model ID and, for
// a model with an effort option (acp.Model.Efforts), its level. Effort is
// "" for any other model.
type Pick struct {
	Model, Effort string
}

// Family is one model of the picker: a model without levels, or a model
// with Levels (lowest first), listed once per level (Antigravity) or once
// with its levels (Kiro).
type Family struct {
	// ID is the model's ID: the agent's own, or for Antigravity's levels
	// the shared prefix of their IDs, such as "claude-opus-5-5".
	ID     string
	Name   string
	Levels []Level
}

// Level is one effort level of a Family.
type Level struct {
	// Effort is the level, one of Efforts.
	Effort string `json:"effort"`
	// ID is the agent's model ID for this level: its own for Antigravity,
	// the Family's for Kiro.
	ID string `json:"id"`
	// Name is the level's own name, such as "High".
	Name string `json:"name"`
}

// pick is the level as a session selects it, before normalize.
func (l Level) pick() Pick { return Pick{Model: l.ID, Effort: l.Effort} }

// splitLevel reads a model the agent lists per level: its ID ends with
// "-<effort>" (Antigravity) or "[<effort>]" (Codex) and its name with
// " (<Effort>)".
func splitLevel(m acp.Model) (base, name, effort, levelName string, ok bool) {
	for _, e := range Efforts {
		id, found := strings.CutSuffix(m.ID, "-"+e)
		if !found {
			id, found = strings.CutSuffix(m.ID, "["+e+"]")
		}

		if !found || id == "" {
			continue
		}

		open := strings.LastIndex(m.Name, " (")
		if open < 0 || !strings.HasSuffix(m.Name, ")") {
			return "", "", "", "", false
		}

		levelName = m.Name[open+2 : len(m.Name)-1]
		if !strings.EqualFold(levelName, e) {
			return "", "", "", "", false
		}

		return id, m.Name[:open], e, levelName, true
	}

	return "", "", "", "", false
}

// effortName is a level's name in the pickers, such as "High" or "XHigh".
func effortName(e string) string {
	if e == "xhigh" {
		return "XHigh"
	}

	if e == "" {
		return ""
	}

	return strings.ToUpper(e[:1]) + e[1:]
}

// Families groups the models an agent lists into the picker's models, in
// the order the agent lists them. A model ID that is also another model's
// level prefix stays a model of its own.
func Families(models []acp.Model) []Family {
	var out []Family

	index := map[string]int{}

	for _, m := range models {
		if len(m.Efforts) > 0 {
			f := Family{ID: m.ID, Name: cmp.Or(m.Name, m.ID)}
			for _, e := range m.Efforts {
				f.Levels = append(f.Levels, Level{Effort: e, ID: m.ID, Name: effortName(e)})
			}

			out = append(out, f)

			continue
		}

		base, name, effort, levelName, ok := splitLevel(m)
		if !ok {
			out = append(out, Family{ID: m.ID, Name: cmp.Or(m.Name, m.ID)})

			continue
		}

		i, seen := index[base]
		if !seen {
			i = len(out)
			index[base] = i
			out = append(out, Family{ID: base, Name: name})
		}

		out[i].Levels = append(out[i].Levels, Level{Effort: effort, ID: m.ID, Name: levelName})
	}

	for i := range out {
		slices.SortStableFunc(out[i].Levels, func(a, b Level) int {
			return effortRank(a.Effort) - effortRank(b.Effort)
		})
	}

	return out
}

// effortRank orders levels; a level bqui does not know sorts last.
func effortRank(e string) int {
	if i := slices.Index(Efforts, e); i >= 0 {
		return i
	}

	return len(Efforts)
}

// listed is the model id the agent lists, or false.
func listed(models []acp.Model, id string) (acp.Model, bool) {
	if i := slices.IndexFunc(models, func(m acp.Model) bool { return m.ID == id }); i >= 0 {
		return models[i], true
	}

	return acp.Model{}, false
}

// ResolveModel is the pick for a model and effort as the settings name
// them. model may be a model ID the agent lists, such as
// "gemini-4-hydrogen-low" or Kiro's "claude-haiku-4.5", or the ID of
// Antigravity's levels, such as "claude-opus-5-5". The level is effort,
// or the nearest level below or above it when the model lacks it; with
// no effort, the model's own default, else "high". A model without
// levels ignores effort. ok is false when the agent lists no such model.
func ResolveModel(models []acp.Model, model, effort string) (p Pick, ok bool) {
	if model == "" {
		return Pick{}, false
	}

	// A listed model without an effort option, Antigravity's levels
	// included, is used as written.
	m, ok := listed(models, model)
	if ok && len(m.Efforts) == 0 {
		return Pick{Model: model}, true
	}

	for _, f := range Families(models) {
		if f.ID == model && len(f.Levels) > 0 {
			return normalize(models, nearestLevel(f.Levels, cmp.Or(effort, m.DefaultEffort, defaultEffort)).pick()), true
		}
	}

	return Pick{}, false
}

// normalize drops the effort of a pick whose model takes no effort
// option: Antigravity's levels are model IDs of their own.
func normalize(models []acp.Model, p Pick) Pick {
	if m, ok := listed(models, p.Model); !ok || len(m.Efforts) == 0 {
		p.Effort = ""
	}

	return p
}

// nearestLevel is the level of effort, else the closest one, preferring
// the lower of two equally close.
func nearestLevel(levels []Level, effort string) Level {
	want := effortRank(effort)
	best := levels[0]

	for _, l := range levels[1:] {
		if abs(effortRank(l.Effort)-want) < abs(effortRank(best.Effort)-want) {
			best = l
		}
	}

	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}

	return n
}

// SettingModel is what the settings store for a pick: the Family's ID
// and the level's effort, or the model and "" for a model without levels
// or one the agent does not list.
func SettingModel(models []acp.Model, p Pick) (model, effort string) {
	p = normalize(models, p)

	for _, f := range Families(models) {
		for _, l := range f.Levels {
			if l.ID == p.Model && (p.Effort == "" || l.Effort == p.Effort) {
				return f.ID, l.Effort
			}
		}
	}

	return p.Model, ""
}

// pickName names a pick as the agent does, with the level, such as
// "Claude Opus 5.5 (High)" or "claude-haiku-5.5 (High)".
func pickName(models []acp.Model, p Pick) string {
	name := modelName(models, p.Model)
	if p.Effort != "" {
		name += " (" + effortName(p.Effort) + ")"
	}

	return name
}

// is reports whether pick p is level l.
func (l Level) is(p Pick) bool {
	return l.ID == p.Model && (p.Effort == "" || l.Effort == p.Effort)
}

// profileModel is the pick a session selects for p: its model and
// effort, else its fallback at that effort, else p.Model as it is, which
// the session then reports unavailable.
func profileModel(models []acp.Model, p Profile) Pick {
	if pk, ok := ResolveModel(models, p.Model, p.Effort); ok {
		return pk
	}

	if pk, ok := ResolveModel(models, p.Fallback, p.Effort); ok {
		return pk
	}

	return Pick{Model: p.Model}
}

// GhostEffort is the effort level ghost text asks for, whatever the
// Compose effort is (docs/ghost-text.md, Effort): a suggestion is stale
// after a few seconds.
const GhostEffort = "low"

// ghostLevel is the level ghost text uses from levels: GhostEffort, else
// the nearest level below it, else the lowest level. A level bqui does
// not know ranks above every known one. ok is false without levels.
func ghostLevel(levels []Level) (l Level, ok bool) {
	if len(levels) == 0 {
		return Level{}, false
	}

	want := effortRank(GhostEffort)
	below, lowest := -1, 0

	for i, lv := range levels {
		r := effortRank(lv.Effort)
		if r <= want && (below < 0 || r > effortRank(levels[below].Effort)) {
			below = i
		}

		if r < effortRank(levels[lowest].Effort) {
			lowest = i
		}
	}

	if below >= 0 {
		return levels[below], true
	}

	return levels[lowest], true
}

// ghostPick is p at ghost text's level: the same model, at the level
// ghostLevel picks from the model's levels. A model without levels, or
// one the agent does not list, stays p.
func ghostPick(models []acp.Model, p Pick) Pick {
	for _, f := range Families(models) {
		if !slices.ContainsFunc(f.Levels, func(l Level) bool { return l.is(p) }) {
			continue
		}

		if l, ok := ghostLevel(f.Levels); ok {
			return normalize(models, l.pick())
		}
	}

	return p
}
