package sqlorder

import (
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"
)

var (
	errUnnamed   = &RefusalError{"the column has no name in the query"}
	errAmbiguous = &RefusalError{"the column name appears more than once in the query"}
	errStarJoin  = &RefusalError{"the query selects * from a join, where names can clash"}
)

// checkNamed refuses an edit whose column the query does not name: the
// edit writes the column's name, so it must be an output name of the
// step that produced the result's columns. An unaliased expression (that
// BigQuery calls f0_) has none, duplicate output names are ambiguous, and
// * over a join can clash. When bqui cannot list the names (a set
// operation, a pipe step that adds or renames columns), the edit goes
// ahead.
func (lq *lastQuery) checkNamed(name string) error {
	list, includeGroupBy, hasJoin := lq.namingList()
	if list == nil {
		return nil
	}

	names, star := lq.outputNames(list, includeGroupBy)

	matches := 0
	for _, n := range names {
		if strings.EqualFold(n, name) {
			matches++
		}
	}

	switch {
	case matches > 1:
		return errAmbiguous
	case star && hasJoin:
		return errStarJoin
	case matches == 1:
		return nil
	case star:
		return nil // a table's columns: unknown here, and unique
	default:
		return errUnnamed
	}
}

// namingList finds the select list that names the result's columns: the
// last |> SELECT or |> AGGREGATE, looking through steps that keep the
// columns, or the classic SELECT. includeGroupBy is true only for
// |> AGGREGATE (where GROUP BY keys are output columns not listed in
// ASTSelectList; in classic SELECT they already appear in ASTSelectList).
// hasJoin reports a join in that SELECT's FROM. nil: bqui cannot tell.
func (lq *lastQuery) namingList() (list googlesql.ASTNode, includeGroupBy, hasJoin bool) {
	for _, n := range slices.Backward(lq.pipes) {
		switch p := n.(type) {
		case *googlesql.ASTPipeWhere, *googlesql.ASTPipeOrderBy, *googlesql.ASTPipeLimitOffset:
			continue
		case *googlesql.ASTPipeSelect:
			for _, c := range children(p) {
				if sel, ok := c.(*googlesql.ASTSelect); ok {
					return sel, false, false
				}
			}

			return nil, false, false
		case *googlesql.ASTPipeAggregate:
			for _, c := range children(p) {
				if sel, ok := c.(*googlesql.ASTSelect); ok {
					return sel, true, false
				}
			}

			return nil, false, false
		default:
			return nil, false, false
		}
	}

	sel := firstSelect(lq.expr)
	if sel == nil {
		return nil, false, false
	}

	return sel, false, fromJoins(sel)
}

// fromJoins reports a join in a SELECT's FROM clause.
func fromJoins(sel *googlesql.ASTSelect) bool {
	for _, c := range children(sel) {
		if from, ok := c.(*googlesql.ASTFromClause); ok {
			for _, t := range children(from) {
				if _, ok := t.(*googlesql.ASTJoin); ok {
					return true
				}
			}
		}
	}

	return false
}

// outputNames lists a SELECT's (or AGGREGATE's) output column names: each
// item's alias, else its path's last name; group keys too when
// includeGroupBy is true (|> AGGREGATE only). star reports a * item,
// whose names are not listed.
func (lq *lastQuery) outputNames(sel googlesql.ASTNode, includeGroupBy bool) (names []string, star bool) {
	for _, c := range children(sel) {
		switch n := c.(type) {
		case *googlesql.ASTSelectList:
			var hasStar bool
			names, hasStar = lq.appendItemNames(n, names)
			star = star || hasStar
		case *googlesql.ASTGroupBy:
			if includeGroupBy {
				names, _ = lq.appendItemNames(n, names)
			}
		}
	}

	return names, star
}

func (lq *lastQuery) appendItemNames(list googlesql.ASTNode, names []string) ([]string, bool) {
	star := false

	for _, item := range children(list) {
		name, isStar := lq.itemName(item)
		star = star || isStar

		if name != "" {
			names = append(names, name)
		}
	}

	return names, star
}

