package lineage

import (
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"
)

// scope is one query level's names.
type scope struct {
	parent *scope
	ctes   map[string]int32 // lower-cased name → top-level CTE index, or -1 for a nested one
	ranges []string         // range variables, compared case-insensitively
}

func (s *scope) addCTE(name string, j int32) {
	if s.ctes == nil {
		s.ctes = make(map[string]int32)
	}

	s.ctes[strings.ToLower(name)] = j
}

func (s *scope) addRange(name string) {
	if name != "" {
		s.ranges = append(s.ranges, name)
	}
}

// cte finds a CTE name, innermost scope first.
func (s *scope) cte(name string) (int32, bool) {
	lower := strings.ToLower(name)

	for c := s; c != nil; c = c.parent {
		if j, ok := c.ctes[lower]; ok {
			return j, true
		}
	}

	return 0, false
}

// isRange reports a range variable of this scope or an enclosing one.
func (s *scope) isRange(name string) bool {
	for c := s; c != nil; c = c.parent {
		for _, r := range c.ranges {
			if strings.EqualFold(r, name) {
				return true
			}
		}
	}

	return false
}

// entry is one WITH entry while its clause is walked.
type entry struct {
	name  string
	off   int32
	query node
}

// entries lists a WITH clause's entries.
func (w *walker) entries(wc node) []entry {
	var out []entry

	w.each(wc, func(e node) {
		w.each(e, func(aq node) {
			if _, ok := aq.(*googlesql.ASTAliasedQuery); !ok {
				return
			}

			var en entry

			w.each(aq, func(c node) {
				switch x := c.(type) {
				case *googlesql.ASTIdentifier:
					en.name, _ = x.GetAsString()
					en.off = w.offset(x)
				case *googlesql.ASTQuery:
					en.query = x
				}
			})

			if en.query != nil {
				out = append(out, en)
			}
		})
	})

	return out
}

// queryTop walks a statement's main query. A top-level WITH expands into
// CTE facts; sinks reports a query statement, whose pipe INSERT, EXPORT
// DATA or CREATE TABLE operators write.
func (w *walker) queryTop(q *googlesql.ASTQuery, parent *scope, sinks bool) {
	if !w.in() {
		return
	}
	defer w.out()

	sc := &scope{parent: parent}
	u, final := w.u, w.sk
	finalSet := false

	w.each(q, func(c node) {
		if wc, ok := c.(*googlesql.ASTWithClause); ok {
			w.topWith(wc, sc)
			final.self = i32(len(u.ctes))

			return
		}

		if u.hasWith && !finalSet {
			u.finalOff, finalSet = w.offset(c), true
		}

		if sinks && w.pipeSink(c) {
			return
		}

		w.qnode(c, sc)
	})
}

// topWith walks a statement's top-level WITH into CTE facts.
func (w *walker) topWith(wc *googlesql.ASTWithClause, sc *scope) {
	u, outer := w.u, w.sk
	recursive, _ := wc.Recursive()
	es := w.entries(wc)
	base := i32(len(u.ctes))

	u.hasWith = true

	if recursive {
		for i, e := range es {
			sc.addCTE(e.name, base+i32(i))
		}
	}

	for i, e := range es {
		cs := &sink{self: base + i32(i)}
		w.sk = cs
		w.walkQuery(e.query, sc)
		u.ctes = append(u.ctes, cte{
			name: cutText(e.name), offset: e.off, reads: cs.reads, deps: cs.deps, loop: cs.loop,
		})

		if !recursive {
			sc.addCTE(e.name, base+i32(i))
		}
	}

	w.sk = outer
}

// nestedWith walks a WITH below the top level: its reads belong to the
// current sink, and its names hide tables in sc only.
func (w *walker) nestedWith(wc *googlesql.ASTWithClause, sc *scope) {
	recursive, _ := wc.Recursive()
	es := w.entries(wc)

	if recursive {
		for _, e := range es {
			sc.addCTE(e.name, -1)
		}
	}

	for _, e := range es {
		w.walkQuery(e.query, sc)

		if !recursive {
			sc.addCTE(e.name, -1)
		}
	}
}

