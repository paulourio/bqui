package smoke

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// smokeEnv chooses the flows of a smoke run:
//   - unset, "" or "full": every flow (make vm-smoke, before a merge);
//   - "quick": every flow not marked slow (make vm-smoke-quick);
//   - "quick,compose,undo": the quick run plus the named flows;
//   - "only,plan,undo": just the named flows (make vm-smoke-only).
//
// A named flow brings the flows it needs, and theirs, into the run.
const smokeEnv = "BQUI_SMOKE"

// Runs smokeEnv names.
const (
	runFull  = "full"
	runQuick = "quick"
	runOnly  = "only"
)

// flowInfo is what the selection reads of a step.
type flowInfo struct {
	name  string
	slow  bool
	needs []string // flows that must run before this one, earlier in the order
}

// checkNeeds reports a need that names no flow, or one that does not run
// earlier in the order, which also rules out cycles.
func checkNeeds(flows []flowInfo) error {
	pos := make(map[string]int, len(flows))
	for i, f := range flows {
		pos[f.name] = i
	}

	for i, f := range flows {
		for _, n := range f.needs {
			j, ok := pos[n]

			switch {
			case !ok:
				return fmt.Errorf("smoke: flow %q needs unknown flow %q", f.name, n)
			case j >= i:
				return fmt.Errorf("smoke: flow %q needs %q, which does not run before it (a cycle or a wrong order)", f.name, n)
			}
		}
	}

	return nil
}

// selectFlows returns the flows spec runs (name → runs), from flows in
// their run order. The spec starts with "full", "quick" or "only"; the
// names after it must be flows, and each brings in the flows it needs.
func selectFlows(spec string, flows []flowInfo) (map[string]bool, error) {
	if err := checkNeeds(flows); err != nil {
		return nil, err
	}

	words := strings.Split(spec, ",")
	for i := range words {
		words[i] = strings.TrimSpace(words[i])
	}

	byName := make(map[string]flowInfo, len(flows))
	run := make(map[string]bool, len(flows))

	for _, f := range flows {
		byName[f.name] = f

		switch words[0] {
		case "", runFull:
			run[f.name] = true
		case runQuick:
			run[f.name] = !f.slow
		case runOnly:
			run[f.name] = false
		default:
			return nil, fmt.Errorf("%s=%q: start with %q, %q or %q", smokeEnv, spec, runQuick, runOnly, runFull)
		}
	}

	var add func(name string)

	add = func(name string) {
		if run[name] {
			return
		}

		run[name] = true
		for _, n := range byName[name].needs {
			add(n)
		}
	}

	var unknown []string

	named := 0

	for _, w := range words[1:] {
		if _, ok := byName[w]; !ok {
			unknown = append(unknown, w)

			continue
		}

		named++

		add(w)
	}

	if len(unknown) > 0 {
		names := make([]string, 0, len(flows))
		for _, f := range flows {
			names = append(names, f.name)
		}

		slices.Sort(names)

		return nil, errors.New(smokeEnv + ": unknown flows " + strings.Join(unknown, ", ") +
			"; the flows are " + strings.Join(names, ", "))
	}

	if words[0] == runOnly && named == 0 {
		return nil, fmt.Errorf("%s=%q: name the flows to run after %q", smokeEnv, spec, runOnly)
	}

	return run, nil
}

// runName is how the report names the run spec chose.
func runName(spec string) string {
	if strings.TrimSpace(spec) == "" {
		return runFull
	}

	return spec
}
