package lineage

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/workload"
)

// benchDoc is a document of n statements with nCTE CTEs each.
func benchDoc(n, nCTE int) []lsp.StatementInfo {
	return docStmts(genScript(n, nCTE)...)
}

// variant changes one statement's text so that it parses anew.
func variant(stmts []lsp.StatementInfo, i int) []lsp.StatementInfo {
	out := append([]lsp.StatementInfo(nil), stmts...)
	out[i].Text = strings.Replace(out[i].Text, "a.k > 3", "a.k > 4", 1)

	return out
}

// varsDoc is a script whose values flow through variables: n DECLAREs
// read tables, then 3n statements use them, half of those in a CTE, and
// every fourth reassigns one with a skipped (unparsed) SET.
func varsDoc(n int) []lsp.StatementInfo {
	var parts []string

	for i := range n {
		parts = append(parts, "DECLARE v"+strconv.Itoa(i)+" INT64 DEFAULT (SELECT MAX(k) FROM p.d.src"+strconv.Itoa(i)+");")
	}

	for i := range 3 * n {
		v := "v" + strconv.Itoa(i%n)

		switch i % 4 {
		case 0:
			parts = append(parts, "SET "+v+" = "+v+" + 1;")
		case 1:
			parts = append(parts, "WITH a AS (SELECT k FROM p.d.t"+strconv.Itoa(i)+" WHERE k > "+v+") SELECT k FROM a;")
		default:
			parts = append(parts, "INSERT INTO p.d.out"+strconv.Itoa(i)+" SELECT k FROM p.d.t"+strconv.Itoa(i)+" WHERE k BETWEEN "+v+" AND v0;")
		}
	}

	return docStmts(parts...)
}

// walkedOf is the nodes a cold build of stmts walks.
func walkedOf(stmts []lsp.StatementInfo) int {
	n := 0

	for _, st := range stmts {
		if mayDraw(st.Text) {
			n += parse(st.Text).walked
		}
	}

	return n
}

func BenchmarkBuild(b *testing.B) {
	big := strings.Split(strings.TrimSpace(workload.Big()), "\n")
	typical, _, _ := workload.Typical()

	cases := []struct {
		name string
		docs [][]lsp.StatementInfo // built in turn, one per op
		warm bool                  // one Builder for every op
	}{
		{name: "S", docs: [][]lsp.StatementInfo{benchDoc(1, 3)}},
		{name: "M", docs: [][]lsp.StatementInfo{benchDoc(10, 5)}},
		{name: "L", docs: [][]lsp.StatementInfo{benchDoc(40, 10)}},
		{name: "Edit", docs: [][]lsp.StatementInfo{benchDoc(40, 10), variant(benchDoc(40, 10), 20)}, warm: true},
		{name: "OneBig", docs: [][]lsp.StatementInfo{benchDoc(1, 400)}},
		{name: "EditOneBig", docs: [][]lsp.StatementInfo{benchDoc(1, 1150), variant(benchDoc(1, 1150), 0)}, warm: true},
		{name: "Many", docs: [][]lsp.StatementInfo{docStmts(big...)}},
		{name: "Unchanged", docs: [][]lsp.StatementInfo{benchDoc(40, 10)}, warm: true},
		{name: "Typical", docs: [][]lsp.StatementInfo{docStmts(split(typical)...)}},
		{name: "Vars", docs: [][]lsp.StatementInfo{varsDoc(20)}},
		{name: "VarsUnchanged", docs: [][]lsp.StatementInfo{varsDoc(20)}, warm: true},
	}

	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			bytes := 0
			for _, st := range c.docs[0] {
				bytes += len(st.Text)
			}

			var shared Builder

			if c.warm {
				for _, d := range c.docs {
					if _, err := shared.Build(context.Background(), d); err != nil {
						b.Fatal(err)
					}
				}
			}

			var g Graph

			parses := 0
			b.ReportAllocs()
			b.SetBytes(int64(bytes))
			b.ResetTimer()

			for i := 0; b.Loop(); i++ {
				builder := &shared
				if !c.warm {
					builder = &Builder{}
				}

				var err error

				g, err = builder.Build(context.Background(), c.docs[i%len(c.docs)])
				if err != nil {
					b.Fatal(err)
				}

				parses += g.Notes.Parsed
			}

			b.StopTimer()
			b.ReportMetric(float64(parses)/float64(b.N), "parses/op")
			b.ReportMetric(float64(walkedOf(c.docs[0])), "walked/op")
			b.ReportMetric(float64(len(g.Nodes)), "nodes/op")
			b.ReportMetric(float64(len(g.Adj)), "edges/op")
		})
	}
}
