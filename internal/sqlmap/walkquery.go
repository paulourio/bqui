package sqlmap

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// query indexes a query and returns the block that defines its output
// (the first SELECT of a set operation); -1 when there is none.
func (w *walker) query(q *googlesql.ASTQuery, parent, outer int32, top bool) int32 {
	if !w.enter() {
		return -1
	}
	defer w.leave()

	// A subquery's columns never count for the enclosing expression.
	savedOuter := w.outer
	w.outer = outer
	saved := w.colls
	w.colls = nil
	w.ctes = append(w.ctes, map[string]cte{})

	defer func() {
		w.colls = saved
		w.outer = savedOuter
		w.ctes = w.ctes[:len(w.ctes)-1]
	}()

	kids := sqlast.Children(q)
	if slices.ContainsFunc(kids, isPipe) {
		return w.pipeQuery(q, kids, parent, top)
	}

	out, single := int32(-1), false

	for _, c := range kids {
		switch x := c.(type) {
		case *googlesql.ASTWithClause:
			w.with(x, parent)
		case *googlesql.ASTOrderBy:
			w.order(x, orderBlock(out, single), top)
		case *googlesql.ASTLimitOffset:
			w.limit(x, top)
		default:
			out, single = w.body(c, parent)
		}
	}

	return out
}

func orderBlock(out int32, single bool) int32 {
	if single {
		return out
	}

	return -1
}

// isPipe reports a |> operator: every one is an ASTPipe… node.
func isPipe(n node) bool {
	return strings.HasPrefix(fmt.Sprintf("%T", n), "*googlesql.ASTPipe")
}

// body indexes a query's body: a SELECT, a set operation or a
// parenthesized query. It returns the output block and whether the body
// is one SELECT.
func (w *walker) body(n node, parent int32) (int32, bool) {
	switch x := n.(type) {
	case *googlesql.ASTSelect:
		return w.selectBlock(x, parent), true
	case *googlesql.ASTQuery:
		return w.query(x, parent, w.outer, false), false
	case *googlesql.ASTSetOperation:
		if !w.enter() {
			return -1, false
		}
		defer w.leave()

		first := int32(-1)

		kids := sqlast.Children(x)

		// This operation's operands go in one run, before any nested
		// operation's.
		op := int32(len(w.d.operands)) //nolint:gosec // bounded by MaxIndexNodes

		for _, c := range kids {
			if _, meta := c.(*googlesql.ASTSetOperationMetadataList); !meta {
				w.d.operands = append(w.d.operands, operand{op: op, span: w.span(c)})
			}
		}

		for _, c := range kids {
			if _, meta := c.(*googlesql.ASTSetOperationMetadataList); meta {
				continue
			}

			if b, _ := w.body(c, parent); first < 0 {
				first = b
			}
		}

		return first, false
	}

	w.expr(n, parent, InOther)

	return -1, false
}

// with registers a WITH clause's entries for the rest of the query.
func (w *walker) with(n *googlesql.ASTWithClause, parent int32) {
	if !w.enter() {
		return
	}
	defer w.leave()

	scope := w.ctes[len(w.ctes)-1]
	recursive, _ := n.Recursive()

	type entry struct {
		name string
		q    *googlesql.ASTQuery
	}

	var entries []entry

	for _, e := range sqlast.Children(n) {
		for _, c := range sqlast.Children(e) {
			aq, ok := c.(*googlesql.ASTAliasedQuery)
			if !ok {
				continue
			}

			id, err1 := aq.Alias()
			q, err2 := aq.Query()

			if err1 != nil || err2 != nil || id == nil || q == nil {
				continue
			}

			name, _ := id.GetAsString()
			entries = append(entries, entry{strings.ToLower(name), q})

			if recursive {
				scope[strings.ToLower(name)] = cte{def: -1}
			}
		}
	}

	for _, e := range entries {
		def := w.query(e.q, parent, -1, false)
		scope[e.name] = cte{def: def, cols: w.outCols(def)}
	}
}

// selectBlock indexes one SELECT: FROM first, so that the select list and
// the clauses see its range variables.
func (w *walker) selectBlock(sel *googlesql.ASTSelect, parent int32) int32 {
	if !w.enter() {
		return -1
	}
	defer w.leave()

	b := w.newBlock(parent, w.span(sel), false)

	var list, where, group, having, qualify node

	for _, c := range sqlast.Children(sel) {
		switch c.(type) {
		case *googlesql.ASTFromClause:
			w.from(c, b)
		case *googlesql.ASTSelectList:
			list = c
		case *googlesql.ASTWhereClause:
			where = c
		case *googlesql.ASTGroupBy:
			group = c
		case *googlesql.ASTHaving:
			having = c
		case *googlesql.ASTQualify:
			qualify = c
		}
	}

	w.selectList(list, b)
	w.clausePreds(where, b, InWhere)

	if g, ok := group.(*googlesql.ASTGroupBy); ok {
		w.groupBy(g, b)
	}

	w.clausePreds(having, b, InHaving)
	w.clausePreds(qualify, b, InQualify)

	return b
}