// pipeSink records a pipe operator that writes; false for any other.
func (w *walker) pipeSink(c node) bool {
	u := w.u

	switch x := c.(type) {
	case *googlesql.ASTPipeInsert:
		u.op, u.query, u.inPlace = OpInsert, false, true

		w.each(x, func(ins node) {
			if r := w.firstPath(ins); r.name != "" {
				u.target = r
			}
		})

		return true
	case *googlesql.ASTPipeExportData:
		u.op, u.query = OpExport, false

		return true
	case *googlesql.ASTPipeCreateTable:
		u.op, u.query = OpCreateTable, false

		w.each(x, func(ct node) {
			if s, ok := ct.(*googlesql.ASTCreateTableStatement); ok {
				if temp, _ := s.IsTemp(); temp {
					u.op, u.tempWrite = OpCreateTemp, true
				}

				u.target = w.firstPath(s)
			}
		})

		return true
	}

	return false
}

// firstPath is the table reference of n's first path child.
func (w *walker) firstPath(n node) ref {
	var r ref

	w.each(n, func(p node) {
		if pe, ok := p.(*googlesql.ASTPathExpression); ok && r.name == "" {
			if vec, err := pe.ToIdentifierVector(); err == nil && len(vec) > 0 {
				r = makeRef(vec, w.offset(pe))
			}
		}
	})

	return r
}

// walkQuery walks a query below the statement's top level.
func (w *walker) walkQuery(q node, parent *scope) {
	if !w.in() {
		return
	}
	defer w.out()

	sc := &scope{parent: parent}

	w.each(q, func(c node) {
		if wc, ok := c.(*googlesql.ASTWithClause); ok {
			w.nestedWith(wc, sc)

			return
		}

		w.qnode(c, sc)
	})
}

// qnode walks one node of a query or an expression. Nodes that cannot
// hold a table read are pruned: the walk descends into them only when
// their text mentions SELECT or FROM.
func (w *walker) qnode(n node, sc *scope) {
	if !w.in() {
		return
	}
	defer w.out()

	switch x := n.(type) {
	case *googlesql.ASTQuery:
		w.walkQuery(x, sc)
	case *googlesql.ASTSelect:
		w.selectNode(x, sc)
	case *googlesql.ASTFromClause:
		w.from(x, sc)
	case *googlesql.ASTTablePathExpression, *googlesql.ASTTableSubquery, *googlesql.ASTJoin,
		*googlesql.ASTParenthesizedJoin, *googlesql.ASTTVF:
		w.tableExpr(n, sc)
	case *googlesql.ASTPipeJoin:
		w.each(x, func(c node) { w.tableExpr(c, sc) })
	case *googlesql.ASTPipeCall:
		w.each(x, func(c node) { w.tableExpr(c, sc) })
	case *googlesql.ASTPipeWith:
		w.each(x, func(c node) {
			if wc, ok := c.(*googlesql.ASTWithClause); ok {
				w.nestedWith(wc, sc)
			}
		})
	case *googlesql.ASTPipeAs:
		w.each(x, func(c node) {
			if a, ok := c.(*googlesql.ASTAlias); ok {
				sc.addRange(aliasName(a))
			}
		})
	case *googlesql.ASTPipeInsert, *googlesql.ASTPipeExportData, *googlesql.ASTPipeCreateTable:
		// Sinks count only at a query statement's top level.
	default:
		if mayRead(w.text(n)) {
			w.each(n, func(c node) { w.qnode(c, sc) })
		}
	}
}

// selectNode walks a SELECT, its FROM first: FROM defines the range
// variables that the rest may use. They live in the SELECT's own scope,
// so one set-operation arm's aliases never hide a table in the next.
func (w *walker) selectNode(sel *googlesql.ASTSelect, sc *scope) {
	rs := &scope{parent: sc}

	var rest []node

	w.each(sel, func(c node) {
		if fc, ok := c.(*googlesql.ASTFromClause); ok {
			w.from(fc, rs)
		} else {
			rest = append(rest, c)
		}
	})

	for _, c := range rest {
		w.qnode(c, rs)
	}
}

func (w *walker) from(fc node, sc *scope) {
	w.each(fc, func(c node) { w.tableExpr(c, sc) })
}

// tableExpr walks a FROM item.
func (w *walker) tableExpr(n node, sc *scope) {
	if !w.in() {
		return
	}
	defer w.out()

	switch x := n.(type) {
	case *googlesql.ASTTablePathExpression:
		w.tablePath(x, sc)
	case *googlesql.ASTTableSubquery:
		w.each(x, func(c node) {
			switch y := c.(type) {
			case *googlesql.ASTQuery:
				w.walkQuery(y, sc)
			case *googlesql.ASTAlias:
				sc.addRange(aliasName(y))
			}
		})
	case *googlesql.ASTJoin:
		w.join(x, sc)
	case *googlesql.ASTParenthesizedJoin:
		w.each(x, func(c node) { w.joinPart(c, sc) })
	case *googlesql.ASTTVF:
		w.tvf(x, sc)
	default:
		w.qnode(n, sc)
	}
}

