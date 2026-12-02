package sqlorder

import (
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"
)

var (
	errUnnamed  = &RefusalError{"the column has no name in the query"}
	errStarJoin = &RefusalError{"the query selects * from a join, where names can clash"}
)

// checkNamed refuses an edit whose column the query does not name: the
// edit writes the column's name, so it must be an output name of the
// step that produced the result's columns. An unaliased expression (that
// BigQuery calls f0_) has none, and * over a join can clash. When bqui
// cannot list the names (a set operation, a pipe step that adds or
// renames columns), the edit goes ahead.
func (lq *lastQuery) checkNamed(name string) error {
	list, hasJoin := lq.namingList()
	if list == nil {
		return nil
	}

	names, star := lq.outputNames(list)

	for _, n := range names {
		if strings.EqualFold(n, name) {
			return nil
		}
	}

	switch {
	case star && hasJoin:
		return errStarJoin
	case star:
		return nil // a table's columns: unknown here, and unique
	default:
		return errUnnamed
	}
}

// namingList finds the select list that names the result's columns: the
// last |> SELECT or |> AGGREGATE, looking through steps that keep the
// columns, or the classic SELECT. hasJoin reports a join in that SELECT's
// FROM. nil: bqui cannot tell.
func (lq *lastQuery) namingList() (list googlesql.ASTNode, hasJoin bool) {
	for _, n := range slices.Backward(lq.pipes) {
		switch p := n.(type) {
		case *googlesql.ASTPipeWhere, *googlesql.ASTPipeOrderBy, *googlesql.ASTPipeLimitOffset:
			continue
		case *googlesql.ASTPipeSelect, *googlesql.ASTPipeAggregate:
			for _, c := range children(p) {
				if sel, ok := c.(*googlesql.ASTSelect); ok {
					return sel, false
				}
			}

			return nil, false
		default:
			return nil, false
		}
	}

	sel, ok := lq.expr.(*googlesql.ASTSelect)
	if !ok {
		return nil, false
	}

	return sel, fromJoins(sel)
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
// item's alias, else its path's last name; group keys too. star reports
// a * item, whose names are not listed.
func (lq *lastQuery) outputNames(sel googlesql.ASTNode) (names []string, star bool) {
	for _, c := range children(sel) {
		switch n := c.(type) {
		case *googlesql.ASTSelectList:
			for _, item := range children(n) {
				name, isStar := lq.itemName(item)
				star = star || isStar

				if name != "" {
					names = append(names, name)
				}
			}
		case *googlesql.ASTGroupBy:
			for _, item := range children(n) {
				if name, _ := lq.itemName(item); name != "" {
					names = append(names, name)
				}
			}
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
				return identName(lq.text(id)), false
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
