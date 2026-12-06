package smoke

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// profileOnlyEnv names the optional comma-separated phase filter for
// Profile (make vm-profile PROFILE_ONLY=...).
const profileOnlyEnv = "BQUI_PROF_ONLY"

type profilePhaseSpec struct {
	requires    []string
	needStorage bool
}

// profilePhases returns the full set of phases Profile runs and the
// prerequisites each phase depends on.
func profilePhases() map[string]profilePhaseSpec {
	return map[string]profilePhaseSpec{
		"picker":                {},
		"idle":                  {},
		"query":                 {},
		"scroll-seq":            {requires: []string{"query"}},
		"scroll-random":         {requires: []string{"query"}},
		"autofit":               {requires: []string{"query"}},
		"copy":                  {requires: []string{"query"}},
		"json":                  {requires: []string{"query"}},
		"query-storage":         {needStorage: true},
		"scroll-seq-storage":    {requires: []string{"query-storage"}, needStorage: true},
		"scroll-random-storage": {requires: []string{"query-storage"}, needStorage: true},
		"autofit-storage":       {requires: []string{"query-storage"}, needStorage: true},
		"copy-storage":          {requires: []string{"query-storage"}, needStorage: true},
		"json-storage":          {requires: []string{"query-storage"}, needStorage: true},
		"select-scroll":         {requires: []string{"query"}},
		"explorer":              {},
		"explorer-filter":       {},
		"job-details":           {},
		"history-sql":           {},
		"history-select":        {},
		"editor":                {},
		"editor-typical":        {},
		"lineage":               {},
		"editor-burst":          {},
		"editor-corpus":         {},
		"window-1":              {},
		"window-2":              {},
		"window-2-closed":       {requires: []string{"window-2"}},
		"doc-switch":            {},
		"wasm-stress":           {},
		"compose":               {},
		"settings-open":         {},
		"settings-closed":       {requires: []string{"settings-open"}},
		"churn":                 {},
		"idle-after":            {},
	}
}

// selectProfilePhases parses BQUI_PROF_ONLY, rejecting unknown phase names,
// storage phases when FakeStorage is absent, and phases whose prerequisites
// were omitted. An empty spec selects every phase available for hasStorage.
func selectProfilePhases(spec string, hasStorage bool) (map[string]bool, error) {
	known := profilePhases()
	if strings.TrimSpace(spec) == "" {
		all := make(map[string]bool, len(known))
		for name, p := range known {
			if !p.needStorage || hasStorage {
				all[name] = true
			}
		}

		return all, nil
	}

	words := strings.Split(spec, ",")
	selected := make(map[string]bool, len(words))

	var unknown []string

	for _, raw := range words {
		name := strings.TrimSpace(raw)
		if _, ok := known[name]; !ok {
			unknown = append(unknown, name)

			continue
		}

		selected[name] = true
	}

	if len(unknown) > 0 {
		names := slices.Sorted(maps.Keys(known))

		return nil, errors.New(profileOnlyEnv + ": unknown phases " + strings.Join(unknown, ", ") +
			"; the phases are " + strings.Join(names, ", "))
	}

	if err := checkProfilePrereqs(selected, known, hasStorage); err != nil {
		return nil, err
	}

	return selected, nil
}

func checkProfilePrereqs(selected map[string]bool, known map[string]profilePhaseSpec, hasStorage bool) error {
	var missing []string

	for _, name := range slices.Sorted(maps.Keys(selected)) {
		p := known[name]
		if p.needStorage && !hasStorage {
			missing = append(missing, fmt.Sprintf("%q requires FakeStorage", name))

			continue
		}

		for _, req := range p.requires {
			if !selected[req] {
				missing = append(missing, fmt.Sprintf("%q requires %q", name, req))
			}
		}
	}

	if len(missing) > 0 {
		return errors.New(profileOnlyEnv + ": missing prerequisites: " + strings.Join(missing, "; "))
	}

	return nil
}