// join walks a join chain. A flat list a JOIN b JOIN c … parses
// left-deep, so the walk descends its left spine in a loop rather than
// by recursion: the list's length is not nesting depth.
func (w *walker) join(j *googlesql.ASTJoin, sc *scope) {
	var spine [][]node // each join's children below the top, innermost last

	var cur node = j

	for {
		kids := w.kids(cur)
		spine = append(spine, kids)

		if len(kids) == 0 {
			break
		}

		inner, ok := kids[0].(*googlesql.ASTJoin)
		if !ok || w.stop != CutNone {
			break
		}

		cur = inner
	}

	// Source order: the leftmost item, then each join's other parts
	// from the innermost join out.
	for i, kids := range slices.Backward(spine) {
		for k, c := range kids {
			if _, inner := c.(*googlesql.ASTJoin); k == 0 && inner && i < len(spine)-1 {
				continue // walked as the next level of the spine
			}

			w.joinPart(c, sc)
		}
	}
}

// joinPart walks one child of a join: a FROM item, or an ON or USING
// clause.
func (w *walker) joinPart(c node, sc *scope) {
	switch c.(type) {
	case *googlesql.ASTLocation, *googlesql.ASTPipeJoinLhsPlaceholder, *googlesql.ASTHint:
	case *googlesql.ASTTablePathExpression, *googlesql.ASTTableSubquery, *googlesql.ASTJoin,
		*googlesql.ASTParenthesizedJoin, *googlesql.ASTTVF:
		w.tableExpr(c, sc)
	default:
		w.qnode(c, sc)
	}
}

// tablePath walks a table path or an UNNEST, and adds its range
// variable: its alias, else its implicit alias.
func (w *walker) tablePath(tp *googlesql.ASTTablePathExpression, sc *scope) {
	var alias, implicit string

	w.each(tp, func(c node) {
		switch x := c.(type) {
		case *googlesql.ASTPathExpression:
			if vec := w.resolvePath(x, sc); len(vec) > 0 {
				implicit = implicitAlias(vec)
			}
		case *googlesql.ASTUnnestExpression:
			w.each(x, func(e node) {
				if implicit == "" {
					implicit = w.pathAlias(e)
				}

				w.qnode(e, sc)
			})
		case *googlesql.ASTAlias:
			alias = aliasName(x)
		case *googlesql.ASTPivotClause, *googlesql.ASTUnpivotClause:
			w.each(x, func(p node) {
				if a, ok := p.(*googlesql.ASTAlias); ok {
					alias = aliasName(a)
				} else {
					w.qnode(p, sc)
				}
			})
		default:
			w.qnode(c, sc)
		}
	})

	if alias == "" {
		alias = implicit
	}

	sc.addRange(alias)
}

// pathAlias is the implicit alias of an UNNEST argument that is a path:
// its last name.
func (w *walker) pathAlias(e node) string {
	for _, c := range w.kids(e) {
		if p, ok := c.(*googlesql.ASTPathExpression); ok {
			if vec, err := p.ToIdentifierVector(); err == nil && len(vec) > 0 {
				return implicitAlias(vec)
			}
		}
	}

	return ""
}

// tvf walks a table-valued function: TABLE arguments are reads, its own
// name and MODEL, CONNECTION and DESCRIPTOR arguments draw nothing.
func (w *walker) tvf(t *googlesql.ASTTVF, sc *scope) {
	if !w.in() {
		return
	}
	defer w.out()

	w.each(t, func(c node) {
		switch x := c.(type) {
		case *googlesql.ASTPathExpression, *googlesql.ASTHint:
		case *googlesql.ASTAlias:
			sc.addRange(aliasName(x))
		case *googlesql.ASTTVFArgument:
			w.each(x, func(a node) { w.tvfArg(a, sc) })
		default:
			w.qnode(c, sc)
		}
	})
}