// itemName is a select column's or grouping item's output name ("": an
// unnamed expression), and whether it is a * item.
func (lq *lastQuery) itemName(item googlesql.ASTNode) (name string, star bool) {
	for _, c := range children(item) {
		switch e := c.(type) {
		case *googlesql.ASTAlias:
			for _, id := range children(e) {
				return lq.ident(id), false
			}
		case *googlesql.ASTPathExpression:
			if names := lq.pathNames(e); len(names) > 0 {
				name = names[len(names)-1]
			}
		case *googlesql.ASTStar, *googlesql.ASTDotStar, *googlesql.ASTStarWithModifiers, *googlesql.ASTDotStarWithModifiers:
			star = true
		}
	}

	return name, star
}

// ordinalName returns the output column name at 1-based position ord when
// the query's output list determines it without expanding a * before ord.
// known is true whenever position ord is unambiguously located: name is ""
// when that output item is an unnamed expression.
func (lq *lastQuery) ordinalName(ord int) (name string, known bool) {
	if ord <= 0 {
		return "", false
	}

	list, includeGroupBy := lq.ordinalList()
	if list == nil {
		return "", false
	}

	var items []googlesql.ASTNode

	if includeGroupBy {
		// In |> AGGREGATE, GROUP BY keys precede AGGREGATE columns in output order.
		var aggs []googlesql.ASTNode

		for _, c := range children(list) {
			switch n := c.(type) {
			case *googlesql.ASTGroupBy:
				items = append(items, children(n)...)
			case *googlesql.ASTSelectList:
				aggs = children(n)
			}
		}

		items = append(items, aggs...)
	} else {
		for _, c := range children(list) {
			if sl, ok := c.(*googlesql.ASTSelectList); ok {
				items = children(sl)

				break
			}
		}
	}

	if ord > len(items) {
		return "", false
	}

	for i := range ord {
		n, isStar := lq.itemName(items[i])
		if isStar {
			return "", false
		}

		if i == ord-1 {
			return n, true
		}
	}

	return "", false
}

// ordinalList returns the ASTSelect that determines positional output
// columns, looking through parenthesized queries and the first branch of a
// set operation (which names a UNION/INTERSECT/EXCEPT's columns).
func (lq *lastQuery) ordinalList() (list googlesql.ASTNode, includeGroupBy bool) {
	sel, inc, _ := lq.namingList()

	return sel, inc
}

// firstSelect unwraps parenthesized queries and set operations to find the
// leading ASTSelect that names the output columns, or nil.
func firstSelect(n googlesql.ASTNode) *googlesql.ASTSelect {
	const maxDepth = 16

	for range maxDepth {
		switch x := n.(type) {
		case *googlesql.ASTSelect:
			return x
		case *googlesql.ASTQuery:
			n = queryExpr(x)
		case *googlesql.ASTSetOperation:
			n = setOpFirst(x)
		default:
			return nil
		}
	}

	return nil
}

func queryExpr(q *googlesql.ASTQuery) googlesql.ASTNode {
	var expr googlesql.ASTNode

	for _, c := range children(q) {
		switch c.(type) {
		case *googlesql.ASTWithClause, *googlesql.ASTOrderBy, *googlesql.ASTLimitOffset:
		default:
			if pipe(c) {
				return nil // a pipe step inside can alter columns
			}

			if expr == nil {
				expr = c
			}
		}
	}

	return expr
}

func setOpFirst(s *googlesql.ASTSetOperation) googlesql.ASTNode {
	for _, c := range children(s) {
		if _, meta := c.(*googlesql.ASTSetOperationMetadataList); !meta {
			return c
		}
	}

	return nil
}

