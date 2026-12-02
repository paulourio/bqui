package compose

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"
)

// Benchmarks for the Compose hot paths. Run pinned to one idle core:
//
//	taskset -c 7 env GOMAXPROCS=1 go test -run '^$' -bench . -benchmem -count 6 ./internal/compose/

// benchStatement is one formatted 14-line statement, about 420 bytes.
func benchStatement(i int) string {
	return fmt.Sprintf(`WITH orders_%[1]d AS (
SELECT order_id, customer_id, order_amt
  FROM `+"`p.sales.order_fact`"+`
 WHERE order_ts >= '2026-01-01'
   AND order_ts < '2026-02-01'
)
SELECT customer_id,
       COUNT(*) AS order_qty,
       SUM(order_amt) AS total_amt
  FROM orders_%[1]d
 GROUP BY customer_id
HAVING COUNT(*) > %[1]d
 ORDER BY total_amt DESC
 LIMIT 100;
`, i)
}

// benchDoc returns a document of about n bytes of statements.
func benchDoc(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		b.WriteString(benchStatement(i))
		b.WriteString("\n")
	}

	return b.String()
}

// benchStatements are the statements of a benchDoc: each from WITH to
// its semicolon.
func benchStatements(doc string) []Span {
	var out []Span

	for i := 0; ; {
		j := strings.Index(doc[i:], "WITH ")
		if j < 0 {
			return out
		}

		start := i + j

		end := strings.IndexByte(doc[start:], ';')
		if end < 0 {
			return out
		}

		out = append(out, Span{start, start + end})
		i = start + end + 1
	}
}

// editLine replaces the line holding old once.
func editLine(doc, old, repl string) string { return strings.Replace(doc, old, repl, 1) }

func BenchmarkMerge(b *testing.B) {
	type tc struct {
		name               string
		base, answer, user string
	}

	var cases []tc

	for _, size := range []struct {
		name string
		n    int
	}{{"2KiB", 2 << 10}, {"64KiB", 64 << 10}, {"16MiB", 16 << 20}} {
		base := benchDoc(size.n)
		mid := fmt.Sprintf("HAVING COUNT(*) > %d\n", strings.Count(base, "HAVING")/2)
		answer := editLine(base, mid, "HAVING COUNT(*) > 9999\n")
		user := editLine(base, "LIMIT 100;", "LIMIT 50;")
		cases = append(cases, tc{"nearby/" + size.name, base, answer, user})
	}

	// Adversarial: the user changed every 100th line of a 16 MiB query
	// while waiting, past the diff's distance bound.
	base := benchDoc(16 << 20)
	lines := strings.SplitAfter(base, "\n")

	for i := 0; i < len(lines); i += 100 {
		lines[i] = "-- edited\n"
	}

	mid := fmt.Sprintf("HAVING COUNT(*) > %d\n", strings.Count(base, "HAVING")/2)
	cases = append(cases, tc{"scattered/16MiB", base, editLine(base, mid, "HAVING COUNT(*) > 9999\n"), strings.Join(lines, "")})

	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.base)))

			for b.Loop() {
				Merge(c.base, c.answer, c.user)
			}
		})
	}
}

