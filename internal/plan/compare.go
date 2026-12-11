package plan

import (
	"slices"
	"strings"
)

// Comparison is one comparison call in a substep: equal($1, 20123).
type Comparison struct {
	Name string // as written: "greater_equal"
	Args []Arg
}

// Arg is one call argument, trimmed of blanks, and its byte offset in
// the substep.
type Arg struct {
	Text string
	Off  int
}

// MaxComparisons bounds the calls Comparisons returns per substep.
const MaxComparisons = 256

// comparisonNames are the calls Comparisons finds, lower case.
var comparisonNames = map[string]bool{
	"equal": true, "not_equal": true, "less": true, "less_equal": true, "less_or_equal": true,
	"greater": true, "greater_equal": true, "greater_or_equal": true, "between": true, "in": true,
}

// Comparisons finds the comparison calls of substep, nested ones
// included, outside quoted text, in order of their names: equal,
// not_equal, less, less_equal, less_or_equal, greater, greater_equal,
// greater_or_equal, between, in (case-insensitive). A name glued to an
// identifier, "$" or "." is not a call; a call whose parenthesis never
// closes is skipped. At most MaxComparisons.
func Comparisons(substep string) []Comparison {
	var out []Comparison

	// The pairs come in order of their "(", which follows the name.
	for _, pr := range parenPairs(substep) {
		if len(out) == MaxComparisons {
			break
		}

		if name, ok := comparisonName(substep, pr[0]); ok {
			out = append(out, Comparison{Name: name, Args: splitArgs(substep, pr[0]+1, pr[1])})
		}
	}

	return out
}

// parenPairs pairs each "(" outside quotes with its ")", in order of the
// "("; one that never closes is left out. One pass with a stack.
func parenPairs(s string) [][2]int {
	var (
		out  [][2]int
		open []int // indexes into out
	)

	for i := 0; i < len(s); i++ {
		if j := quoteEnd(s, i); j > i {
			i = j - 1

			continue
		}

		switch s[i] {
		case '(':
			open = append(open, len(out))
			out = append(out, [2]int{i, -1})
		case ')':
			if n := len(open); n > 0 {
				out[open[n-1]][1] = i
				open = open[:n-1]
			}
		}
	}

	return slices.DeleteFunc(out, func(p [2]int) bool { return p[1] < 0 })
}

// comparisonName is the comparison name that ends right before s[open]
// ("("), and whether there is one that stands alone (not glued to an
// identifier, "$" or ".").
func comparisonName(s string, open int) (string, bool) {
	start := open
	for start > 0 && isIdentByte(s[start-1]) {
		start--
	}

	name := s[start:open]
	if !comparisonNames[strings.ToLower(name)] || start > 0 && (s[start-1] == '$' || s[start-1] == '.') {
		return "", false
	}

	return name, true
}

// SplitCall reads s, trimmed, as one call "name(args…)": its name and
// its top-level arguments (untrimmed). False when s is not one call.
func SplitCall(s string) (name string, args []string, ok bool) {
	return call(strings.TrimSpace(s))
}

// splitArgs splits substep[from:to] into trimmed arguments with their
// offsets.
func splitArgs(substep string, from, to int) []Arg {
	inner := substep[from:to]
	if strings.TrimSpace(inner) == "" {
		return nil
	}

	var args []Arg

	off := from

	for _, item := range SplitTopLevel(inner) {
		lead := len(item) - len(strings.TrimLeft(item, " \t\n"))
		args = append(args, Arg{Text: strings.TrimSpace(item), Off: off + lead})
		off += len(item) + 1
	}

	return args
}
