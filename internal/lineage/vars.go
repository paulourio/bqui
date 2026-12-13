package lineage

import (
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// Script variables (docs/lineage.md, Variables). A DECLARE, SET or FOR
// whose value reads a table, or a traced variable, draws a box and one
// variable node per name it assigns. The walker records the names a unit
// assigns and the spans of its expressions; the linker, which knows the
// variables traced so far, finds their uses in those spans. Facts stay
// per statement, so a statement's facts never depend on the others.

// assign walks a DECLARE or SET into u: the variables it assigns, its
// value's reads and the span where the value may use variables. A value
// that is a subquery with a top-level WITH draws its CTEs, as a query
// statement's WITH does. False for any other statement.
func (w *walker) assign(n node, u *unit, sc *scope) bool {
	var names, value node

	switch s := n.(type) {
	case *googlesql.ASTVariableDeclaration:
		if l, err := s.VariableList(); err == nil && l != nil {
			names = l
		}

		if v, err := s.DefaultValue(); err == nil && v != nil {
			value = v
		}

		u.block = w.locals != nil
		u.scoped = u.block
	case *googlesql.ASTSingleAssignment:
		if id, err := s.Variable(); err == nil && id != nil {
			names = id
		}

		if v, err := s.Expression(); err == nil && v != nil {
			value = v
		}
	case *googlesql.ASTAssignmentFromStruct:
		if l, err := s.Variables(); err == nil && l != nil {
			names = l
		}

		if v, err := s.StructExpression(); err == nil && v != nil {
			value = v
		}
	default:
		return false
	}

	w.varNames(names, u)

	if value != nil {
		w.value(value, sc)
		u.uses = w.usesOf(value)
	}

	return true
}

// varNames records the variables an identifier or identifier list names.
// Variables are not traced inside EXECUTE IMMEDIATE literals.
func (w *walker) varNames(n node, u *unit) {
	if n == nil || w.lit > 0 {
		return
	}

	add := func(id *googlesql.ASTIdentifier) {
		s, err := id.GetAsString()
		if err != nil || s == "" {
			return
		}

		name := cutText(s)
		if u.block {
			// A later SET can trace even a name beyond the assignment cap.
			w.locals = append(w.locals, ref{name: name})
		}

		if len(u.vars) < MaxVarsPerUnit {
			u.vars = append(u.vars, ref{name: name, offset: w.offset(id)})
		}
	}

	if id, ok := n.(*googlesql.ASTIdentifier); ok {
		add(id)

		return
	}

	w.each(n, func(c node) {
		if id, ok := c.(*googlesql.ASTIdentifier); ok {
			add(id)
		}
	})
}

// value walks an assigned value. A subquery (ARRAY and EXISTS ones too)
// walks as the statement's query, so a top-level WITH inside it draws
// CTE nodes.
func (w *walker) value(v node, sc *scope) {
	if es, ok := v.(*googlesql.ASTExpressionSubquery); ok {
		if q, err := es.Query(); err == nil && q != nil {
			w.queryTop(q, sc, false)

			return
		}
	}

	w.stmtChild(v, w.u, sc)
}

// usesOf is n's span in the statement text, where it may use variables;
// nil inside an EXECUTE IMMEDIATE literal.
func (w *walker) usesOf(n node) []span {
	if n == nil || w.lit > 0 {
		return nil
	}

	s, e := sqlorder.Span(n)
	s, e = max(0, min(s, len(w.sql))), max(0, min(e, len(w.sql)))

	if e <= s {
		return nil
	}

	return []span{{lo: w.at(s), hi: w.at(e)}}
}

// minus is spans without cuts, in one pass: both are sorted by start
// and their own spans do not overlap (a statement's spans, its CTEs'
// queries in source order).
func minus(spans, cuts []span) []span {
	if len(cuts) == 0 {
		return spans
	}

	out := make([]span, 0, len(spans)+len(cuts))
	k := 0

	for _, s := range spans {
		lo := s.lo

		for k < len(cuts) && cuts[k].hi <= lo {
			k++
		}

		for j := k; j < len(cuts) && cuts[j].lo < s.hi; j++ {
			if lo < cuts[j].lo {
				out = append(out, span{lo: lo, hi: cuts[j].lo})
			}

			lo = max(lo, cuts[j].hi)
		}

		if lo < s.hi {
			out = append(out, span{lo: lo, hi: s.hi})
		}
	}

	return out
}

// textAssign gives the facts of a DECLARE or SET that the prefilter
// skips (it names no table, so it is not parsed): the variables it
// assigns and the span of its value. A constant value still matters, as
// it ends the traced value of what it assigns. Any other statement, a
// system variable's SET among them, gives skipped.
func textAssign(text string) *facts {
	i := skipSpace(text, 0)
	kw := identEnd(text, i)
	word := strings.ToUpper(text[i:kw])

	var (
		u     unit
		label string
		value = -1
	)

	switch word {
	case "DECLARE":
		u.op = OpDeclare
		lo := skipSpace(text, kw)
		names, end := nameList(text, lo)
		u.vars = names
		label = "DECLARE " + text[lo:end]

		if d := codeIndexFold(text[end:], "DEFAULT"); d >= 0 {
			value = end + d + len("DEFAULT")
		}
	case "SET":
		u.op = OpSet
		lo := skipSpace(text, kw)

		var end int

		if lo < len(text) && text[lo] == '(' {
			u.vars, end = nameList(text, lo+1)
			end = skipSpace(text, end)

			if end < len(text) && text[end] == ')' {
				end++
			}
		} else {
			u.vars, end = nameList(text, lo)
			u.vars = u.vars[:min(len(u.vars), 1)]
		}

		eq := skipSpace(text, end)
		if eq >= len(text) || text[eq] != '=' {
			return skipped
		}

		label, value = "SET "+text[lo:end], eq+1
	default:
		return skipped
	}

	if len(u.vars) == 0 {
		return skipped
	}

	u.seq, u.frame, u.offset, u.label = 1, -1, i32(i), cutText(fold(label))

	if value >= 0 && value < len(text) {
		u.uses = []span{{lo: i32(value), hi: i32(len(text))}}
	}

	return &facts{units: []unit{u}, count: 1}
}

// nameList reads identifiers separated by commas from text[i:], the
// first MaxVarsPerUnit of them: the names and where the list ends.
func nameList(text string, i int) ([]ref, int) {
	var out []ref

	end := i

	for {
		i = skipSpace(text, i)
		lo, hi, next := identAt(text, i)

		if next == i {
			return out, end
		}

		if len(out) < MaxVarsPerUnit {
			out = append(out, ref{name: cutText(text[lo:hi]), offset: i32(lo)})
		}

		end = next
		i = skipSpace(text, next)

		if i >= len(text) || text[i] != ',' {
			return out, end
		}

		i++
	}
}

// identAt reads one identifier at text[i:], bare or in backquotes: its
// name's bounds and where it ends; next == i when there is none.
func identAt(text string, i int) (lo, hi, next int) {
	if i < len(text) && text[i] == '`' {
		for j := i + 1; j < len(text); j++ {
			switch text[j] {
			case '\\':
				j++
			case '`':
				if j > i+1 {
					return i + 1, j, j + 1
				}

				return i, i, i
			}
		}

		return i, i, i
	}

	if i < len(text) && (identByte(text[i]) && (text[i] < '0' || text[i] > '9')) {
		e := identEnd(text, i)

		return i, e, e
	}

	return i, i, i
}

// identEnd is where the run of identifier bytes at text[i:] ends.
func identEnd(text string, i int) int {
	for i < len(text) && identByte(text[i]) {
		i++
	}

	return i
}

// skipSpace skips white space and comments from text[i:].
func skipSpace(text string, i int) int {
	for i < len(text) {
		switch {
		case text[i] == ' ' || text[i] == '\t' || text[i] == '\n' || text[i] == '\r' || text[i] == '\f':
			i++
		case strings.HasPrefix(text[i:], "--") || text[i] == '#':
			j := strings.IndexByte(text[i:], '\n')
			if j < 0 {
				return len(text)
			}

			i += j + 1
		case strings.HasPrefix(text[i:], "/*"):
			j := strings.Index(text[i+2:], "*/")
			if j < 0 {
				return len(text)
			}

			i += j + 4
		default:
			return i
		}
	}

	return i
}

// eachName calls fn with each bare identifier in text[sp.lo:sp.hi] that
// may name a script variable. Strings, comments and backquoted names are
// skipped, and so are a function's name (before "("), a field or path
// part (after "."), a parameter or system variable (after "@") and an
// alias (after AS). A column of a variable's name counts as a use: the
// SQL alone cannot tell them apart.
func eachName(text string, sp span, fn func(name string)) {
	lo, hi := max(0, int(sp.lo)), min(len(text), int(sp.hi))
	s := text[:hi]

	var prev byte // the last significant byte before the current token

	afterAS := false

	for i := lo; i < hi; {
		c := s[i]

		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' ||
			strings.HasPrefix(s[i:], "--") || c == '#' || strings.HasPrefix(s[i:], "/*"):
			i = skipSpace(s, i)
		case c == '\'' || c == '"':
			i, prev, afterAS = skipString(s, i), c, false
		case c == '`':
			i, prev, afterAS = quotedUse(s, i, bareName(prev, afterAS), fn), '`', false
		case c >= '0' && c <= '9':
			i, prev, afterAS = identEnd(s, i), '0', false
		case identByte(c):
			e := identEnd(s, i)
			word := s[i:e]
			next := skipSpace(s, e)

			switch {
			case next < len(s) && (s[next] == '\'' || s[next] == '"') && isStringPrefix(word):
				i, prev, afterAS = skipString(s, next), '\'', false

				continue
			case strings.EqualFold(word, "AS"):
				i, prev, afterAS = e, 'a', true

				continue
			}

			if bareName(prev, afterAS) && (next >= len(s) || s[next] != '(') {
				fn(word)
			}

			i, prev, afterAS = e, 'a', false
		default:
			i, prev, afterAS = i+1, c, false
		}
	}
}

