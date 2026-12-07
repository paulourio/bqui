package plan

import (
	"slices"
	"strings"
)

// Bounds of Calls: the distinct calls it lists per stage, and the step
// text it reads per stage (the graph shows three pills; the rest of a
// huge stage's text adds little and would cost the main thread).
const (
	MaxStageCalls    = 64
	MaxCallScanBytes = 16 << 10
)

// Calls lists the notable calls a stage makes, distinct and in step
// order, by the names the query wrote: aggregates and window functions
// (the AGGREGATE and ANALYTIC_FUNCTION steps' upper-case calls, with
// BigQuery's partial forms such as SHARD_ARRAY_AGG and SUM_OF_COUNTS
// read as ARRAY_AGG and COUNT), user-defined functions, AI and ML
// functions anywhere, and joins ("INNER JOIN"). Helpers such as if,
// equal, UNNEST and ARRAY are left out. It reads at most
// MaxCallScanBytes of the stage's step text.
func (s Stage) Calls() []string {
	var out []string

	add := func(name string) {
		if name != "" && len(out) < MaxStageCalls && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}

	budget := MaxCallScanBytes

	for _, step := range s.Steps {
		for _, sub := range step.Substeps {
			if budget <= 0 {
				return out
			}

			sub = sub[:min(len(sub), budget)]
			budget -= len(sub)

			if step.Kind == "JOIN" {
				add(joinName(sub))

				continue
			}

			for _, name := range callNames(sub) {
				if notable(step.Kind, name) {
					add(QueryName(name))
				}
			}
		}
	}

	return out
}

// callHelpers are upper-case calls that are no notable work of their own.
var callHelpers = map[string]bool{
	"IF": true, "UNNEST": true, "ARRAY": true, "STRUCT": true, "CAST": true, "SAFE_CAST": true,
	"COALESCE": true, "IFNULL": true, "NULLIF": true, "AND": true, "OR": true, "NOT": true,
}

// notable reports whether a call named name in a step of kind is worth
// a pill.
func notable(kind, name string) bool {
	up := strings.ToUpper(name)

	switch {
	case callHelpers[up]:
		return false
	case strings.HasPrefix(up, "AI.") || strings.HasPrefix(up, "ML.") || strings.HasPrefix(up, "VECTOR_SEARCH"):
		return true
	case kind == "USER_DEFINED_FUNCTION":
		return true
	case kind == "AGGREGATE" || kind == "ANALYTIC_FUNCTION":
		return name == up
	}

	return false
}

// QueryName is the name the query wrote for a call BigQuery may have
// split into partial forms.
func QueryName(name string) string {
	up := strings.ToUpper(name)

	if base, ok := partialNames[up]; ok {
		return base
	}

	switch {
	case up == "SUM_OF_COUNTS":
		return "COUNT"
	case strings.HasPrefix(up, "ROOT_"):
		return up[len("ROOT_"):]
	case strings.HasSuffix(up, "_ROOT"):
		return up[:len(up)-len("_ROOT")]
	case strings.HasSuffix(up, "_SHARD"):
		return up[:len(up)-len("_SHARD")]
	case strings.HasPrefix(up, "SHARD_"):
		return up[len("SHARD_"):]
	}

	return name
}

// callNames lists the names before "(" in sub: identifiers, dotted ones
// included (AI.GENERATE), in order.
func callNames(sub string) []string {
	var out []string

	start := -1

	for i := range len(sub) {
		c := sub[i]

		switch {
		case isIdentByte(c) || c == '.' && start >= 0:
			if start < 0 {
				start = i
			}
		case c == '(' && start >= 0:
			if name := sub[start:i]; !isDigit(name[0]) && (start == 0 || sub[start-1] != '$') {
				out = append(out, name)
			}

			start = -1
		default:
			start = -1
		}
	}

	return out
}

// joinName is a JOIN substep's join type ("INNER JOIN" from "INNER HASH
// JOIN EACH WITH ALL ON …"), "" when it names none.
func joinName(sub string) string {
	words := strings.Fields(sub)

	for i, w := range words {
		if w != "JOIN" {
			continue
		}

		for _, kind := range words[:i] {
			switch kind {
			case "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "SEMI", "ANTI":
				return kind + " JOIN"
			}
		}

		return "JOIN"
	}

	return ""
}
