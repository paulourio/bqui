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

// maxComparisonName is the longest name in comparisonNames.
const maxComparisonName = len("greater_or_equal")

// Comparisons finds the comparison calls of substep, nested ones
// included, outside quoted text, in order of their names: equal,
// not_equal, less, less_equal, less_or_equal, greater, greater_equal,
// greater_or_equal, between, in (case-insensitive). A name glued to an
// identifier, "$" or "." is not a call. It looks at the first
// MaxComparisons such names; one whose parenthesis never closes is
// skipped.
//
// One pass: a stack of the open brackets pairs each "(" with its ")" and
// records the commas directly inside a comparison's parentheses, so the
// work stays linear in the substep however deep the calls nest.
func Comparisons(substep string) []Comparison {
	sc := compScan{s: substep}

	for i := 0; i < len(substep); i++ {
		if j := quoteEnd(substep, i); j > i {
			i, sc.word = j-1, j

			continue
		}

		sc.at(i)

		if !isIdentByte(substep[i]) {
			sc.word = i + 1
		}
	}

	out := make([]Comparison, 0, len(sc.calls))

	for _, c := range sc.calls {
		if c.close >= 0 {
			out = append(out, Comparison{Name: c.name, Args: c.args(substep)})
		}
	}

	return out
}

// compScan is Comparisons' scan state.
type compScan struct {
	s     string
	calls []openCall
	stack []bracket
	word  int // where the identifier ending at the current byte starts
}

// at takes the byte at i, outside quotes.
func (sc *compScan) at(i int) {
	switch c := sc.s[i]; c {
	case '(':
		call := -1
		if name, ok := comparisonName(sc.s, i); ok && len(sc.calls) < MaxComparisons {
			call = len(sc.calls)
			sc.calls = append(sc.calls, openCall{name: name, open: i, close: -1})
		}

		sc.stack = append(sc.stack, bracket{c: c, call: call})
	case '{', '[':
		sc.stack = append(sc.stack, bracket{c: c, call: -1})
	case '<':
		if isTypeName(sc.s[sc.word:i]) {
			sc.stack = append(sc.stack, bracket{c: c, call: -1})
		}
	case '>':
		if n := len(sc.stack); n > 0 && sc.stack[n-1].c == '<' {
			sc.stack = sc.stack[:n-1]
		}
	case ')', '}', ']':
		var closed bracket
		if sc.stack, closed = closeOne(sc.stack, c); closed.call >= 0 {
			sc.calls[closed.call].close = i
		}
	case ',':
		if n := len(sc.stack); n > 0 && sc.stack[n-1].call >= 0 {
			k := sc.stack[n-1].call
			sc.calls[k].commas = append(sc.calls[k].commas, i)
		}
	}
}

// openCall is a comparison call being scanned: its name, where its
// parentheses open and close (-1: not yet), and its top-level commas.
type openCall struct {
	name        string
	open, close int
	commas      []int
}

// args cuts the call's inside at its commas, trimmed, with offsets.
func (c openCall) args(s string) []Arg {
	if strings.TrimSpace(s[c.open+1:c.close]) == "" {
		return nil
	}

	args := make([]Arg, 0, len(c.commas)+1)
	from := c.open + 1

	for _, end := range append(c.commas, c.close) {
		item := s[from:end]
		lead := len(item) - len(strings.TrimLeft(item, " \t\n"))
		args = append(args, Arg{Text: strings.TrimSpace(item), Off: from + lead})
		from = end + 1
	}

	return args
}

// bracket is an open bracket on Comparisons' stack; call is the index of
// the comparison it opens, -1 for none.
type bracket struct {
	c    byte
	call int
}

// closeOne pops the bracket c closes, and any type list "<" left open
// inside it, returning it; a closer without its opener changes nothing
// and returns a bracket of no call.
func closeOne(stack []bracket, c byte) ([]bracket, bracket) {
	want := byte('(')

	switch c {
	case '}':
		want = '{'
	case ']':
		want = '['
	}

	for i, b := range slices.Backward(stack) {
		if b.c == want {
			return stack[:i], b
		}

		if b.c != '<' {
			break
		}
	}

	return stack, bracket{call: -1}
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
	if len(name) > maxComparisonName || start > 0 && (s[start-1] == '$' || s[start-1] == '.') {
		return "", false
	}

	return name, comparisonNames[strings.ToLower(name)]
}

// SplitCall reads s, trimmed, as one call "name(args…)": its name and
// its top-level arguments (untrimmed). False when s is not one call.
func SplitCall(s string) (name string, args []string, ok bool) {
	return call(strings.TrimSpace(s))
}
