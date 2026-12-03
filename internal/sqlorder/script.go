package sqlorder

import (
	"errors"
	"runtime"

	"github.com/goccy/go-googlesql"
)

// ErrScriptTooLarge and ErrScriptParse are ParseScript's failures.
var (
	ErrScriptTooLarge = errors.New("the SQL is over 1 MiB")
	ErrScriptParse    = errors.New("the SQL does not parse")
)

// ParseScript parses sql as a script with the shared parser options and
// passes its top-level statements to use. The tree is freed once use
// returns, so use must not keep nodes. Large parses are serialized and
// their arenas reclaimed, as Analyze's are. Call it off the main thread.
func ParseScript(sql string, use func(stmts []googlesql.ASTNode)) error {
	if len(sql) > MaxSQLBytes {
		return ErrScriptTooLarge
	}

	if len(sql) >= largeSQLBytes {
		largeParseMu.Lock()
		defer largeParseMu.Unlock()
	}

	defer reclaimLargeParse(len(sql))

	out, err := googlesql.ParseScript(sql, defaultParserOptions(), nil)
	if len(sql) < largeSQLBytes {
		maybeNudgeGC(len(sql))
	}

	if err != nil {
		return ErrScriptParse
	}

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
	runtime.KeepAlive(out)

	return nil
}

// Children lists n's child nodes (for ParseScript's callers).
func Children(n googlesql.ASTNode) []googlesql.ASTNode { return children(n) }

// Span returns n's byte offsets in the parsed SQL.
func Span(n googlesql.ASTNode) (start, end int) { return span(n) }
