package lineage

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/sqlorder"
	"github.com/paulourio/bqui/internal/workload"
)

// aloneBuild builds stmts from facts that parsed each text alone, which
// is what a build gives without batches.
func aloneBuild(t testing.TB, stmts []lsp.StatementInfo) Graph {
	t.Helper()

	b := &Builder{memo: make(map[string]*facts)}

	for _, st := range stmts {
		if len(st.Text) <= sqlorder.MaxSQLBytes && mayDraw(st.Text) {
			b.memo[st.Text] = parse(st.Text)
		}
	}

	g, err := b.Build(context.Background(), stmts)
	if err != nil {
		t.Fatal(err)
	}

	return g
}

// checkBatched fails unless a cold build of stmts, which parses small
// statements in batches, equals the build from statements parsed alone,
// positions and keys included.
func checkBatched(t testing.TB, stmts []lsp.StatementInfo) {
	t.Helper()

	cold, err := (&Builder{}).Build(context.Background(), stmts)
	if err != nil {
		t.Fatal(err)
	}

	alone := aloneBuild(t, stmts)
	cold.Notes.Parsed, alone.Notes.Parsed = 0, 0

	if !reflect.DeepEqual(cold, alone) {
		t.Fatalf("batched build differs from parsing alone:\n%s\nalone:\n%s", dump(&cold), dump(&alone))
	}
}

func TestBatchMatchesAlone(t *testing.T) {
	typical, _, _ := workload.Typical()
	many := strings.Split(strings.TrimSpace(workload.Big()), "\n")

	docs := map[string][]string{
		"typical": split(typical),
		"many":    many[:300],
		"small":   genScript(6, 1),
		"control": {
			"DECLARE n INT64 DEFAULT 0", "CREATE TEMP TABLE t AS SELECT x FROM src",
			"IF n > 0 THEN INSERT INTO agg SELECT x FROM t; ELSEIF (SELECT COUNT(*) FROM chk) > 0 THEN SELECT 1; END IF",
			"WHILE n < 3 DO INSERT INTO agg SELECT x FROM agg; SET n = n + 1; END WHILE",
			"EXECUTE IMMEDIATE 'INSERT INTO dyn_t SELECT x FROM t' USING 1 AS y",
			"BEGIN SELECT * FROM t; EXCEPTION WHEN ERROR THEN SELECT 2; END",
			"FROM t |> WHERE x > 0 |> INSERT INTO piped",
			"SELECT 'é😀', x FROM t -- a comment without a newline",
			"SELECT 1;", "SELECT x FROM `p.d.t`;\n", "/* lead */ SELECT y FROM t",
		},
	}

	for name, texts := range docs {
		t.Run(name, func(t *testing.T) { checkBatched(t, docStmts(texts...)) })
	}
}

// TestBatchFallback: texts that do not map one statement per text parse
// alone, with the same graph.
func TestBatchFallback(t *testing.T) {
	cases := []struct {
		name  string
		texts []string
		ok    bool // parseBatch maps them
	}{
		{"control", []string{"SELECT x FROM a", "SELECT y FROM b"}, true},
		{"line comment", []string{"SELECT x FROM a -- note", "SELECT y FROM b"}, true},
		{"broken", []string{"SELECT x FROM a", "SELECT y FROM WHERE", "SELECT z FROM c"}, false},
		{"semicolon then comment", []string{"SELECT x FROM a; -- note", "SELECT y FROM b"}, false},
		{"open string", []string{"SELECT 'x FROM a", "SELECT y FROM b'"}, false},
		{"open comment", []string{"SELECT x FROM a /*", "*/ SELECT y FROM b"}, false},
		{"two statements", []string{"SELECT x FROM a; SELECT y FROM b", "SELECT z FROM c"}, false},
		{"declare after a query", []string{"SELECT x FROM a", "DECLARE n INT64"}, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseBatch(c.texts) != nil; got != c.ok {
				t.Fatalf("parseBatch mapped %v, want %v", got, c.ok)
			}

			checkBatched(t, docStmts(c.texts...))
		})
	}
}

// TestBatchLimits crosses each batch cap with a control just under it.
func TestBatchLimits(t *testing.T) {
	small := func(i int) string { return "SELECT x FROM t" + strings.Repeat("_", i%7) + strings.Repeat("x", i/7) }
	sized := func(i, n int) string {
		s := "SELECT x FROM t" + strings.Repeat("y", i)

		return s + " --" + strings.Repeat("z", n-len(s)-3)
	}

	batchOf := func(texts ...string) []string {
		r := &run{stmts: docStmts(texts...), memo: make(map[string]*facts)}

		return r.batch(0)
	}

	var many []string
	for i := range batchStmts + 1 {
		many = append(many, small(i))
	}

	if got := len(batchOf(many...)); got != batchStmts {
		t.Errorf("%d statements batch %d, want %d", len(many), got, batchStmts)
	}

	if got := len(batchOf(many[:batchStmts]...)); got != batchStmts {
		t.Errorf("%d statements batch %d", batchStmts, got)
	}

	if got := batchOf(sized(0, batchStmtBytes+1), small(1)); got != nil {
		t.Errorf("a statement over %d bytes batches %d texts", batchStmtBytes, len(got))
	}

	if got := len(batchOf(sized(0, batchStmtBytes), small(1))); got != 2 {
		t.Errorf("a statement of %d bytes batches %d texts, want 2", batchStmtBytes, got)
	}

	var full []string
	for i := range batchBytes/batchStmtBytes + 1 {
		full = append(full, sized(i, batchStmtBytes))
	}

	if got := len(batchOf(full...)); got != batchBytes/batchStmtBytes {
		t.Errorf("%d texts of %d bytes batch %d, want %d", len(full), batchStmtBytes, got, batchBytes/batchStmtBytes)
	}

	if got := len(batchOf(small(1), small(2), small(1), "SET n = 1", small(3))); got != 3 {
		t.Errorf("repeats and skipped statements batch %d texts, want 3", got)
	}
}