// unqualify drops a range name from a key: in SELECT o.total … FROM
// orders AS o ORDER BY o.total, the result's column is total, since a
// range variable is not part of output names. A first part that is also
// an output column (a struct) is kept. When the key's range variable is
// not an output column and the query does not unambiguously project that
// column under its unqualified name (for example, ORDER BY o2.id when
// SELECT projects o1.id), it returns (nil, true).
func (lq *lastQuery) unqualify(path []string) ([]string, bool) {
	if len(path) < 2 || !lq.isRange(path[0]) {
		return path, false
	}

	list, includeGroupBy, hasJoin := lq.namingList()
	if list == nil {
		if lq.fromHasJoin() {
			return nil, true
		}

		return path[1:], false
	}

	names, star := lq.outputNames(list, includeGroupBy)
	for _, n := range names {
		if strings.EqualFold(n, path[0]) {
			return path, false
		}
	}

	// Pipe |> SELECT / |> AGGREGATE drops FROM range variables from scope,
	// so path[0] cannot be a valid range qualifier there.
	if len(lq.pipes) > 0 {
		return nil, true
	}

	if unq, ok := lq.projectedRangePath(list, path, names, star, hasJoin); ok {
		return unq, false
	}

	return nil, true
}

func (lq *lastQuery) projectedRangePath(list googlesql.ASTNode, path, names []string, star, hasJoin bool) ([]string, bool) {
	col := path[1]

	matches := 0
	for _, n := range names {
		if strings.EqualFold(n, col) {
			matches++
		}
	}

	if matches > 1 {
		return nil, false
	}

	if matches == 1 {
		return lq.matchSelectItemPath(list, path, hasJoin)
	}

	if !star {
		return nil, false
	}

	return lq.matchStar(list, path, hasJoin)
}

func (lq *lastQuery) matchSelectItemPath(list googlesql.ASTNode, path []string, hasJoin bool) ([]string, bool) {
	sl := selectListNode(list)
	if sl == nil {
		return nil, false
	}

	col := path[1]

	for _, item := range children(sl) {
		name, _ := lq.itemName(item)
		if !strings.EqualFold(name, col) {
			continue
		}

		return lq.matchItemExprPath(item, name, path, hasJoin)
	}

	return nil, false
}

func (lq *lastQuery) matchItemExprPath(item googlesql.ASTNode, outName string, path []string, hasJoin bool) ([]string, bool) {
	var expr googlesql.ASTNode

	for _, ic := range children(item) {
		if _, isAlias := ic.(*googlesql.ASTAlias); !isAlias && expr == nil {
			expr = ic
		}
	}

	pe, ok := expr.(*googlesql.ASTPathExpression)
	if !ok {
		return nil, false
	}

	itemPath := lq.pathNames(pe)
	switch {
	case len(itemPath) >= 2 && len(path) >= len(itemPath) && samePath(itemPath, path[:len(itemPath)]):
		return append([]string{outName}, path[len(itemPath):]...), true
	case len(itemPath) >= 1 && !hasJoin && len(path)-1 >= len(itemPath) && samePath(itemPath, path[1:1+len(itemPath)]):
		return append([]string{outName}, path[1+len(itemPath):]...), true
	default:
		return nil, false
	}
}

func (lq *lastQuery) matchStar(list googlesql.ASTNode, path []string, hasJoin bool) ([]string, bool) {
	sl := selectListNode(list)
	if sl == nil {
		return nil, false
	}

	dotStars, bareStars, matchedDot := lq.scanStars(sl, path, hasJoin)
	if dotStars < 0 {
		return nil, false
	}

	if hasJoin {
		if dotStars == 1 && matchedDot {
			return path[1:], true
		}

		return nil, false
	}

	if bareStars > 0 || matchedDot {
		return path[1:], true
	}

	return nil, false
}

func (lq *lastQuery) scanStars(sl *googlesql.ASTSelectList, path []string, hasJoin bool) (dotStars, bareStars int, matchedDot bool) {
	for _, item := range children(sl) {
		for _, ic := range children(item) {
			switch e := ic.(type) {
			case *googlesql.ASTStar, *googlesql.ASTStarWithModifiers:
				if hasJoin || lq.starDropsCol(starModifiers(e), path[1]) {
					return -1, 0, false
				}

				bareStars++
			case *googlesql.ASTDotStar, *googlesql.ASTDotStarWithModifiers:
				dotStars++

				if dotStarMatches(lq, e, path[0]) && !lq.starDropsCol(starModifiers(e), path[1]) {
					matchedDot = true
				}
			}
		}
	}

	return dotStars, bareStars, matchedDot
}

