package sqlorder

import (
	"errors"

	"github.com/goccy/go-googlesql"
	"github.com/paulourio/bqlang"
)

// ErrScriptTooLarge and ErrScriptParse are ParseScript's failures.
var (
	ErrScriptTooLarge = errors.New("the SQL is over 1 MiB")
	ErrScriptParse    = errors.New("the SQL does not parse")
)

// ParseScript parses sql as a script and passes its top-level statements
// to use. The parse runs under bqlang's shared WASM lock, as Analyze's
// does (bqlang.ParseScriptLocked), and its tree is freed once use
// returns, so use must not keep nodes and must not parse: the lock is not
// reentrant. Call it off the main thread.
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

		for _, c := range children(script) {
			if _, ok := c.(*googlesql.ASTStatementList); ok {
				stmts = children(c)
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

// Children lists n's child nodes (for ParseScript's callers).
func Children(n googlesql.ASTNode) []googlesql.ASTNode { return children(n) }

// Span returns n's byte offsets in the parsed SQL.
func Span(n googlesql.ASTNode) (start, end int) { return span(n) }

// Start returns n's start offset in the parsed SQL, at half Span's cost.
func Start(n googlesql.ASTNode) int { return startOf(n) }

// End returns n's end offset in the parsed SQL, at half Span's cost.
func End(n googlesql.ASTNode) int { return endOf(n) }
