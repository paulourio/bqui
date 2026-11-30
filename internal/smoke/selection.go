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
//   - "quick,compose,undo": the quick run plus the named flows.
const smokeEnv = "BQUI_SMOKE"

// Runs smokeEnv names.
const (
	runFull  = "full"
	runQuick = "quick"
)

// selectFlows returns the flows spec runs, from flows (name → slow). The
// spec starts with "quick" or "full"; the names after it must be flows.
func selectFlows(spec string, flows map[string]bool) (map[string]bool, error) {
	words := strings.Split(spec, ",")
	for i := range words {
		words[i] = strings.TrimSpace(words[i])
	}

	run := make(map[string]bool, len(flows))

	switch words[0] {
	case "", runFull:
		for name := range flows {
			run[name] = true
		}
	case runQuick:
		for name, slow := range flows {
			run[name] = !slow
		}
	default:
		return nil, fmt.Errorf("%s=%q: start with %q or %q", smokeEnv, spec, runQuick, runFull)
	}

	var unknown []string

	for _, w := range words[1:] {
		if _, ok := flows[w]; !ok {
			unknown = append(unknown, w)

			continue
		}

		run[w] = true
	}

	if len(unknown) > 0 {
		names := make([]string, 0, len(flows))
		for name := range flows {
			names = append(names, name)
		}

		slices.Sort(names)

		return nil, errors.New(smokeEnv + ": unknown flows " + strings.Join(unknown, ", ") +
			"; the flows are " + strings.Join(names, ", "))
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