func starModifiers(n googlesql.ASTNode) *googlesql.ASTStarModifiers {
	switch x := n.(type) {
	case *googlesql.ASTStarWithModifiers:
		m, _ := x.Modifiers()

		return m
	case *googlesql.ASTDotStarWithModifiers:
		m, _ := x.Modifiers()

		return m
	default:
		return nil
	}
}

func (lq *lastQuery) starDropsCol(mod *googlesql.ASTStarModifiers, col string) bool {
	if mod == nil {
		return false
	}

	if except, err := mod.ExceptList(); err == nil && except != nil {
		for _, c := range children(except) {
			if strings.EqualFold(lq.ident(c), col) {
				return true
			}
		}
	}

	for _, c := range children(mod) {
		if ri, ok := c.(*googlesql.ASTStarReplaceItem); ok {
			if al, err := ri.Alias(); err == nil && al != nil && strings.EqualFold(lq.ident(al), col) {
				return true
			}
		}
	}

	return false
}

func selectListNode(list googlesql.ASTNode) *googlesql.ASTSelectList {
	for _, c := range children(list) {
		if sl, ok := c.(*googlesql.ASTSelectList); ok {
			return sl
		}
	}

	return nil
}

func dotStarMatches(lq *lastQuery, ds googlesql.ASTNode, qualifier string) bool {
	for _, dc := range children(ds) {
		if pe, ok := dc.(*googlesql.ASTPathExpression); ok {
			if p := lq.pathNames(pe); len(p) == 1 && strings.EqualFold(p[0], qualifier) {
				return true
			}
		}
	}

	return false
}

func (lq *lastQuery) fromHasJoin() bool {
	if sel, ok := lq.expr.(*googlesql.ASTSelect); ok {
		return fromJoins(sel)
	}

	if fq, ok := lq.expr.(*googlesql.ASTFromQuery); ok {
		for _, c := range children(fq) {
			if from, ok := c.(*googlesql.ASTFromClause); ok {
				for _, t := range children(from) {
					if _, ok := t.(*googlesql.ASTJoin); ok {
						return true
					}
				}
			}
		}
	}

	return false
}

// isRange reports whether name is a range variable of the query's FROM:
// a table's alias or last name part, or an aliased subquery's alias.
func (lq *lastQuery) isRange(name string) bool {
	var from googlesql.ASTNode

	if lq.expr != nil {
		for _, c := range children(lq.expr) {
			if f, ok := c.(*googlesql.ASTFromClause); ok {
				from = f
			}
		}

		if f, ok := lq.expr.(*googlesql.ASTFromQuery); ok {
			from = f
		}
	}

	return from != nil && slices.ContainsFunc(lq.rangeNames(from), func(r string) bool { return strings.EqualFold(r, name) })
}

// rangeNames lists the range variables a FROM clause declares, through
// joins.
func (lq *lastQuery) rangeNames(n googlesql.ASTNode) []string {
	var out []string

	for _, c := range children(n) {
		switch t := c.(type) {
		case *googlesql.ASTFromClause, *googlesql.ASTJoin:
			out = append(out, lq.rangeNames(t)...)
		case *googlesql.ASTTablePathExpression, *googlesql.ASTTableSubquery:
			out = append(out, lq.rangeName(t))
		}
	}

	return out
}

// rangeName is one table expression's range variable: its alias, else a
// table path's last part.
func (lq *lastQuery) rangeName(t googlesql.ASTNode) string {
	name := ""

	for _, c := range children(t) {
		switch e := c.(type) {
		case *googlesql.ASTAlias:
			for _, id := range children(e) {
				return lq.ident(id)
			}
		case *googlesql.ASTPathExpression:
			if names := lq.pathNames(e); len(names) > 0 {
				name = names[len(names)-1]
			}
		}
	}

	return name
}
