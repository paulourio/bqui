package sqlorder

import (
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// Key is one key of a query's ORDER BY: a column or struct path by name,
// or an ordinal.
type Key struct {
	Path    []string // the column (a struct path: ["s", "f"]); nil for an ordinal or an expression
	Ordinal int      // 1-based position (ORDER BY 2); 0 otherwise
	Desc    bool
}

// Order is the order a query's result comes back in.
type Order struct {
	// Sure: the script's last statement surely produced the result (a
	// query after no control flow), so its order is the result's.
	Sure bool
	// Keys are the query's ordering keys, first key primary, up to the
	// first one that is neither a column nor an ordinal.
	Keys []Key
}

// Analyze reads the order sql's result comes back in. It parses sql: call
// it off the main thread. SQL over sqlast.MaxSQLBytes, templated SQL or SQL
// that does not parse is not Sure.
func Analyze(sql string) Order {
	var keys []Key

	err := withLast(sql, func(lq *lastQuery) error {
		for _, k := range lq.orderKeys() {
			if (k.Path == nil && k.Ordinal == 0) || !k.gridOrder() {
				break
			}

			keys = append(keys, k.Key)
		}

		return nil
	})
	if err != nil {
		return Order{}
	}

	return Order{Sure: true, Keys: keys}
}

// keyNode is a key with its source bytes.
type keyNode struct {
	Key

	start, end         int
	exprStart, exprEnd int
	expr               googlesql.ASTNode // the key's expression; lives as long as the parse
	rangeUnprojected   bool
	collate            string // its COLLATE clause as written ("": none)
	nulls              int    // nullsAsDefault, nullsFirst or nullsLast, as written
	odd                bool   // another modifier (options)
	suffix             string // an AGGREGATE item's ASC/DESC [NULLS …] as written
}

// orderKeys are the keys of the order the query returns: those of its
// last |> ORDER BY when only |> LIMIT follows it, the order a last |>
// AGGREGATE implies, or the classic ORDER BY when no other |> operator
// follows it.
func (lq *lastQuery) orderKeys() []keyNode {
	for _, n := range slices.Backward(lq.pipes) {
		switch p := n.(type) {
		case *googlesql.ASTPipeLimitOffset:
			continue
		case *googlesql.ASTPipeOrderBy:
			for _, c := range sqlast.Children(p) {
				if ob, ok := c.(*googlesql.ASTOrderBy); ok {
					return lq.keysOf(ob)
				}
			}

			return nil
		case *googlesql.ASTPipeAggregate:
			keys, _ := lq.aggregateOrder(p)

			return keys
		default:
			return nil
		}
	}

	if lq.orderBy != nil {
		return lq.keysOf(lq.orderBy)
	}

	return nil
}

// keysOf reads an ORDER BY's keys.
func (lq *lastQuery) keysOf(ob *googlesql.ASTOrderBy) []keyNode {
	var keys []keyNode

	for _, c := range sqlast.Children(ob) {
		oe, ok := c.(*googlesql.ASTOrderingExpression)
		if !ok {
			continue
		}

		k := keyNode{}
		k.start, k.end = sqlast.Span(oe)
		k.Desc, _ = oe.Descending()

		for i, part := range sqlast.Children(oe) {
			if i > 0 {
				lq.modifier(&k, part)

				continue
			}

			k.exprStart, k.exprEnd = sqlast.Span(part)
			k.expr = part

			switch e := part.(type) {
			case *googlesql.ASTPathExpression:
				k.Path, k.rangeUnprojected = lq.unqualify(lq.pathNames(e))
			case *googlesql.ASTIntLiteral:
				k.Ordinal, _ = strconv.Atoi(lq.text(e))
			}
		}

		keys = append(keys, k)
	}

	return keys
}

// aggregateOrder reads the order a pipe AGGREGATE implies: its group keys
// with GROUP AND ORDER BY or an ASC/DESC suffix, in GROUP BY order, then
// its aggregate columns with a suffix. It also returns the bytes that
// state that order (the suffixes, and "AND ORDER" in GROUP AND ORDER BY),
// which a sort's edit removes.
func (lq *lastQuery) aggregateOrder(p *googlesql.ASTPipeAggregate) (keys []keyNode, ordering [][2]int) {
	var sel googlesql.ASTNode

	for _, c := range sqlast.Children(p) {
		if s, ok := c.(*googlesql.ASTSelect); ok {
			sel = s
		}
	}

	if sel == nil {
		return nil, nil
	}

	var aggs []keyNode

	for _, c := range sqlast.Children(sel) {
		switch n := c.(type) {
		case *googlesql.ASTSelectList:
			aggs, ordering = lq.orderedItems(n, false, aggs, ordering)
		case *googlesql.ASTGroupBy:
			all, _ := n.AndOrderBy()
			if all {
				ordering = append(ordering, lq.andOrder(n))
			}

			keys, ordering = lq.orderedItems(n, all, keys, ordering)
		}
	}

	return append(keys, aggs...), ordering
}

// orderedItems appends the keys of list's items that order the output,
// and the bytes of their suffixes.
func (lq *lastQuery) orderedItems(list googlesql.ASTNode, all bool, keys []keyNode, ordering [][2]int) ([]keyNode, [][2]int) {
	for _, item := range sqlast.Children(list) {
		if k, cut, ok := lq.suffixed(item, all); ok {
			keys = append(keys, k)

			if cut[1] > cut[0] {
				ordering = append(ordering, cut)
			}
		}
	}

	return keys, ordering
}

// suffixed reads a select column or grouping item that orders the
// AGGREGATE's output: one with an ASC/DESC suffix, or any group key under
// GROUP AND ORDER BY (all). cut is the suffix's bytes, with the blanks
// before it.
func (lq *lastQuery) suffixed(n googlesql.ASTNode, all bool) (k keyNode, cut [2]int, ok bool) {
	var expr, alias googlesql.ASTNode

	for _, c := range sqlast.Children(n) {
		switch c := c.(type) {
		case *googlesql.ASTAlias:
			alias = c
		case *googlesql.ASTGroupingItemOrder:
			ok = true
			cut = lq.readSuffix(&k, c)
		default:
			if expr == nil {
				expr = c
			}
		}
	}

	if !ok && !all {
		return keyNode{}, cut, false
	}

	switch {
	case alias != nil:
		for _, c := range sqlast.Children(alias) {
			k.Path = []string{lq.ident(c)}
		}
	case expr != nil:
		if pe, isPath := expr.(*googlesql.ASTPathExpression); isPath {
			if names := lq.pathNames(pe); len(names) > 0 {
				k.Path = []string{names[len(names)-1]}
			}
		}
	}

	return k, cut, true
}

// readSuffix reads an AGGREGATE item's ASC/DESC [NULLS …] suffix into k
// and returns its bytes, with the blanks before it.
func (lq *lastQuery) readSuffix(k *keyNode, o *googlesql.ASTGroupingItemOrder) [2]int {
	k.Desc, _ = o.Descending()
	k.suffix = lq.text(o)

	for _, m := range sqlast.Children(o) {
		lq.modifier(k, m)
	}

	start, end := sqlast.Span(o)
	for start > 0 && (lq.sql[start-1] == ' ' || lq.sql[start-1] == '\t') {
		start--
	}

	return [2]int{start, end}
}

// NULL orders as a key writes them.
const (
	nullsAsDefault = iota
	nullsFirst
	nullsLast
)

// modifier reads a key's COLLATE or NULLS FIRST/LAST.
func (lq *lastQuery) modifier(k *keyNode, m googlesql.ASTNode) {
	switch m := m.(type) {
	case *googlesql.ASTCollate:
		k.collate = lq.text(m)
	case *googlesql.ASTNullOrder:
		k.nulls = nullsLast
		if first, _ := m.NullsFirst(); first {
			k.nulls = nullsFirst
		}
	default:
		k.odd = true
	}
}

// gridOrder reports whether a key orders as the grid's arrow does: by
// value, with BigQuery's default NULL order (first ascending, last
// descending). COLLATE or the opposite NULLS order does not.
func (k keyNode) gridOrder() bool {
	if k.collate != "" || k.odd {
		return false
	}

	return k.nulls == nullsAsDefault || (k.nulls == nullsFirst) == !k.Desc
}

// andOrder is the bytes of "AND ORDER" (and the blanks after it) in a
// GROUP AND ORDER BY: the words GROUP, AND, ORDER, BY at the head of the
// clause, read past comments. The zero range when they are not there.
func (lq *lastQuery) andOrder(gb *googlesql.ASTGroupBy) [2]int {
	s, e := sqlast.Span(gb)

	// The head ends where the first grouping item starts.
	for _, c := range sqlast.Children(gb) {
		if cs, _ := sqlast.Span(c); cs > s && cs < e {
			e = cs

			break
		}
	}

	words := scanWords(lq.sql, s, e, 4)
	if len(words) < 4 || !words[0].is("GROUP") || !words[1].is("AND") || !words[2].is("ORDER") || !words[3].is("BY") {
		return [2]int{}
	}

	end := words[2].end
	for end < len(lq.sql) && (lq.sql[end] == ' ' || lq.sql[end] == '\t') {
		end++
	}

	return [2]int{words[1].start, end}
}

// word is a run of ASCII letters in the SQL.
type word struct {
	sql        string
	start, end int
}

// is compares the word with an upper-case ASCII keyword.
func (w word) is(kw string) bool {
	return strings.EqualFold(w.sql[w.start:w.end], kw)
}

// scanWords reads up to n words of ASCII letters in sql[start:end],
// skipping blanks and comments (--, #, /* */). It stops at anything else.
func scanWords(sql string, start, end, n int) []word {
	var out []word

	for i := start; i < end && len(out) < n; {
		switch c := sql[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#' || (c == '-' && strings.HasPrefix(sql[i:end], "--")):
			nl := strings.IndexByte(sql[i:end], '\n')
			if nl < 0 {
				return out
			}

			i += nl + 1
		case strings.HasPrefix(sql[i:end], "/*"):
			closer := strings.Index(sql[i+2:end], "*/")
			if closer < 0 {
				return out
			}

			i += closer + 4
		case isLetter(c):
			j := i
			for j < end && isLetter(sql[j]) {
				j++
			}

			out = append(out, word{sql: sql, start: i, end: j})
			i = j
		default:
			return out
		}
	}

	return out
}

func isLetter(c byte) bool { return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') }

// pathNames are a path expression's identifiers, unquoted.
func (lq *lastQuery) pathNames(pe *googlesql.ASTPathExpression) []string {
	var names []string

	for _, c := range sqlast.Children(pe) {
		names = append(names, lq.ident(c))
	}

	return names
}

// ident is an identifier's name as GoogleSQL reads it: unquoted, with
// its escapes applied.
func (lq *lastQuery) ident(n googlesql.ASTNode) string {
	if id, ok := n.(*googlesql.ASTIdentifier); ok {
		if s, err := id.GetAsString(); err == nil {
			return s
		}
	}

	return lq.text(n)
}

// samePath compares column paths as BigQuery does: case-insensitively.
func samePath(a, b []string) bool {
	return slices.EqualFunc(a, b, strings.EqualFold)
}
