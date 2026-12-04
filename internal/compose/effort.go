package compose

import (
	"cmp"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/acp"
)

// Efforts are the reasoning effort levels an agent can list for a model,
// lowest first. Antigravity lists each model once per level it supports,
// such as claude-opus-5-5-high named "Claude Opus 5.5 (High)"; Kiro lists
// no levels.
var Efforts = []string{"low", "medium", "high", "xhigh"}

// defaultEffort is the level used for a model set without an effort.
const defaultEffort = "high"

// Family is one model of the picker: a model the agent lists once, or a
// model it lists once per effort level, in Levels (lowest first).
type Family struct {
	// ID is the model's ID: the agent's own for a model without levels,
	// else the shared prefix of its levels' IDs, such as
	// "claude-opus-5-5".
	ID     string
	Name   string
	Levels []Level
}

// Level is one effort level of a Family.
type Level struct {
	// Effort is one of Efforts.
	Effort string `json:"effort"`
	// ID is the agent's model ID for this level.
	ID string `json:"id"`
	// Name is the level's own name, such as "High".
	Name string `json:"name"`
}

// splitLevel reads a model the agent lists per level: its ID ends with
// "-<effort>" and its name with " (<Effort>)".
func splitLevel(m acp.Model) (base, name, effort, levelName string, ok bool) {
	for _, e := range Efforts {
		id, found := strings.CutSuffix(m.ID, "-"+e)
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

// Families groups the models an agent lists into the picker's models, in
// the order the agent lists them. A model ID that is also another model's
// level prefix stays a model of its own.
func Families(models []acp.Model) []Family {
	var out []Family

	index := map[string]int{}

	for _, m := range models {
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

func effortRank(e string) int { return slices.Index(Efforts, e) }

// ResolveModel is the agent's model ID for a model and effort as the
// settings name them. model may be a model ID the agent lists, such as
// "gemini-4-hydrogen-low" (effort is then ignored), or a Family ID; a
// family's level is effort, or the nearest level below or above it when
// the model lacks it ("high" when effort is ""). ok is false when the
// agent lists no such model.
func ResolveModel(models []acp.Model, model, effort string) (id string, ok bool) {
	if model == "" {
		return "", false
	}

	if slices.ContainsFunc(models, func(m acp.Model) bool { return m.ID == model }) {
		return model, true
	}

	for _, f := range Families(models) {
		if f.ID == model && len(f.Levels) > 0 {
			return nearestLevel(f.Levels, cmp.Or(effort, defaultEffort)).ID, true
		}
	}

	return "", false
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

// SettingModel is what the settings store for the agent's model id: its
// Family's ID and the effort, or id and "" for a model without levels or
// one the agent does not list.
func SettingModel(models []acp.Model, id string) (model, effort string) {
	for _, f := range Families(models) {
		for _, l := range f.Levels {
			if l.ID == id {
				return f.ID, l.Effort
			}
		}
	}

	return id, ""
}

// profileModel is the model ID a session selects for p: its model and
// effort, else its fallback, else p.Model as it is, which the session
// then reports unavailable.
func profileModel(models []acp.Model, p Profile) string {
	if id, ok := ResolveModel(models, p.Model, p.Effort); ok {
		return id
	}

	if id, ok := ResolveModel(models, p.Fallback, ""); ok {
		return id
	}

	return p.Model
}