func BenchmarkBuild(b *testing.B) {
	for _, n := range []int{2 << 10, 256 << 10, 16 << 20} {
		doc := benchDoc(n)
		at := strings.Index(doc, "HAVING COUNT(*) > 1\n")
		stmtStart := strings.LastIndex(doc[:at], "WITH ")
		stmtEnd := at + strings.Index(doc[at:], ";")

		b.Run(fmt.Sprintf("%dKiB", n>>10), func(b *testing.B) {
			for b.Loop() {
				if _, err := Build(Request{Doc: doc, Statement: Span{stmtStart, stmtEnd}, Cursor: at, Instruction: "x"}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// ballast is live heap for the GC to mark, as an app holding result
// pages has: BQUI_BENCH_BALLAST_MB of small objects with pointers.
var ballast []*[56]byte

func BenchmarkCheck(b *testing.B) {
	if mb, err := strconv.Atoi(os.Getenv("BQUI_BENCH_BALLAST_MB")); err == nil && mb > 0 && ballast == nil {
		ballast = make([]*[56]byte, mb<<20/64)
		for i := range ballast {
			ballast[i] = new([56]byte)
		}
	}

	stmt := strings.TrimSuffix(strings.TrimSpace(benchStatement(1)), ";")
	big := benchDoc(256 << 10)

	for _, c := range []struct {
		name  string
		doc   string
		stmt  Span
		all   []Span // every statement, as bqpls reports them
		reply Reply
	}{
		{
			"statement", "SELECT 1;\n\n" + stmt + ";\n",
			Span{11, 11 + len(stmt)},
			nil,
			Reply{Scope: ScopeStatement, Body: strings.Replace(stmt, "LIMIT 100", "LIMIT 10", 1)},
		},
		{
			"document/256KiB/whole", big,
			Span{0, strings.Index(big, ";")},
			nil,
			Reply{Scope: ScopeDocument, Body: strings.Replace(big, "LIMIT 100", "LIMIT 10", 1)},
		},
		{
			"document/256KiB/statements", big,
			Span{0, strings.Index(big, ";")},
			benchStatements(big),
			Reply{Scope: ScopeDocument, Body: strings.Replace(big, "LIMIT 100", "LIMIT 10", 1)},
		},
		// The answer also drops the final blank line, as models often do
		// with trailing whitespace: a change at each end of the query.
		{
			"document/256KiB/statements-both-ends", big,
			Span{0, strings.Index(big, ";")},
			benchStatements(big),
			Reply{Scope: ScopeDocument, Body: strings.TrimSuffix(strings.Replace(big, "LIMIT 100", "LIMIT 10", 1), "\n")},
		},
	} {
		p, err := Build(Request{Doc: c.doc, Statement: c.stmt, Statements: c.all, Cursor: c.stmt.End, Instruction: "x"})
		if err != nil {
			b.Fatal(err)
		}

		e, _ := p.Place(c.reply)

		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.doc)))

			for b.Loop() {
				Check(p, e, c.reply.Scope, nil, true)
			}
		})
	}
}

func BenchmarkRenderTables(b *testing.B) {
	meta := &lsp.TableMetaInfo{Type: "TABLE", Columns: cols(MaxColumnsPerTable)}
	for i := range meta.Columns {
		meta.Columns[i].Description = strings.Repeat("d", 80)
	}

	res := tablesN(MaxTables, meta)

	for b.Loop() {
		RenderTables(res, 0, nil)
	}
}

// BenchmarkStream feeds a 1 MiB reply (the bound) in 64-byte chunks, as
// the box's progress does, tail included.
func BenchmarkStream(b *testing.B) {
	chunk := strings.Repeat("x", 64)

	b.SetBytes(1 << 20)

	for b.Loop() {
		var st Stream

		st.Write("<replace_statement>")

		for range (1 << 20) / 64 {
			st.Write(chunk)
			_ = st.tail(PreviewBytes)
		}
	}
}

// TestCheckMemory measures the Go heap, which holds the parser's WASM
// linear memory, after Format and after repeated Checks of the same 256
// KiB document. A Check is two formats in a row; if each frees its tree,
// the high-water mark is one Format's, and repeating Checks adds nothing.
//
//	BQUI_COMPOSE_MEM=1 go test -run TestCheckMemory -v ./internal/compose/
func TestCheckMemory(t *testing.T) {
	if os.Getenv("BQUI_COMPOSE_MEM") == "" {
		t.Skip("set BQUI_COMPOSE_MEM=1 to measure")
	}

	kib := 256
	if v, err := strconv.Atoi(os.Getenv("BQUI_COMPOSE_MEM_KIB")); err == nil && v > 0 {
		kib = v
	}

	doc := benchDoc(kib << 10)
	stmt := Span{0, strings.Index(doc, ";")}

	heap := func() uint64 {
		runtime.GC()
		runtime.GC()

		var m runtime.MemStats
		runtime.ReadMemStats(&m)

		return m.HeapInuse
	}

	mib := func(v uint64) string { return fmt.Sprintf("%.1f MiB", float64(v)/(1<<20)) }

	_, _ = formatter.Format("SELECT 1", nil) // the parser's start-up

	h0 := heap()
	t.Logf("after start-up: %s", mib(h0))

	if _, err := formatter.Format(doc, nil); err != nil {
		t.Fatal(err)
	}

	h1 := heap()
	t.Logf("after one Format of %d KiB: %s (+%s)", len(doc)>>10, mib(h1), mib(h1-h0))

	p, err := Build(Request{Doc: doc, Statement: stmt, Cursor: stmt.End, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	e, _ := p.Place(Reply{Scope: ScopeDocument, Body: strings.Replace(doc, "LIMIT 100", "LIMIT 10", 1)})

	// The parts of a Check, one at a time.
	for _, step := range []struct {
		name string
		text string
	}{{"Format again", doc}, {"Format of the answer", e.Text}, {"Format of the answer again", e.Text}} {
		if _, err := formatter.Format(step.text, nil); err != nil {
			t.Fatal(err)
		}

		t.Logf("after %s: %s", step.name, mib(heap()))
	}

	// Two formats back to back, with no collection between them: the
	// first tree is freed only by its finalizers, after a GC.
	if os.Getenv("BQUI_COMPOSE_MEM") == "pair" {
		_, _ = formatter.Format(doc, nil)
		_, _ = formatter.Format(e.Text, nil)

		t.Logf("after two back-to-back Formats: %s", mib(heap()))
	}

	Check(p, e, ScopeDocument, nil, true)

	h2 := heap()
	t.Logf("after one Check: %s (%+.1f MiB vs Format)", mib(h2), (float64(h2)-float64(h1))/(1<<20))

	for range 10 {
		Check(p, e, ScopeDocument, nil, true)
	}

	h3 := heap()
	t.Logf("after 10 more Checks: %s (%+.1f MiB vs one Check)", mib(h3), (float64(h3)-float64(h2))/(1<<20))
}