// bareName reports whether a name after prev (the last significant byte)
// may be a variable: not a path part (after "."), a parameter or system
// variable (after "@") or an alias (afterAS).
func bareName(prev byte, afterAS bool) bool { return prev != '.' && prev != '@' && !afterAS }

// quotedUse skips the backquoted name at s[i] and returns where it ends;
// when bare (bareName) and quotedName finds a variable's name, it calls
// fn with it.
func quotedUse(s string, i int, bare bool, fn func(name string)) int {
	end, name := quotedName(s, i)
	if bare && name != "" {
		fn(name)
	}

	return end
}

// quotedName reads the backquoted name at s[i]: where it ends, and the
// name when it may be a variable (`end`, `cutoff`): identifier bytes
// only (a dotted one is a path) and no function call after it.
func quotedName(s string, i int) (end int, name string) {
	end = skipBacktick(s, i)
	if end-i < 3 || s[end-1] != '`' {
		return end, ""
	}

	if next := skipSpace(s, end); next < len(s) && s[next] == '(' {
		return end, ""
	}

	if name = s[i+1 : end-1]; !plainName(name) {
		return end, ""
	}

	return end, name
}

// plainName reports a name of identifier bytes only, which a quoted
// identifier holds as written.
func plainName(s string) bool {
	for i := range len(s) {
		if !identByte(s[i]) {
			return false
		}
	}

	return s != ""
}

