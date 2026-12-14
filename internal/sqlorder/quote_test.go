package sqlorder

import (
	"strings"
	"testing"

	"github.com/goccy/go-googlesql"

	"github.com/paulourio/bqui/internal/sqlast"
)

// parsedIdent parses sql and returns its statement count and its first
// identifier as GoogleSQL reads it; n is -1 when sql does not parse.
func parsedIdent(t *testing.T, sql string) (n int, first string) {
	t.Helper()

	found := false
	err := sqlast.ParseScript(sql, func(stmts []googlesql.ASTNode) {
		n = len(stmts)

		var walk func(googlesql.ASTNode)
		walk = func(x googlesql.ASTNode) {
			if found {
				return
			}

			if id, ok := x.(*googlesql.ASTIdentifier); ok {
				first, _ = id.GetAsString()
				found = true

				return
			}

			for _, c := range sqlast.Children(x) {
				walk(c)
			}
		}

		for _, s := range stmts {
			walk(s)
		}
	})
	if err != nil {
		return -1, ""
	}

	return n, first
}

func TestQuoteIdentRoundTrips(t *testing.T) {
	names := []string{
		"plain", "a`b", `trail\`, "a\\`b", "x\ny", "x\rz", "`; DROP TABLE x; --",
		"p.d.INFORMATION_SCHEMA.PARTITIONS",
	}

	for _, name := range names {
		n, got := parsedIdent(t, "SELECT "+QuoteIdent(name)+" FROM t")
		if n != 1 || got != name {
			t.Errorf("QuoteIdent(%q) = %s: parsed %d statements, identifier %q", name, QuoteIdent(name), n, got)
		}
	}

	// Negative control: escaping only the backtick, as the partitions
	// listing once did, fails on a trailing backslash.
	old := "`" + strings.ReplaceAll(`trail\`, "`", "\\`") + "`"
	if n, got := parsedIdent(t, "SELECT "+old+" FROM t"); n == 1 && got == `trail\` {
		t.Fatalf("the check accepted %s, which GoogleSQL cannot read back", old)
	}
}