// clausePreds indexes the conjuncts of WHERE, HAVING or QUALIFY.
func (w *walker) clausePreds(n node, b int32, cl Clause) {
	if n == nil {
		return
	}

	for _, c := range sqlast.Children(n) {
		w.preds(c, b, cl)
	}
}

// selectList records b's select items.
func (w *walker) selectList(list node, b int32) {
	if list == nil || !w.enter() {
		return
	}
	defer w.leave()

	for _, col := range sqlast.Children(list) {
		w.selectItem(col, b)
	}
}

func (w *walker) selectItem(col node, b int32) {
	var (
		expr node
		name string
	)

	for _, c := range sqlast.Children(col) {
		if a, ok := c.(*googlesql.ASTAlias); ok {
			name, _ = a.GetAsString()
		} else if expr == nil {
			expr = c
		}
	}

	if expr == nil {
		return
	}

	switch x := expr.(type) {
	case *googlesql.ASTStar, *googlesql.ASTDotStar, *googlesql.ASTStarWithModifiers, *googlesql.ASTDotStarWithModifiers:
		name = "*"
	case *googlesql.ASTPathExpression:
		if name == "" {
			if ns := w.names(x); len(ns) > 0 {
				name = ns[len(ns)-1]
			}
		}
	}

	calls := len(w.d.Calls)

	w.push()
	w.expr(expr, b, InSelect)
	cols := w.pop()

	agg := false

	for _, c := range w.d.Calls[calls:] {
		agg = agg || (c.Agg && c.Block == b)
	}

	w.d.Blocks[b].Items = append(w.d.Blocks[b].Items, Item{Name: name, Span: w.span(expr), Cols: cols, Agg: agg})
}

// groupBy records b's GROUP BY. Ordinals, select-list names and GROUP BY
// ALL resolve to the columns of the select items they stand for.
func (w *walker) groupBy(g *googlesql.ASTGroupBy, b int32) {
	if !w.enter() {
		return
	}
	defer w.leave()

	gr := Group{Block: b, Span: w.span(g)}

	if all, _ := g.All(); all != nil {
		gr.All = true

		for _, it := range w.d.Blocks[b].Items {
			if !it.Agg && len(it.Cols) > 0 {
				gr.Items = append(gr.Items, it.Cols)
			}
		}
	}

	for _, gi := range sqlast.Children(g) {
		if _, ok := gi.(*googlesql.ASTGroupingItem); !ok {
			continue
		}

		for _, e := range sqlast.Children(gi) {
			gr.Items = append(gr.Items, w.itemCols(e, b, InGroup))
		}
	}

	w.d.Blocks[b].Group = int32(len(w.d.Groups)) //nolint:gosec // bounded by MaxIndexNodes
	w.d.Groups = append(w.d.Groups, gr)
}

// itemCols are the columns of a GROUP BY or ORDER BY item: an ordinal or
// a select-list name stands for that item's columns.
func (w *walker) itemCols(e node, b int32, cl Clause) []string {
	if _, ok := e.(*googlesql.ASTIntLiteral); ok {
		if k, err := strconv.Atoi(w.text(e)); err == nil && b >= 0 && k >= 1 && k <= len(w.d.Blocks[b].Items) {
			return w.d.Blocks[b].Items[k-1].Cols
		}

		return nil
	}

	w.push()
	w.expr(e, b, cl)
	cols := w.pop()

	if pe, ok := e.(*googlesql.ASTPathExpression); ok && b >= 0 {
		if one, ok := w.oneIdent(pe); ok {
			for _, it := range w.d.Blocks[b].Items {
				if strings.EqualFold(it.Name, one) && it.Name != "*" {
					return it.Cols
				}
			}
		}
	}

	return cols
}

// order records a query-level ORDER BY.
func (w *walker) order(ob *googlesql.ASTOrderBy, b int32, top bool) {
	if !w.enter() {
		return
	}
	defer w.leave()

	o := Order{Block: b, Span: w.span(ob), Top: top}

	for _, c := range sqlast.Children(ob) {
		oe, ok := c.(*googlesql.ASTOrderingExpression)
		if !ok {
			continue
		}

		desc, _ := oe.Descending()
		o.Dir = append(o.Dir, desc)

		var cols []string

		for _, e := range sqlast.Children(oe) {
			if isExpr(e) {
				cols = w.itemCols(e, b, InOrder)

				break
			}
		}

		o.Items = append(o.Items, cols)
	}

	w.d.Orders = append(w.d.Orders, o)
}

// limit records a query-level LIMIT.
func (w *walker) limit(lo *googlesql.ASTLimitOffset, top bool) {
	l := Limit{Span: w.span(lo), Top: top}

	for _, c := range sqlast.Children(lo) {
		if lim, ok := c.(*googlesql.ASTLimit); ok {
			for _, v := range sqlast.Children(lim) {
				l.Lit, _ = w.literal(v)
			}
		}
	}

	w.d.Limits = append(w.d.Limits, l)
}

