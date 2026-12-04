package lineage

import (
	"strings"

	"github.com/paulourio/bqui/internal/sqlorder"
)

// Small statements parse together. Each parse has a fixed cost, and
// bqlang reclaims the parser's memory with two Go collections every 32
// parses, which dominates a document of many short statements. A build
// parses at most one batch past the statement where a bound stops it.
const (
	batchStmts     = 32       // statements in one batch
	batchStmtBytes = 2 << 10  // a statement over this parses alone
	batchBytes     = 16 << 10 // text in one batch
)

// batched is one statement's facts from a batch, its EXECUTE IMMEDIATE
// literals not parsed yet: they parse when the build reaches it.
type batched struct {
	f       *facts
	pending []literal
}

// joiner is what goes between two statement texts in a batch: a newline
// after a text that ends in ";", else ";" on a line of its own.
func joiner(prev string) string {
	if strings.HasSuffix(strings.TrimRight(prev, " \t\r\n"), ";") {
		return "\n"
	}

	return "\n;\n"
}

// parseBatch walks several statement texts from one parse. It returns
// nil when the joined texts do not parse, or do not parse into exactly
// one statement per text, each inside its own text: each text then
// parses alone.
func parseBatch(texts []string) []batched {
	var b strings.Builder

	bases := make([]int, len(texts))

	for k, t := range texts {
		if k > 0 {
			b.WriteString(joiner(texts[k-1]))
		}

		bases[k] = b.Len()
		b.WriteString(t)
	}

	sql := b.String()

	var out []batched

	err := sqlorder.ParseScript(sql, func(stmts []node) {
		if len(stmts) != len(texts) {
			return
		}

		for k, st := range stmts {
			if s, e := sqlorder.Span(st); s < bases[k] || e > bases[k]+len(texts[k]) {
				return
			}
		}

		out = make([]batched, len(texts))

		for k, st := range stmts {
			f := &facts{parses: 1}
			w := &walker{sql: sql, base: bases[k], f: f, frame: -1}
			w.keep = func(u unit) { f.units = append(f.units, u) }

			if w.visit() {
				w.stmt(st)
			}

			w.done()
			out[k] = batched{f: f, pending: w.pending}
		}
	})
	if err != nil {
		return nil
	}

	return out
}