// isStringPrefix reports a string literal's prefix: r, b, rb or br.
func isStringPrefix(w string) bool {
	switch strings.ToLower(w) {
	case "r", "b", "rb", "br":
		return true
	}

	return false
}

// skipBacktick skips the backtick-quoted identifier that starts at s[i].
func skipBacktick(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '`':
			return j + 1
		}
	}

	return len(s)
}

// skipString skips the string literal that starts at text[i] (a quote),
// triple-quoted ones and backslash escapes included.
func skipString(text string, i int) int {
	delim := text[i : i+1]
	if strings.HasPrefix(text[i:], strings.Repeat(delim, 3)) {
		delim = strings.Repeat(delim, 3)
	}

	for j := i + len(delim); j < len(text); j++ {
		switch {
		case text[j] == '\\':
			j++
		case strings.HasPrefix(text[j:], delim):
			return j + len(delim)
		}
	}

	return len(text)
}

// lowerInto writes s in lower case into buf and returns its length; s
// must fit.
func lowerInto(buf []byte, s string) int {
	for i := range len(s) {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}

		buf[i] = c
	}

	return len(s)
}

// varKey is the key of the variable named name.
func varKey(name string) nameKey { return nameKey{variable: true, name: strings.ToLower(name)} }

// varUses is what a unit's expressions use of the traced variables: the
// current version nodes, deduplicated per sink.
type varUses struct {
	box  []int32   // used by the box, or by its final query when it has CTEs
	ctes [][]int32 // per CTE; nil when no CTE uses one
	keys []nameKey // every variable used, for loops
}

