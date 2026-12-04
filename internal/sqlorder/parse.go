package sqlorder

import (
	"fmt"
	"slices"
	"strings"

	"github.com/goccy/go-googlesql"
	"github.com/paulourio/bqlang"
	"github.com/paulourio/bqlang/extensions"
)

// MaxSQLBytes bounds the SQL that Analyze and Plan parse; longer SQL is
// "not sure" and gets no edit.
const MaxSQLBytes = 1 << 20

// RefusalError says why a query gets no ORDER BY edit; Reason completes
// "Query not changed: …".
type RefusalError struct{ Reason string }

func (r *RefusalError) Error() string { return r.Reason }

var (
	errTooLarge = &RefusalError{"the query is over 1 MiB"}
	errTemplate = &RefusalError{"the query has template tags"}
	errParse    = &RefusalError{"the query does not parse"}
	errControl  = &RefusalError{"the query is a script with control flow"}
	errNotQuery = &RefusalError{"the last statement is not a query"}
)

// lastQuery is the query of a script's last statement, split into the
// parts that decide its order. Its nodes belong to a parse that lives only
// for the withLast callback: nothing may keep them after it returns.
type lastQuery struct {
	sql string

	start, end int               // the query's bytes in sql
	expr       googlesql.ASTNode // SELECT, FROM, a set operation, (…)
	orderBy    *googlesql.ASTOrderBy
	limit      *googlesql.ASTLimitOffset
	pipes      []googlesql.ASTNode // |> operators, in order
}

// withLast parses sql and calls fn with its last statement's query, when
// that statement surely produced the result: a query, after no control
// flow. It returns fn's error, or a *RefusalError when there is no such
// query.
//
// The parse runs under bqlang's process-wide WASM lock, shared with the
// embedded bqpls, and bqlang reclaims its C++ arena afterwards
// (bqlang.ParseScriptLocked). fn therefore must not keep lq or its nodes,
// and must not parse: the lock is not reentrant.
func withLast(sql string, fn func(lq *lastQuery) error) error {
	if len(sql) > MaxSQLBytes {
		return errTooLarge
	}

	if els, err := extensions.ExtractTemplateElements(sql); err != nil || len(els) > 0 {
		return errTemplate
	}

	var called error

	err := bqlang.ParseScriptLocked(sql, func(out *googlesql.ParserOutput) error {
		lq, err := lastOf(sql, out)
		if err == nil {
			err = fn(lq)
		}

		called = err

		return err
	})
	if called != nil {
		return called
	}

	if err != nil {
		return errParse
	}

	return nil
}

// lastOf finds the last statement's query in the parse of sql.
func lastOf(sql string, out *googlesql.ParserOutput) (*lastQuery, error) {
	script, err := out.Script()
	if err != nil || script == nil {
		return nil, errParse
	}

	var stmts []googlesql.ASTNode

	for _, c := range children(script) {
		if _, ok := c.(*googlesql.ASTStatementList); ok {
			stmts = children(c)
		}
	}

	if len(stmts) == 0 {
		return nil, errNotQuery
	}

	if slices.ContainsFunc(stmts, controlFlow) {
		return nil, errControl
	}

	qs, ok := stmts[len(stmts)-1].(*googlesql.ASTQueryStatement)
	if !ok {
		return nil, errNotQuery
	}

	lq := &lastQuery{sql: sql}

	for _, c := range children(qs) {
		if q, ok := c.(*googlesql.ASTQuery); ok {
			lq.start, lq.end = span(q)
			lq.split(q)
		}
	}

	if lq.expr == nil {
		return nil, errNotQuery
	}

	return lq, nil
}

// split sorts the query's children into its parts.
func (lq *lastQuery) split(q *googlesql.ASTQuery) {
	for _, c := range children(q) {
		switch n := c.(type) {
		case *googlesql.ASTWithClause:
		case *googlesql.ASTOrderBy:
			lq.orderBy = n
		case *googlesql.ASTLimitOffset:
			lq.limit = n
		default:
			if pipe(c) {
				lq.pipes = append(lq.pipes, c)
			} else if lq.expr == nil {
				lq.expr = c
			}
		}
	}
}

// pipe reports whether n is a |> operator: every one is an ASTPipe… node.
func pipe(n googlesql.ASTNode) bool {
	return strings.HasPrefix(fmt.Sprintf("%T", n), "*googlesql.ASTPipe")
}

// controlFlow reports a top-level statement after which bqui cannot be
// sure which statement produced the result. DECLARE and SET are script
// statements but not control flow.
func controlFlow(st googlesql.ASTNode) bool {
	switch st.(type) {
	case *googlesql.ASTVariableDeclaration, *googlesql.ASTSingleAssignment, *googlesql.ASTAssignmentFromStruct:
		return false
	case *googlesql.ASTCallStatement, *googlesql.ASTExecuteImmediateStatement:
		return true
	}

	script, err := st.IsScriptStatement()

	return err != nil || script
}

// children lists n's child nodes.
func children(n googlesql.ASTNode) []googlesql.ASTNode {
	k, err := n.NumChildren()
	if err != nil {
		return nil
	}

	out := make([]googlesql.ASTNode, 0, k)

	for i := range k {
		if c, err := n.Child(i); err == nil && c != nil {
			out = append(out, c)
		}
	}

	return out
}

// span is n's byte range in the parsed SQL.
func span(n googlesql.ASTNode) (start, end int) {
	return startOf(n), endOf(n)
}

// startOf is where n starts in the parsed SQL. Each location accessor
// crosses into the parser, so a caller that needs one end asks for it
// alone.
func startOf(n googlesql.ASTNode) int {
	if s, err := n.StartLocation(); err == nil {
		if o, err := s.GetByteOffset(); err == nil {
			return int(o)
		}
	}

	return 0
}

// endOf is where n ends in the parsed SQL.
func endOf(n googlesql.ASTNode) int {
	if e, err := n.EndLocation(); err == nil {
		if o, err := e.GetByteOffset(); err == nil {
			return int(o)
		}
	}

	return 0
}

// text is n's source text.
func (lq *lastQuery) text(n googlesql.ASTNode) string {
	s, e := span(n)

	return lq.sql[s:e]
}