// pipeQuery indexes a pipe query as one block: tables, calls, filters,
// GROUP BY, ORDER BY and LIMIT, but no column ownership.
func (w *walker) pipeQuery(q *googlesql.ASTQuery, kids []node, parent int32, top bool) int32 {
	b := w.newBlock(parent, w.span(q), true)

	var first, prev node // the input's first step and the step before c

	for _, c := range kids {
		switch c.(type) {
		case *googlesql.ASTWithClause:
		case *googlesql.ASTPipeSetOperation, *googlesql.ASTPipeRecursiveUnion:
			if first != nil {
				w.pipeBranches(c, Span{w.span(first).Start, w.span(prev).End})
			}

			prev = c
		default:
			if first == nil {
				first = c
			}

			prev = c
		}

		w.pipeOp(c, b, top)
	}

	return b
}

// pipeBranches records a pipe set operation (|> UNION ALL (…), …, or |>
// RECURSIVE UNION) as one set operation whose operands are the pipe
// input (in) and each parenthesized query.
func (w *walker) pipeBranches(c node, in Span) {
	op := int32(len(w.d.operands)) //nolint:gosec // bounded by MaxIndexNodes
	w.d.operands = append(w.d.operands, operand{op: op, span: in})

	for _, k := range sqlast.Children(c) {
		if _, ok := k.(*googlesql.ASTQuery); ok {
			w.d.operands = append(w.d.operands, operand{op: op, span: w.span(k)})
		}
	}
}

func (w *walker) pipeOp(c node, b int32, top bool) {
	switch x := c.(type) {
	case *googlesql.ASTWithClause:
		w.with(x, w.d.Blocks[b].Parent)
	case *googlesql.ASTFromQuery:
		for _, f := range sqlast.Children(x) {
			w.from(f, b)
		}
	case *googlesql.ASTSelect:
		w.selectBlock(x, b)
	case *googlesql.ASTPipeWhere:
		w.clausePreds(firstKid(x), b, InWhere)
	case *googlesql.ASTPipeAggregate:
		w.pipeAggregate(x, b)
	case *googlesql.ASTPipeOrderBy:
		if ob, ok := firstKid(x).(*googlesql.ASTOrderBy); ok {
			w.order(ob, b, top)
		}
	case *googlesql.ASTPipeLimitOffset:
		if lo, ok := firstKid(x).(*googlesql.ASTLimitOffset); ok {
			w.limit(lo, top)
		}
	case *googlesql.ASTPipeInsert, *googlesql.ASTPipeCreateTable:
		w.pipeTarget(x, b)
	default:
		w.pipeOther(c, b)
	}
}

// pipeTarget indexes the table |> INSERT INTO or |> CREATE TABLE writes:
// the statement's target, which the pipe query does not read.
func (w *walker) pipeTarget(x node, b int32) {
	stmt := firstKid(x)
	if w.d.Target.Path != nil || stmt == nil {
		return
	}

	for _, pe := range sqlast.Children(stmt) {
		if p, ok := pe.(*googlesql.ASTPathExpression); ok {
			w.target(p, b, false)

			return
		}
	}
}

// pipeAggregate indexes |> AGGREGATE … GROUP BY ….
func (w *walker) pipeAggregate(x *googlesql.ASTPipeAggregate, b int32) {
	sel, ok := firstKid(x).(*googlesql.ASTSelect)
	if !ok {
		return
	}

	for _, c := range sqlast.Children(sel) {
		switch y := c.(type) {
		case *googlesql.ASTSelectList:
			w.selectList(y, b)
		case *googlesql.ASTGroupBy:
			w.groupBy(y, b)
		}
	}
}

// pipeOther indexes the other pipe operators: their tables become sources
// of the block and their expressions are walked.
func (w *walker) pipeOther(c node, b int32) {
	if !w.enter() {
		return
	}
	defer w.leave()

	for _, k := range sqlast.Children(c) {
		switch x := k.(type) {
		case *googlesql.ASTJoin, *googlesql.ASTTablePathExpression, *googlesql.ASTTableSubquery, *googlesql.ASTTVF:
			w.tableExpr(k, b)
		case *googlesql.ASTOnClause:
			w.clausePreds(k, b, InOn)
		case *googlesql.ASTPipeLimitOffset:
			// a |> LIMIT inside a pipe set operation's operand
			if lo, ok := firstKid(x).(*googlesql.ASTLimitOffset); ok {
				w.limit(lo, false)
			}
		default:
			if isExpr(k) {
				w.expr(k, b, InOther)
			} else {
				w.pipeOther(k, b)
			}
		}
	}
}

// firstKid is n's first child, or nil.
func firstKid(n node) node {
	if k := sqlast.Children(n); len(k) > 0 {
		return k[0]
	}

	return nil
}

// isExpr reports an expression node.
func isExpr(n node) bool {
	ok, err := n.IsExpression()

	return ok && err == nil
}
