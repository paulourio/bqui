package sqlmap

import (
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// expr indexes an expression's references, calls and subqueries.
func (w *walker) expr(n node, b int32, cl Clause) {
	if n == nil || !w.enter() {
		return
	}
	defer w.leave()

	switch x := n.(type) {
	case *googlesql.ASTPathExpression:
		w.ref(x, b, cl)
	case *googlesql.ASTFunctionCall:
		w.call(x, b, cl, nil)
	case *googlesql.ASTExtractExpression:
		// Its first child is a date part, possibly WEEK(weekday).
		for i, arg := range sqlorder.Children(x) {
			if i > 0 {
				w.expr(arg, b, cl)
			}
		}
	case *googlesql.ASTCastExpression:
		w.cast(x, b, cl)
	case *googlesql.ASTAnalyticFunctionCall:
		w.analytic(x, b, cl)
	case *googlesql.ASTQuery:
		w.query(x, b, b, false)
	case *googlesql.ASTLambda:
		w.lambda(x, b, cl)
	case *googlesql.ASTDotStar, *googlesql.ASTStar, *googlesql.ASTIdentifier:
		// No column references of their own.
	case *googlesql.ASTNamedArgument, *googlesql.ASTDotIdentifier, *googlesql.ASTIntervalExpr:
		w.exprKids(n, b, cl, 1)
	default:
		if isType(n) {
			return
		}

		w.exprKids(n, b, cl, -1)
	}
}

// lambda walks a lambda's body (x -> body, (x, y) -> body); its
// arguments' names are no column references there.
func (w *walker) lambda(l *googlesql.ASTLambda, b int32, cl Clause) {
	kids := sqlorder.Children(l)
	if len(kids) < 2 {
		return
	}

	saved := len(w.lambdaArgs)

	args := []node{kids[0]}
	if _, list := kids[0].(*googlesql.ASTStructConstructorWithParens); list {
		args = sqlorder.Children(kids[0])
	}

	for _, a := range args {
		if pe, ok := a.(*googlesql.ASTPathExpression); ok {
			if names := w.names(pe); len(names) == 1 {
				w.lambdaArgs = append(w.lambdaArgs, names[0])
			}
		}
	}

	w.expr(kids[len(kids)-1], b, cl)
	w.lambdaArgs = w.lambdaArgs[:saved]
}

// exprKids walks n's children; a positive limit walks only the first
// ones, or the last one for ASTNamedArgument (its value).
func (w *walker) exprKids(n node, b int32, cl Clause, limit int) {
	kids := sqlorder.Children(n)

	if _, named := n.(*googlesql.ASTNamedArgument); named && len(kids) > 0 {
		kids = kids[len(kids)-1:]
	} else if limit > 0 && len(kids) > limit {
		kids = kids[:limit]
	}

	for _, c := range kids {
		w.expr(c, b, cl)
	}
}

func isType(n node) bool {
	ok, err := n.IsType()

	return ok && err == nil
}

// isLambdaArg reports whether name is an argument of a lambda being
// walked.
func (w *walker) isLambdaArg(name string) bool {
	return slices.ContainsFunc(w.lambdaArgs, func(a string) bool { return strings.EqualFold(a, name) })
}

// quotedDotted is a path's name when it is one quoted identifier holding
// dots (n names) in a clause where it may name a select item; it reads
// the identifier only then.
func (w *walker) quotedDotted(pe *googlesql.ASTPathExpression, n int, aliasClause bool) (string, bool) {
	if n < 2 || !aliasClause {
		return "", false
	}

	return w.oneIdent(pe)
}

// ref records a column reference.
func (w *walker) ref(pe *googlesql.ASTPathExpression, b int32, cl Clause) {
	names := w.names(pe)
	if len(names) == 0 || len(w.lambdaArgs) > 0 && w.isLambdaArg(names[0]) {
		return
	}

	r := Ref{scope: w.scopeSize(b), Block: b, Src: -1, Span: w.span(pe), Clause: cl}

	aliasClause := cl == InGroup || cl == InHaving || cl == InQualify || cl == InOrder

	// A quoted dotted name (`t.word_count`) that a select item is called
	// is that item, not a path.
	if one, ok := w.quotedDotted(pe, len(names), aliasClause); ok && w.isItemName(b, one) {
		r.Col, r.Alias = strings.ToLower(one), true
		w.d.Refs = append(w.d.Refs, r)
		w.collect(r.Path())

		return
	}

	if len(names) > 1 {
		if s, ok := w.rangeVar(names[0], b); ok {
			r.Src, r.Qual, names = s, names[0], names[1:]
		}
	} else if _, ok := w.rangeVar(names[0], b); ok {
		return // a whole range variable (a row or an array element)
	}

	r.Col = strings.ToLower(names[0])
	r.Field = strings.ToLower(strings.Join(names[1:], "."))

	if aliasClause {
		r.Alias = r.Qual == "" && w.isItemName(b, r.Col)
	}

	w.d.Refs = append(w.d.Refs, r)
	w.collect(r.Path())
}

// aggregates are the SQL aggregate functions, by upper-case name.
var aggregates = map[string]bool{
	"ANY_VALUE": true, "ARRAY_AGG": true, "ARRAY_CONCAT_AGG": true, "AVG": true,
	"BIT_AND": true, "BIT_OR": true, "BIT_XOR": true, "COUNT": true, "COUNTIF": true,
	"GROUPING": true, "LOGICAL_AND": true, "LOGICAL_OR": true, "MAX": true, "MAX_BY": true,
	"MIN": true, "MIN_BY": true, "STRING_AGG": true, "SUM": true,
	"APPROX_COUNT_DISTINCT": true, "APPROX_QUANTILES": true, "APPROX_TOP_COUNT": true,
	"APPROX_TOP_SUM": true, "CORR": true, "COVAR_POP": true, "COVAR_SAMP": true,
	"STDDEV": true, "STDDEV_POP": true, "STDDEV_SAMP": true, "VARIANCE": true,
	"VAR_POP": true, "VAR_SAMP": true,
}

// datePartArg returns the zero-based position of a built-in's date part.
func datePartArg(name string) int {
	switch name {
	case "DATE_TRUNC", "DATETIME_TRUNC", "TIME_TRUNC", "TIMESTAMP_TRUNC", "LAST_DAY":
		return 1
	case "DATE_DIFF", "DATETIME_DIFF", "TIME_DIFF", "TIMESTAMP_DIFF":
		return 2
	}

	return -1
}

// call records a function call and returns its index in Doc.Calls. win
// is set for the function of an analytic call.
func (w *walker) call(fc *googlesql.ASTFunctionCall, b int32, cl Clause, win *Window) int {
	kids := sqlorder.Children(fc)
	if len(kids) == 0 {
		return -1
	}

	c := Call{Block: b, Span: w.span(fc), PlainArgs: true}

	part := -1

	if pe, ok := kids[0].(*googlesql.ASTPathExpression); ok {
		names := w.names(pe)
		c.Name = strings.ToUpper(names[len(names)-1])
		c.Safe = len(names) == 2 && strings.EqualFold(names[0], "SAFE")
		if len(names) == 1 || c.Safe {
			c.Agg = win == nil && aggregates[c.Name]
			part = datePartArg(c.Name)
		}
	}

	c.Distinct, _ = fc.Distinct()

	w.push()

	for i, k := range kids[1:] {
		if i == part {
			continue
		}

		w.callArg(&c, k, b, cl)
	}

	c.Args = w.pop()

	if c.Agg && b >= 0 {
		w.d.Blocks[b].HasAgg = true
	}

	w.d.Calls = append(w.d.Calls, c)

	return len(w.d.Calls) - 1
}

// cast indexes a CAST or SAFE_CAST expression; only SAFE_CAST is
// recorded as a Call so plain CAST stays unboxed.
func (w *walker) cast(x *googlesql.ASTCastExpression, b int32, cl Clause) {
	safe, err := x.IsSafeCast()
	ex, exErr := x.Expr()

	if exErr != nil || ex == nil {
		w.exprKids(x, b, cl, -1)

		return
	}

	if err != nil || !safe {
		w.expr(ex, b, cl)

		return
	}

	w.push()
	w.expr(ex, b, cl)
	args := w.pop()

	_, plain := ex.(*googlesql.ASTPathExpression)
	if !plain {
		_, plain = w.literal(ex)
	}

	w.d.Calls = append(w.d.Calls, Call{
		Block:     b,
		Name:      "SAFE_CAST",
		Safe:      true,
		Span:      w.span(x),
		Args:      args,
		PlainArgs: plain,
	})
}

// callArg indexes one argument or modifier of a call.
func (w *walker) callArg(c *Call, k node, b int32, cl Clause) {
	switch x := k.(type) {
	case *googlesql.ASTStar:
		w.collect("*")
	case *googlesql.ASTOrderBy:
		c.OrderDir = []bool{}

		for _, oe := range sqlorder.Children(x) {
			if o, ok := oe.(*googlesql.ASTOrderingExpression); ok {
				desc, _ := o.Descending()
				c.OrderDir = append(c.OrderDir, desc)
				w.exprKids(o, b, cl, 1)
			}
		}
	case *googlesql.ASTLimitOffset:
		for _, l := range sqlorder.Children(x) {
			if _, ok := l.(*googlesql.ASTLimit); ok {
				c.LimitLit, _ = w.literal(firstKid(l))
			}
		}
	case *googlesql.ASTPathExpression:
		w.ref(x, b, cl)
	case *googlesql.ASTHint:
	default:
		if v, ok := w.literal(k); ok {
			c.Lits = append(c.Lits, v)

			return
		}

		c.PlainArgs = false
		w.expr(k, b, cl)
	}
}

// analytic records an analytic call with its window.
func (w *walker) analytic(ac *googlesql.ASTAnalyticFunctionCall, b int32, cl Clause) {
	var (
		fc *googlesql.ASTFunctionCall
		ws node
	)

	for _, c := range sqlorder.Children(ac) {
		switch x := c.(type) {
		case *googlesql.ASTFunctionCall:
			fc = x
		case *googlesql.ASTWindowSpecification:
			ws = x
		}
	}

	if fc == nil {
		w.exprKids(ac, b, cl, -1)

		return
	}

	win := &Window{OrderDir: []bool{}}
	i := w.call(fc, b, cl, win)

	if ws != nil {
		w.window(ws, b, win)
	}

	if i >= 0 {
		w.d.Calls[i].Window = win
		w.d.Calls[i].Span = w.span(ac)
	}
}

// window indexes an OVER clause's PARTITION BY and ORDER BY.
func (w *walker) window(ws node, b int32, win *Window) {
	for _, c := range sqlorder.Children(ws) {
		switch c.(type) {
		case *googlesql.ASTPartitionBy:
			for _, e := range sqlorder.Children(c) {
				w.push()
				w.expr(e, b, InWindow)
				win.PartArgs = append(win.PartArgs, w.pop())
			}

			win.PartN = len(win.PartArgs)
		case *googlesql.ASTOrderBy:
			for _, oe := range sqlorder.Children(c) {
				o, ok := oe.(*googlesql.ASTOrderingExpression)
				if !ok {
					continue
				}

				desc, _ := o.Descending()
				win.OrderDir = append(win.OrderDir, desc)

				w.push()
				w.exprKids(o, b, InWindow, 1)
				win.OrderArgs = append(win.OrderArgs, w.pop())
			}
		}
	}
}

// preds records the conjuncts of a condition.
func (w *walker) preds(cond node, b int32, cl Clause) {
	if !w.enter() {
		return
	}
	defer w.leave()

	if _, ok := cond.(*googlesql.ASTAndExpr); ok {
		for _, c := range sqlorder.Children(cond) {
			w.pred(c, b, cl)
		}

		return
	}

	w.pred(cond, b, cl)
}

// pred records one conjunct.
func (w *walker) pred(c node, b int32, cl Clause) {
	p := Pred{Block: b, Span: w.span(c), Clause: cl}
	p.Op, p.Lits, p.TwoCols = w.classify(c)

	w.push()
	w.expr(c, b, cl)
	p.Cols = w.pop()

	w.d.Preds = append(w.d.Preds, p)
}

// comparisons maps SQL comparison operators to Op.
var comparisons = map[string]Op{
	"=": OpEq, "!=": OpNe, "<>": OpNe, "<": OpLt, "<=": OpLe, ">": OpGt, ">=": OpGe, "LIKE": OpLike,
}

// flipped is the operator with its operands swapped.
var flipped = map[Op]Op{OpLt: OpGt, OpLe: OpGe, OpGt: OpLt, OpGe: OpLe}

// classify finds a conjunct's operator, literal operands, and whether it
// directly compares two column paths.
func (w *walker) classify(c node) (Op, []string, bool) {
	switch x := c.(type) {
	case *googlesql.ASTBinaryExpression:
		return w.binary(x)
	case *googlesql.ASTBetweenExpression:
		if not, _ := x.IsNot(); not {
			return OpOther, nil, false
		}

		return OpBetween, w.lits(sqlorder.Children(x)[1:]), false
	case *googlesql.ASTInExpression:
		if not, _ := x.IsNot(); not {
			return OpOther, nil, false
		}

		for _, k := range sqlorder.Children(x) {
			if _, ok := k.(*googlesql.ASTInList); ok {
				return OpIn, w.lits(sqlorder.Children(k)), false
			}
		}
	case *googlesql.ASTFunctionCall:
		return OpCall, nil, false
	case *googlesql.ASTPathExpression:
		return OpBool, nil, false
	}

	return OpOther, nil, false
}

// lits are the normalized literals among nodes.
func (w *walker) lits(nodes []node) []string {
	var out []string

	for _, n := range nodes {
		if v, ok := w.literal(n); ok {
			out = append(out, v)
		}
	}

	return out
}

// binary classifies a comparison; a literal on the left flips it.
func (w *walker) binary(x *googlesql.ASTBinaryExpression) (Op, []string, bool) {
	kids := sqlorder.Children(x)
	if len(kids) != 2 {
		return OpOther, nil, false
	}

	sym, _ := x.GetSQLForOperator()
	not, _ := x.IsNot()
	lv, lok := w.literal(kids[0])
	rv, rok := w.literal(kids[1])

	if strings.EqualFold(sym, "IS") || strings.EqualFold(sym, "IS NOT") {
		if !rok || rv != "NULL" {
			return OpOther, nil, false
		}

		if not || strings.EqualFold(sym, "IS NOT") {
			return OpIsNotNull, nil, false
		}

		return OpIsNull, nil, false
	}

	op, ok := comparisons[strings.ToUpper(sym)]
	if !ok || not || (lok && rok) {
		return OpOther, nil, false
	}

	if lok {
		if f, ok := flipped[op]; ok {
			op = f
		}

		return op, []string{lv}, false
	}

	if !rok {
		_, lPath := kids[0].(*googlesql.ASTPathExpression)
		_, rPath := kids[1].(*googlesql.ASTPathExpression)

		return op, nil, lPath && rPath
	}

	return op, []string{rv}, false
}
