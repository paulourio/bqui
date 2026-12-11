package sqlmap

import (
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// from indexes a FROM clause's items as sources of b.
func (w *walker) from(fc node, b int32) {
	for _, c := range sqlorder.Children(fc) {
		w.tableExpr(c, b)
	}
}

// tableExpr indexes one FROM item.
func (w *walker) tableExpr(n node, b int32) {
	if !w.enter() {
		return
	}
	defer w.leave()

	switch x := n.(type) {
	case *googlesql.ASTJoin:
		w.join(x, b)
	case *googlesql.ASTTablePathExpression:
		w.tablePath(x, b)
	case *googlesql.ASTTableSubquery:
		w.tableSubquery(x, b)
	case *googlesql.ASTTVF:
		w.addSource(Source{Kind: SrcTVF, Block: b, Span: w.span(x), Def: -1, Elem: -1})

		for _, c := range sqlorder.Children(x) {
			if _, name := c.(*googlesql.ASTPathExpression); !name {
				w.expr(c, b, InFrom)
			}
		}
	case *googlesql.ASTParenthesizedJoin:
		for _, c := range sqlorder.Children(x) {
			w.tableExpr(c, b)
		}
	default:
		w.expr(n, b, InFrom)
	}
}

func (w *walker) addSource(s Source) int32 {
	i := int32(len(w.d.Sources)) //nolint:gosec // bounded by MaxIndexNodes
	w.d.Sources = append(w.d.Sources, s)

	if s.Block >= 0 {
		w.d.Blocks[s.Block].Sources = append(w.d.Blocks[s.Block].Sources, i)
	}

	return i
}

// tablePath indexes a path or UNNEST in FROM.
func (w *walker) tablePath(x *googlesql.ASTTablePathExpression, b int32) {
	var (
		alias, offset string
		path          *googlesql.ASTPathExpression
		unnest        *googlesql.ASTUnnestExpression
	)

	for _, c := range sqlorder.Children(x) {
		switch y := c.(type) {
		case *googlesql.ASTPathExpression:
			path = y
		case *googlesql.ASTUnnestExpression:
			unnest = y
		case *googlesql.ASTAlias:
			alias, _ = y.GetAsString()
		case *googlesql.ASTWithOffset:
			if a, ok := firstKid(y).(*googlesql.ASTAlias); ok {
				offset, _ = a.GetAsString()
			}
		}
	}

	switch {
	case unnest != nil:
		refs := len(w.d.Refs)
		w.expr(unnest, b, InFrom)

		elem := int32(-1)
		if isUnnestPath(unnest) && len(w.d.Refs) == refs+1 && w.d.Refs[refs].Block == b {
			elem = int32(refs) //nolint:gosec // bounded by MaxIndexNodes
		}

		w.addSource(Source{Kind: SrcUnnest, Block: b, Alias: alias, Span: w.span(unnest), Def: -1, Elem: elem})
	case path != nil:
		w.pathSource(path, alias, b)
	}

	if offset != "" {
		// The offset is a range variable with no columns of its own.
		w.addSource(Source{Kind: SrcUnnest, Block: b, Alias: offset, Def: -1, Elem: -1, Cols: []string{}})
	}
}

func isUnnestPath(u *googlesql.ASTUnnestExpression) bool {
	if u == nil {
		return false
	}

	if e, err := u.Expression(); err == nil && e != nil {
		_, ok := e.(*googlesql.ASTPathExpression)

		return ok
	}

	if ea, err := u.Expressions(0); err == nil && ea != nil {
		if _, err2 := u.Expressions(1); err2 == nil {
			return false
		}

		if e, err := ea.Expression(); err == nil && e != nil {
			_, ok := e.(*googlesql.ASTPathExpression)

			return ok
		}
	}

	return false
}

// pathSource indexes a FROM path: a CTE, an array of a range variable,
// or a table.
func (w *walker) pathSource(pe *googlesql.ASTPathExpression, alias string, b int32) {
	names := w.names(pe)
	if len(names) == 0 {
		return
	}

	if alias == "" {
		alias = names[len(names)-1]
	}

	s := Source{Kind: SrcTable, Block: b, Path: names, Alias: alias, Span: w.span(pe), Def: -1, Elem: -1}

	if c, ok := w.cteNamed(names[0]); ok && len(names) == 1 {
		s.Kind, s.Def, s.Cols = SrcCTE, c.def, c.cols
	} else if _, ok := w.rangeVar(names[0], b); ok && len(names) > 1 {
		s.Kind = SrcUnnest
		refs := len(w.d.Refs)
		w.ref(pe, b, InFrom)
		if len(w.d.Refs) == refs+1 {
			s.Elem = int32(refs) //nolint:gosec // bounded by MaxIndexNodes
		}
	}

	w.addSource(s)
}

// tableSubquery indexes (SELECT …) AS x in FROM.
func (w *walker) tableSubquery(x *googlesql.ASTTableSubquery, b int32) {
	s := Source{Kind: SrcSubquery, Block: b, Span: w.span(x), Def: -1, Elem: -1}

	for _, c := range sqlorder.Children(x) {
		switch y := c.(type) {
		case *googlesql.ASTQuery:
			s.Def = w.query(y, b, w.outer, false)
			s.Cols = w.outCols(s.Def)
		case *googlesql.ASTAlias:
			s.Alias, _ = y.GetAsString()
		}
	}

	w.addSource(s)
}

// join indexes both sides of a join, then the join itself.
func (w *walker) join(x *googlesql.ASTJoin, b int32) {
	j := Join{Block: b, Span: w.span(x)}

	var (
		on, using node
		side      int
	)

	for _, c := range sqlorder.Children(x) {
		switch c.(type) {
		case *googlesql.ASTLocation:
			j.Span.Start = w.span(c).Start
		case *googlesql.ASTOnClause:
			on = c
		case *googlesql.ASTUsingClause:
			using = c
		case *googlesql.ASTHint:
		default:
			before := int32(len(w.d.Sources)) //nolint:gosec // bounded by MaxIndexNodes
			w.tableExpr(c, b)
			after := int32(len(w.d.Sources)) //nolint:gosec // bounded by MaxIndexNodes

			switch side {
			case 0:
				j.LeftStart, j.LeftEnd = before, after
			case 1:
				j.RightStart, j.RightEnd = before, after
			}

			side++
		}
	}

	t, _ := x.GetSQLForJoinType()
	j.Type = joinFamily(t)

	if on != nil {
		for _, c := range sqlorder.Children(on) {
			w.onCond(c, b, &j)
		}
	}

	if using != nil {
		for _, c := range sqlorder.Children(using) {
			if id, ok := c.(*googlesql.ASTIdentifier); ok {
				name, _ := id.GetAsString()
				name = strings.ToLower(name)
				j.Pairs = append(j.Pairs, [2]string{name, name})
				j.PairRefs = append(j.PairRefs, [2]int32{-1, -1})
				j.Using = append(j.Using, name)
			}
		}
	}

	w.d.Blocks[b].using = append(w.d.Blocks[b].using, j.Using...)
	w.d.Joins = append(w.d.Joins, j)
}

func joinFamily(t string) JoinFamily {
	switch strings.ToUpper(strings.TrimSpace(t)) {
	case "LEFT", "RIGHT", "FULL", "LEFT OUTER", "RIGHT OUTER", "FULL OUTER":
		return JoinOuter
	case "CROSS":
		return JoinCross
	case ",":
		return JoinComma
	}

	return JoinInner
}

// onCond records an ON condition: column equalities become the join's
// pairs, any other conjunct a predicate.
func (w *walker) onCond(cond node, b int32, j *Join) {
	conj := []node{cond}
	if _, ok := cond.(*googlesql.ASTAndExpr); ok {
		conj = sqlorder.Children(cond)
	}

	for _, c := range conj {
		if pair, refs, ok := w.eqPair(c, b); ok {
			j.Pairs = append(j.Pairs, pair)
			j.PairRefs = append(j.PairRefs, refs)

			continue
		}

		j.Other = true
		w.pred(c, b, InOn)
	}
}

// eqPair indexes a = b between two column paths and returns their names
// and Doc.Refs indices.
func (w *walker) eqPair(c node, b int32) ([2]string, [2]int32, bool) {
	be, ok := c.(*googlesql.ASTBinaryExpression)
	if !ok {
		return [2]string{}, [2]int32{-1, -1}, false
	}

	if op, _ := be.GetSQLForOperator(); op != "=" {
		return [2]string{}, [2]int32{-1, -1}, false
	}

	kids := sqlorder.Children(be)
	if len(kids) != 2 {
		return [2]string{}, [2]int32{-1, -1}, false
	}

	for _, k := range kids {
		if _, ok := k.(*googlesql.ASTPathExpression); !ok {
			return [2]string{}, [2]int32{-1, -1}, false
		}
	}

	var pair [2]string

	refs := [2]int32{-1, -1}

	for i, k := range kids {
		pe, _ := k.(*googlesql.ASTPathExpression)
		idx := len(w.d.Refs)
		w.ref(pe, b, InOn)

		if len(w.d.Refs) == idx+1 {
			refs[i] = int32(idx) //nolint:gosec // bounded by MaxIndexNodes
		}

		pair[i] = w.colName(pe, b)
	}

	return pair, refs, pair[0] != "" && pair[1] != ""
}

// colName is the column a path names in b, without recording it.
func (w *walker) colName(pe *googlesql.ASTPathExpression, b int32) string {
	names := w.names(pe)
	if len(names) > 1 {
		if _, ok := w.rangeVar(names[0], b); ok {
			names = names[1:]
		}
	}

	if len(names) == 0 {
		return ""
	}

	return strings.ToLower(names[0])
}
