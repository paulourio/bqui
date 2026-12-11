// Package temptables finds the temp tables a BigQuery script creates,
// with the GoogleSQL parser. It parses: call it off the main thread.
package temptables

import (
	"strings"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// Create is one CREATE TEMP TABLE statement.
type Create struct {
	Name   string // the declared name, unquoted
	Offset int    // the statement's byte offset in the parsed SQL
}

// Find lists sql's CREATE TEMP TABLE statements in source order, those
// nested in BEGIN…END, IF, CASE, LOOP, WHILE, REPEAT, FOR…IN and exception
// handlers included. Queries and expressions are not searched: a temp
// table is created only by a statement. It fails for SQL that does not
// parse or is over sqlorder.MaxSQLBytes.
func Find(sql string) ([]Create, error) {
	var out []Create

	err := sqlorder.ParseScript(sql, func(stmts []googlesql.ASTNode) {
		for _, st := range stmts {
			out = appendCreates(out, st)
		}
	})

	return out, err
}

// appendCreates appends n's temp table creations, searching script blocks.
func appendCreates(out []Create, n googlesql.ASTNode) []Create {
	switch n := n.(type) {
	case *googlesql.ASTCreateTableStatement:
		if !isTempCreate(n) {
			return out
		}

		if name, ok := lastName(n.Name()); ok {
			start, _ := sqlorder.Span(n)
			out = append(out, Create{Name: name, Offset: start})
		}

		return out
	case *googlesql.ASTQueryStatement:
		if ct := pipeCreateTable(n); ct != nil {
			return appendCreates(out, ct)
		}
	case *googlesql.ASTStatementList, *googlesql.ASTBeginEndBlock, *googlesql.ASTIfStatement,
		*googlesql.ASTElseifClauseList, *googlesql.ASTElseifClause, *googlesql.ASTCaseStatement,
		*googlesql.ASTWhenThenClauseList, *googlesql.ASTWhenThenClause, *googlesql.ASTWhileStatement,
		*googlesql.ASTRepeatStatement, *googlesql.ASTForInStatement, *googlesql.ASTLoopStatement,
		*googlesql.ASTExceptionHandlerList, *googlesql.ASTExceptionHandler:
		for _, c := range sqlorder.Children(n) {
			out = appendCreates(out, c)
		}
	}

	return out
}

// Target names the temp table sql's first statement creates (CREATE TEMP
// TABLE) or drops (DROP TABLE of a name without a dataset, or with
// _SESSION): what a script's child job ran. A permanent table is no
// target, even one with a temp table's name.
func Target(sql string) (string, bool) {
	var (
		name string
		ok   bool
	)

	_ = sqlorder.ParseScript(sql, func(stmts []googlesql.ASTNode) {
		if len(stmts) == 0 {
			return
		}

		switch st := stmts[0].(type) {
		case *googlesql.ASTCreateTableStatement:
			if isTempCreate(st) {
				name, ok = lastName(st.Name())
			}
		case *googlesql.ASTQueryStatement:
			if ct := pipeCreateTable(st); ct != nil && isTempCreate(ct) {
				name, ok = lastName(ct.Name())
			}
		case *googlesql.ASTDropStatement:
			if k, err := st.SchemaObjectKind(); err == nil && k == googlesql.SchemaObjectKindKTable && tempPath(st.Name()) {
				name, ok = lastName(st.Name())
			}
		}
	})

	return name, ok
}

func pipeCreateTable(qs *googlesql.ASTQueryStatement) *googlesql.ASTCreateTableStatement {
	for _, c := range sqlorder.Children(qs) {
		q, ok := c.(*googlesql.ASTQuery)
		if !ok {
			continue
		}

		for _, qc := range sqlorder.Children(q) {
			p, ok := qc.(*googlesql.ASTPipeCreateTable)
			if !ok {
				continue
			}

			for _, pc := range sqlorder.Children(p) {
				if ct, ok := pc.(*googlesql.ASTCreateTableStatement); ok {
					return ct
				}
			}
		}
	}

	return nil
}

func isTempCreate(st *googlesql.ASTCreateTableStatement) bool {
	if temp, err := st.IsTemp(); err == nil && temp {
		return true
	}

	return isSessionPath(st.Name())
}

func isSessionPath(p *googlesql.ASTPathExpression, err error) bool {
	if err != nil || p == nil {
		return false
	}

	names, err := p.ToIdentifierVector()
	if err != nil {
		return false
	}

	return len(names) == 2 && strings.EqualFold(names[0], "_SESSION")
}

// tempPath reports a path that can name a temp table: one name, or
// _SESSION.name.
func tempPath(p *googlesql.ASTPathExpression, err error) bool {
	if err != nil || p == nil {
		return false
	}

	names, err := p.ToIdentifierVector()
	if err != nil {
		return false
	}

	return len(names) == 1 || len(names) == 2 && strings.EqualFold(names[0], "_SESSION")
}

// lastName is a path's last identifier: a temp table's name (a script's
// temp tables take no dataset; _SESSION.name names a session's).
func lastName(p *googlesql.ASTPathExpression, err error) (string, bool) {
	if err != nil || p == nil {
		return "", false
	}

	id, err := p.LastName()
	if err != nil || id == nil {
		return "", false
	}

	s, err := id.GetAsString()

	return s, err == nil && s != ""
}
