// Package sqlast is GoogleSQL script parsing and AST navigation shared by
// the analyzers (sqlorder, sqlmap, lineage, temptables): one bounded parse
// under bqlang's WASM lock, and the child and byte-offset accessors every
// walk uses.
package sqlast

import (
	"errors"

	"github.com/goccy/go-googlesql"
	"github.com/paulourio/bqlang"
)

// MaxSQLBytes bounds the SQL the analyzers parse; longer SQL is not
// parsed (ErrScriptTooLarge, or "not sure" for sqlorder).
const MaxSQLBytes = 1 << 20

// ErrScriptTooLarge and ErrScriptParse are ParseScript's failures.
var (
	ErrScriptTooLarge = errors.New("the SQL is over 1 MiB")
	ErrScriptParse    = errors.New("the SQL does not parse")
)

// ParseScript parses sql as a script and passes its top-level statements
// to use. The parse runs under bqlang's shared WASM lock
// (bqlang.ParseScriptLocked), and its tree is freed once use returns, so
// use must not keep nodes and must not parse: the lock is not reentrant.
// Call it off the main thread.
func ParseScript(sql string, use func(stmts []googlesql.ASTNode)) error {
	if len(sql) > MaxSQLBytes {
		return ErrScriptTooLarge
	}

	err := bqlang.ParseScriptLocked(sql, func(out *googlesql.ParserOutput) error {
		script, err := out.Script()
		if err != nil || script == nil {
			return ErrScriptParse
		}

		var stmts []googlesql.ASTNode

		for _, c := range Children(script) {
			if _, ok := c.(*googlesql.ASTStatementList); ok {
				stmts = Children(c)
			}
		}

		use(stmts)

		return nil
	})
	if err != nil {
		return ErrScriptParse
	}

	return nil
}

// Children lists n's child nodes.
func Children(n googlesql.ASTNode) []googlesql.ASTNode {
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

// Span returns n's byte offsets in the parsed SQL.
func Span(n googlesql.ASTNode) (start, end int) {
	return Start(n), End(n)
}

// Start returns where n starts in the parsed SQL, at half Span's cost:
// each location accessor crosses into the parser, so a caller that needs
// one end asks for it alone.
func Start(n googlesql.ASTNode) int {
	if s, err := n.StartLocation(); err == nil {
		if o, err := s.GetByteOffset(); err == nil {
			return int(o)
		}
	}

	return 0
}

// End returns where n ends in the parsed SQL, at half Span's cost.
func End(n googlesql.ASTNode) int {
	if e, err := n.EndLocation(); err == nil {
		if o, err := e.GetByteOffset(); err == nil {
			return int(o)
		}
	}

	return 0
}