func (w *walker) tvfArg(a node, sc *scope) {
	switch x := a.(type) {
	case *googlesql.ASTTableClause:
		w.each(x, func(c node) {
			switch y := c.(type) {
			case *googlesql.ASTPathExpression:
				w.resolvePath(y, sc)
			case *googlesql.ASTTVF:
				w.tvf(y, sc)
			default:
				w.qnode(c, sc)
			}
		})
	case *googlesql.ASTModelClause, *googlesql.ASTConnectionClause, *googlesql.ASTDescriptor:
	default:
		w.qnode(a, sc)
	}
}

// resolvePath resolves a table path: an array scan of a range variable,
// a CTE, or a table read. It returns the path's identifiers.
func (w *walker) resolvePath(p *googlesql.ASTPathExpression, sc *scope) []string {
	vec, err := p.ToIdentifierVector()
	if err != nil || len(vec) == 0 {
		return nil
	}

	switch {
	case len(vec) > 1 && sc.isRange(vec[0]):
		// An array scan of a range variable: no table.
	case len(vec) == 1:
		if j, ok := sc.cte(vec[0]); ok {
			if j >= 0 {
				w.sk.dep(j)
			}

			break
		}

		w.sk.read(makeRef(vec, w.offset(p)))
	default:
		w.sk.read(makeRef(vec, w.offset(p)))
	}

	return vec
}

// makeRef turns parsed identifiers into a table reference.
func makeRef(vec []string, off int32) ref {
	name := strings.Join(vec, ".")

	if i := strings.IndexByte(name, '.'); i > 0 && strings.Count(name, ".") == 1 &&
		strings.EqualFold(name[:i], "_SESSION") {
		return ref{name: cutText(name[i+1:]), session: true, offset: off}
	}

	return ref{name: cutText(name), qualified: strings.Contains(name, "."), offset: off}
}

// implicitAlias is a path's implicit alias: the last part of its last
// identifier, split at ".".
func implicitAlias(vec []string) string {
	last := vec[len(vec)-1]

	if _, after, ok := strings.CutLast(last, "."); ok {
		return after
	}

	return last
}

func aliasName(a *googlesql.ASTAlias) string {
	s, _ := a.GetAsString()

	return s
}

// mayRead reports text that may hold a table read: it mentions SELECT
// or FROM (any case). A string or a column name such as from_date gives
// a false positive, which only costs visits.
func mayRead(text string) bool {
	return containsFold(text, "SELECT") || containsFold(text, "FROM")
}

// containsFold reports whether s contains the upper-case ASCII word kw,
// in any case, without allocating.
func containsFold(s, kw string) bool { return indexFold(s, kw, false) >= 0 }

// indexFold is the first index of the upper-case ASCII word kw in s, in
// any case, or -1. With whole, the match must not touch an identifier
// character on either side.
func indexFold(s, kw string, whole bool) int {
	n := len(kw)

	for i := 0; i+n <= len(s); i++ {
		j := 0

		for j < n && upper(s[i+j]) == kw[j] {
			j++
		}

		if j == n && (!whole || (i == 0 || !identByte(s[i-1])) && (i+n == len(s) || !identByte(s[i+n]))) {
			return i
		}
	}

	return -1
}

// lastIndexFold is the last whole-word index of kw in s, or -1.
func lastIndexFold(s, kw string) int {
	last := -1

	for i := indexFold(s, kw, true); i >= 0; {
		last = i

		j := indexFold(s[i+1:], kw, true)
		if j < 0 {
			break
		}

		i += 1 + j
	}

	return last
}

func identByte(b byte) bool {
	return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}

func upper(b byte) byte {
	if 'a' <= b && b <= 'z' {
		return b - 'a' + 'A'
	}

	return b
}

// execute walks EXECUTE IMMEDIATE into a dynamic box, its other
// arguments pruned into it. When its SQL is a string literal and the
// walk is not inside a literal already, it returns the literal's value
// and true: the caller parses it once this parse ends.
func (w *walker) execute(n *googlesql.ASTExecuteImmediateStatement, u *unit, sc *scope) (sql, src string, srcStart int32, ok bool) {
	u.unknown = true

	first := true

	w.each(n, func(c node) {
		if first {
			first = false

			if s, isStr := c.(*googlesql.ASTStringLiteral); isStr && w.lit < MaxDynamicDepth {
				if v, err := s.StringValue(); err == nil {
					sql, src, srcStart, ok = v, w.text(s), start(s), true

					return
				}
			}
		}

		w.qnode(c, sc)
	})

	return sql, src, srcStart, ok
}
