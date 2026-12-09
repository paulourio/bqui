package sqlmap

import (
	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// dml indexes a statement other than a query: its target and the queries
// and conditions it holds, in one block of its own.
func (w *walker) dml(n node) {
	b := w.newBlock(-1, w.span(n), false)

	// MERGE, UPDATE and DELETE read their target; CREATE … AS and
	// INSERT do not.
	reads := false

	switch n.(type) {
	case *googlesql.ASTMergeStatement, *googlesql.ASTUpdateStatement, *googlesql.ASTDeleteStatement:
		reads = true
	}

	target := int32(-1)

	for _, c := range sqlorder.Children(n) {
		switch x := c.(type) {
		case *googlesql.ASTPathExpression:
			if w.d.Target.Path == nil {
				target = w.target(x, b, reads)
			}
		case *googlesql.ASTAlias:
			if target >= 0 {
				w.d.Sources[target].Alias, _ = x.GetAsString()
			}
		case *googlesql.ASTQuery:
			w.query(x, b, -1, true)
		case *googlesql.ASTFromClause:
			w.from(x, b)
		case *googlesql.ASTTablePathExpression, *googlesql.ASTTableSubquery, *googlesql.ASTJoin:
			w.tableExpr(x, b)
		case *googlesql.ASTWhereClause:
			w.clausePreds(x, b, InWhere)
		case *googlesql.ASTBinaryExpression, *googlesql.ASTAndExpr:
			w.mergeOn(x, b)
		default:
			w.expr(c, b, InOther)
		}
	}
}

// target records the statement's target path; a target the statement
// reads is also a source of its block.
func (w *walker) target(pe *googlesql.ASTPathExpression, b int32, reads bool) int32 {
	names := w.names(pe)
	if len(names) == 0 {
		return -1
	}

	w.d.Target = Target{Path: names, Span: w.span(pe)}

	if !reads {
		return -1
	}

	return w.addSource(Source{Kind: SrcTable, Block: b, Path: names, Alias: names[len(names)-1], Span: w.span(pe), Def: -1, Elem: -1})
}

// mergeOn records MERGE's ON condition as a join.
func (w *walker) mergeOn(cond node, b int32) {
	j := Join{Block: b, Span: w.span(cond), Type: JoinInner}
	w.onCond(cond, b, &j)
	w.d.Joins = append(w.d.Joins, j)
}