// edges is how many edges the uses add when CTEs at or past shown fold
// into one node: the folded CTEs' uses of one variable share an edge.
func (vu *varUses) edges(shown func(i int) bool) int {
	n := len(vu.box)

	var folded []int32

	for i, ids := range vu.ctes {
		if shown(i) {
			n += len(ids)

			continue
		}

		for _, id := range ids {
			if !slices.Contains(folded, id) {
				folded = append(folded, id)
			}
		}
	}

	return n + len(folded)
}

func (vu *varUses) empty() bool {
	if len(vu.box) > 0 {
		return false
	}

	for _, ids := range vu.ctes {
		if len(ids) > 0 {
			return false
		}
	}

	return true
}

// uses finds the traced variables unit u of input in uses. It scans
// nothing until a variable is traced.
func (l *linker) uses(in int32, u *unit) varUses {
	var vu varUses

	if len(l.varNames) == 0 {
		return vu
	}

	text := l.ins[in].st.Text
	vu.box = l.resolveUses(text, u.uses, &vu)

	for i := range u.ctes {
		if len(u.ctes[i].uses) == 0 {
			continue
		}

		if vu.ctes == nil {
			vu.ctes = make([][]int32, len(u.ctes))
		}

		vu.ctes[i] = l.resolveUses(text, u.ctes[i].uses, &vu)
	}

	return vu
}

// resolveUses is the current version nodes of the traced variables
// named in spans of text, each once.
func (l *linker) resolveUses(text string, spans []span, vu *varUses) []int32 {
	var (
		out []int32
		buf [MaxVarName]byte
	)

	for _, sp := range spans {
		eachName(text, sp, func(name string) {
			if len(name) > len(buf) {
				return
			}

			lower := buf[:lowerInto(buf[:], name)]
			if !l.varNames[string(lower)] {
				return
			}

			key := nameKey{variable: true, name: string(lower)}

			id, ok := l.cur[key]
			if !ok || slices.Contains(out, id) {
				return
			}

			out = append(out, id)

			if !slices.Contains(vu.keys, key) {
				vu.keys = append(vu.keys, key)
			}
		})
	}

	return out
}

// writeVar adds the version of variable v that unit u's box (or final
// query) out sets.
func (l *linker) writeVar(in int32, u *unit, v ref, out int32) {
	var flags NodeFlags
	if u.block {
		flags = FlagBlock
	}

	key := varKey(v.name)
	id := l.add(Node{Kind: KindVar, Flags: flags, Name: l.strs.id(v.name), Parent: -1}, place{in: in, off: v.offset})
	l.edge(out, id)
	l.set(key, id)
	l.varNames[key.name] = true
}

// endVars forgets the traced values of the variables a unit that draws
// nothing assigns or takes out of scope.
func (l *linker) endVars(u *unit) {
	for _, v := range u.vars {
		l.forget(varKey(v.name))
	}
}

// forget removes a traced value, journaled so a lane can roll it back.
func (l *linker) forget(key nameKey) {
	if prev, had := l.cur[key]; had {
		l.journal = append(l.journal, undo{key: key, prev: prev, had: true})
		delete(l.cur, key)
	}
}
