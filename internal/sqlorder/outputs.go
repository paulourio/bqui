package sqlorder

import (
	"regexp"
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// anonName matches the names BigQuery gives unaliased expressions (f0_,
// f1_, …).
var anonName = regexp.MustCompile(`^f[0-9]+_$`)

// keyFor decides how an edit names the clicked column: by name (ord 0)
// when the query surely returns exactly one column of that name, else by
// its 1-based position when the caller knows it (ordinal) and the column
// is top-level. When neither is safe it returns the reason: an unaliased
// expression (that BigQuery calls f0_) has no name, duplicate output
// names are ambiguous, * over a join can clash and * EXCEPT hides the
// name. When bqui cannot list the names (a set operation, a pipe step
// that renames columns) and has no ordinal, the edit goes ahead by name.
func (lq *lastQuery) keyFor(path []string, ordinal int) (ord int, err error) {
	o := lq.outputs()

	sure, err := lq.nameStatus(o, path[0])
	if sure {
		return 0, nil
	}

	// A listed SELECT has as many columns as items.
	inRange := !o.known || o.star || ordinal <= len(o.names)+o.unnamed

	// A value table (SELECT AS VALUE, AS STRUCT) has no columns to number.
	if ordinal > 0 && len(path) == 1 && inRange && !lq.isValueTable() {
		return ordinal, nil
	}

	return 0, err
}

// checkNamed refuses an edit whose column the query surely does not name
// uniquely (keyFor without an ordinal).
func (lq *lastQuery) checkNamed(name string) error {
	_, err := lq.keyFor([]string{name}, 0)

	return err
}

// nameStatus reports whether the query surely returns exactly one column
// called name (sure), or why it surely does not (err). Neither: bqui
// cannot tell.
func (lq *lastQuery) nameStatus(o outputs, name string) (sure bool, err error) {
	if !o.known {
		return false, nil
	}

	matches := 0

	for _, n := range o.names {
		if strings.EqualFold(n, name) {
			matches++
		}
	}

	switch {
	case matches > 1:
		return false, errAmbiguous
	case o.star && o.join:
		return false, errStarJoin
	case matches == 1:
		// A * can bring a second column of that name, unless it drops it.
		return !o.star || lq.starsExcept(o.stars, name), nil
	case !o.star:
		return false, errUnnamed
	case lq.starsExcept(o.stars, name):
		return false, errHidden
	case anonName.MatchString(name):
		// f0_ is most likely an unaliased expression, here or in a subquery or
		// CTE the * reads: its name works in no ORDER BY.
		return false, errUnnamed
	default:
		return true, nil // a table's columns: unknown here, and unique
	}
}

// outputs is what bqui can read of a query's output column names.
type outputs struct {
	known   bool     // false: a step whose columns bqui cannot list
	names   []string // the names the query writes (aliases, paths)
	unnamed int      // the unaliased expressions among the columns
	star    bool     // a * (or a pipe JOIN) adds columns not listed
	join    bool     // those columns may come from more than one table
	stars   []googlesql.ASTNode
}

// outputs reads the result's column names: from the last |> SELECT or
// |> AGGREGATE, or the classic SELECT (a FROM query reads as SELECT *),
// with the |> EXTEND and |> JOIN steps after it.
func (lq *lastQuery) outputs() outputs {
	var o outputs

	for i, n := range slices.Backward(lq.pipes) {
		switch p := n.(type) {
		case *googlesql.ASTPipeWhere, *googlesql.ASTPipeOrderBy, *googlesql.ASTPipeLimitOffset:
		case *googlesql.ASTPipeExtend:
			if sel := selectChild(p); sel != nil {
				lq.addItems(&o, sel, false)
			}
		case *googlesql.ASTPipeJoin:
			o.star, o.join = true, true
		case *googlesql.ASTPipeSelect:
			sel := selectChild(p)
			if sel == nil {
				return outputs{}
			}

			lq.addItems(&o, sel, false)
			o.join = o.join || (len(o.stars) > 0 && lq.inputJoins(i))
			o.known = true

			return o
		case *googlesql.ASTPipeAggregate:
			sel := selectChild(p)
			if sel == nil {
				return outputs{}
			}

			lq.addItems(&o, sel, true)
			o.known = true

			return o
		default:
			return outputs{}
		}
	}

	if sel := firstSelect(lq.expr); sel != nil {
		lq.addItems(&o, sel, false)
		o.join = o.join || (len(o.stars) > 0 && fromJoins(sel))
		o.known = true

		return o
	}

	if _, ok := lq.expr.(*googlesql.ASTFromQuery); ok {
		o.star = true
		o.join = o.join || lq.fromHasJoin()
		o.known = true

		return o
	}

	return outputs{}
}

// addItems adds a SELECT's items to o, and an AGGREGATE's group keys
// when includeGroupBy.
func (lq *lastQuery) addItems(o *outputs, sel googlesql.ASTNode, includeGroupBy bool) {
	for _, c := range sqlast.Children(sel) {
		_, isList := c.(*googlesql.ASTSelectList)
		_, isGroup := c.(*googlesql.ASTGroupBy)

		if !isList && (!isGroup || !includeGroupBy) {
			continue
		}

		for _, item := range sqlast.Children(c) {
			name, star := lq.itemName(item)

			switch {
			case star:
				o.star = true
				o.stars = append(o.stars, item)
			case name == "":
				o.unnamed++
			default:
				o.names = append(o.names, name)
			}
		}
	}
}

// starsExcept reports whether every * item drops name with EXCEPT.
func (lq *lastQuery) starsExcept(stars []googlesql.ASTNode, name string) bool {
	if len(stars) == 0 {
		return false
	}

	for _, item := range stars {
		dropped := false

		for _, c := range sqlast.Children(item) {
			if mod := starModifiers(c); mod != nil && lq.exceptsCol(mod, name) {
				dropped = true
			}
		}

		if !dropped {
			return false
		}
	}

	return true
}

// inputJoins reports a join in the input of pipe step i: in the query's
// FROM or in an earlier |> JOIN.
func (lq *lastQuery) inputJoins(i int) bool {
	for _, p := range lq.pipes[:i] {
		if _, ok := p.(*googlesql.ASTPipeJoin); ok {
			return true
		}
	}

	return lq.fromHasJoin()
}

// selectChild is a pipe step's ASTSelect, or nil.
func selectChild(p googlesql.ASTNode) *googlesql.ASTSelect {
	for _, c := range sqlast.Children(p) {
		if sel, ok := c.(*googlesql.ASTSelect); ok {
			return sel
		}
	}

	return nil
}

// exceptsCol reports whether a * modifier's EXCEPT list names col.
func (lq *lastQuery) exceptsCol(mod *googlesql.ASTStarModifiers, col string) bool {
	if except, err := mod.ExceptList(); err == nil && except != nil {
		for _, c := range sqlast.Children(except) {
			if strings.EqualFold(lq.ident(c), col) {
				return true
			}
		}
	}

	return false
}

// fromClauseJoins reports a join, bare or parenthesized, in a FROM
// clause.
func fromClauseJoins(from googlesql.ASTNode) bool {
	for _, t := range sqlast.Children(from) {
		switch t.(type) {
		case *googlesql.ASTJoin, *googlesql.ASTParenthesizedJoin:
			return true
		}
	}

	return false
}

// maxExprDepth bounds the walk of an ORDER BY expression's nodes.
const maxExprDepth = 64

// rangeRefsAfterPipe reports whether expr names something a pipe step
// appended after the query would not see: a classic SELECT's FROM names
// end with it, and so do a FROM query's after its first |> SELECT or |>
// AGGREGATE. When the query's output columns are all listed, every name
// whose head is no output column counts (o.created_at, a column the
// SELECT does not project); after a *, only a FROM range variable does
// (o, u in UNNEST(…) AS u). Function names and types are no names here.
// A walk deeper than maxExprDepth counts as one.
func (lq *lastQuery) rangeRefsAfterPipe(expr googlesql.ASTNode) bool {
	if expr == nil {
		return false
	}

	_, fromQuery := lq.expr.(*googlesql.ASTFromQuery)

	scoped := fromQuery && !slices.ContainsFunc(lq.pipes, func(p googlesql.ASTNode) bool {
		switch p.(type) {
		case *googlesql.ASTPipeSelect, *googlesql.ASTPipeAggregate:
			return true
		}

		return false
	})
	if scoped {
		return false
	}

	o := lq.outputs()
	listed := o.known && !o.star

	outOfScope := func(p []string, sub bool) bool {
		isOutput := slices.ContainsFunc(o.names, func(n string) bool { return strings.EqualFold(n, p[0]) })
		if isOutput || len(p) == 1 && dateParts[strings.ToUpper(p[0])] {
			return false
		}

		// Inside a subquery a bare name may be one of its own tables'
		// columns: only the query's range variables surely are not.
		return listed && !sub || lq.isRange(p[0])
	}

	return lq.anyName(expr, 0, exprScope{}, outOfScope)
}

// exprScope is what an expression binds around a name: the names its
// lambdas and subqueries declare, and whether the name is inside a
// subquery.
type exprScope struct {
	bound []string // lower case
	sub   bool
}

func (s exprScope) binds(name string) bool { return slices.Contains(s.bound, strings.ToLower(name)) }

// with is s with names bound too.
func (s exprScope) with(names []string, sub bool) exprScope {
	bound := slices.Clip(s.bound)
	for _, n := range names {
		bound = append(bound, strings.ToLower(n))
	}

	return exprScope{bound: bound, sub: s.sub || sub}
}

// anyName reports whether some name in n (no function name, type, or
// name n binds itself) is one bad reports; past maxExprDepth it reports
// true.
func (lq *lastQuery) anyName(n googlesql.ASTNode, depth int, sc exprScope, bad func(p []string, sub bool) bool) bool {
	if depth > maxExprDepth {
		return true
	}

	kids := argKids(n)

	switch x := n.(type) {
	case *googlesql.ASTPathExpression:
		p := lq.pathNames(x)

		return len(p) > 0 && !sc.binds(p[0]) && bad(p, sc.sub)
	case *googlesql.ASTLambda: // x -> body, (x, y) -> body
		if len(kids) < 2 {
			return false
		}

		sc = sc.with(lq.lambdaArgs(kids[0]), false)
		kids = kids[len(kids)-1:]
	case *googlesql.ASTQuery: // ARRAY(SELECT e FROM UNNEST(arr) AS e)
		sc = sc.with(lq.declared(x, depth), true)
	}

	if isType(n) {
		return false
	}

	return slices.ContainsFunc(kids, func(c googlesql.ASTNode) bool { return lq.anyName(c, depth+1, sc, bad) })
}

// lambdaArgs are a lambda's argument names: x, or (x, y).
func (lq *lastQuery) lambdaArgs(args googlesql.ASTNode) []string {
	list := []googlesql.ASTNode{args}
	if _, many := args.(*googlesql.ASTStructConstructorWithParens); many {
		list = sqlast.Children(args)
	}

	var out []string

	for _, a := range list {
		if pe, ok := a.(*googlesql.ASTPathExpression); ok {
			if p := lq.pathNames(pe); len(p) == 1 {
				out = append(out, p[0])
			}
		}
	}

	return out
}

// declared lists the names a subquery declares: its aliases (AS e, AS
// x) and its tables' range names, to maxExprDepth levels.
func (lq *lastQuery) declared(n googlesql.ASTNode, depth int) []string {
	var out []string

	var walk func(n googlesql.ASTNode, d int)

	walk = func(n googlesql.ASTNode, d int) {
		if d > maxExprDepth {
			return
		}

		switch x := n.(type) {
		case *googlesql.ASTAlias:
			for _, id := range sqlast.Children(x) {
				out = append(out, lq.ident(id))
			}
		case *googlesql.ASTTablePathExpression:
			if name := lq.rangeName(x); name != "" {
				out = append(out, name)
			}
		}

		for _, c := range sqlast.Children(n) {
			walk(c, d+1)
		}
	}

	walk(n, depth)

	return out
}

// argKids are n's children without a function call's name.
func argKids(n googlesql.ASTNode) []googlesql.ASTNode {
	kids := sqlast.Children(n)

	switch n.(type) {
	case *googlesql.ASTFunctionCall, *googlesql.ASTAnalyticFunctionCall:
		if len(kids) > 0 {
			if _, named := kids[0].(*googlesql.ASTPathExpression); named {
				return kids[1:]
			}
		}
	}

	return kids
}

// dateParts are the date parts functions take as bare names
// (DATE_TRUNC(d, MONTH)), which name no column.
var dateParts = map[string]bool{
	"NANOSECOND": true, "MICROSECOND": true, "MILLISECOND": true, "SECOND": true, "MINUTE": true, "HOUR": true,
	"DAY": true, "DAYOFWEEK": true, "DAYOFYEAR": true, "WEEK": true, "ISOWEEK": true, "MONTH": true,
	"QUARTER": true, "YEAR": true, "ISOYEAR": true, "DATE": true, "TIME": true, "DATETIME": true,
	// WEEK(MONDAY): the week's first day.
	"SUNDAY": true, "MONDAY": true, "TUESDAY": true, "WEDNESDAY": true, "THURSDAY": true, "FRIDAY": true,
	"SATURDAY": true,
}

// isType reports a type node (INT64 in CAST(x AS INT64)).
func isType(n googlesql.ASTNode) bool {
	ok, err := n.IsType()

	return ok && err == nil
}

// collapseDotted reads a path the grid split on dots back as the one
// quoted identifier the query names (SELECT `a.b`), when the query's
// output lists that dotted name and not its first part.
func (lq *lastQuery) collapseDotted(path []string) []string {
	if len(path) < 2 {
		return path
	}

	o := lq.outputs()
	dotted := strings.Join(path, ".")
	hasDotted, hasHead := false, false

	for _, n := range o.names {
		hasDotted = hasDotted || strings.EqualFold(n, dotted)
		hasHead = hasHead || strings.EqualFold(n, path[0])
	}

	if hasDotted && !hasHead {
		return []string{dotted}
	}

	return path
}
