package editor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

// openAndWait opens text under testURI and waits for its first diagnostics,
// so bqls has analysed it.
func (h *harness) openAndWait(t *testing.T, text string) {
	t.Helper()

	h.open(t, text)
	h.page.waitLSP(t, func(m rpcMessage) bool { return m.Method == "textDocument/publishDiagnostics" })
}

func docTables(t *testing.T, h *harness, uri string) lsp.DocumentTablesResult {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	res, err := h.b.DocumentTables(ctx, uri, nil)
	if err != nil {
		t.Fatal(err)
	}

	return res
}

func entryKeys(res lsp.DocumentTablesResult) []string {
	var out []string
	for _, e := range res.Tables {
		out = append(out, fmt.Sprintf("%s %s@%d", e.Ref, e.Role, e.Statement))
	}

	slices.Sort(out)

	return out
}

func TestDocumentTablesRoles(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)
	h.openAndWait(t, "CREATE OR REPLACE TABLE d.out AS SELECT x FROM d.src;\n"+
		"MERGE d.out t USING d.src s ON TRUE WHEN MATCHED THEN DELETE;\n"+
		"WITH c AS (SELECT 1) SELECT x FROM c")

	got := entryKeys(docTables(t, h, strings.ToUpper(testURI)))
	want := []string{
		"p.d.out read@1", "p.d.out write@0", "p.d.out write@1",
		"p.d.src read@0", "p.d.src read@1",
	}

	// The CTE c is not a table (negative control).
	if !slices.Equal(got, want) {
		t.Fatalf("entries = %q, want %q", got, want)
	}
}

func TestDocumentTablesNotOpen(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)
	h.openAndWait(t, "SELECT x FROM d.t")

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	res, err := h.b.DocumentTables(ctx, "file:///bqui/other.sql", nil)
	if !errors.Is(err, ErrNotOpen) || len(res.Tables) != 0 {
		t.Fatalf("unknown URI: %v, %+v", err, res)
	}

	// Control: the open document answers.
	if got := docTables(t, h, testURI); len(got.Tables) != 1 {
		t.Fatalf("open document: %+v", got)
	}
}

// TestDocumentTablesBound crosses bqpls' 256-entry cap, with a control at it.
func TestDocumentTablesBound(t *testing.T) {
	for _, tc := range []struct {
		n         int
		truncated bool
	}{{256, false}, {257, true}} {
		t.Run(strconv.Itoa(tc.n), func(t *testing.T) {
			h := newHarness(t)
			h.initialize(t)

			var sb strings.Builder
			for i := range tc.n {
				fmt.Fprintf(&sb, "SELECT x FROM d.t_%d;\n", i)
			}

			h.openAndWait(t, sb.String())

			res := docTables(t, h, testURI)
			if len(res.Tables) != 256 || res.Truncated != tc.truncated {
				t.Fatalf("%d statements: %d entries, truncated %v", tc.n, len(res.Tables), res.Truncated)
			}
		})
	}
}

// TestDocumentTablesTemplated records what a template in a table path
// becomes, which the model's placeholder rule (app.DocTablesOf) relies on.
func TestDocumentTablesTemplated(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)
	h.openAndWait(t, "SELECT x FROM {{ ref('x') }};\nSELECT x FROM `p.{{ ds }}.t`;\nSELECT x FROM d.plain")

	res := docTables(t, h, testURI)

	var refs []string
	for _, e := range res.Tables {
		refs = append(refs, e.Ref)
	}

	t.Logf("templated refs: %q", refs)

	if !slices.Contains(refs, "p.d.plain") {
		t.Fatalf("refs = %q, want p.d.plain among them", refs)
	}

	// A bare template becomes bqpls' projection placeholder; a template
	// inside a quoted path stays as written. The model drops both forms.
	want := []string{"__bqpls_expr_0__", "p.d.plain", "p.{{ ds }}.t"}
	if slices.Sort(refs); !slices.Equal(refs, want) {
		t.Errorf("refs = %q, want %q", refs, want)
	}
}

// TestDocumentTablesUnparsed records that bqpls (since bqlang v1.13.0)
// lists the tables after FROM in a statement it cannot parse, and that
// the same path passed as an extra ref resolves too. Compose relies on the
// first: it no longer scans the query text for table names.
func TestDocumentTablesUnparsed(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)
	h.openAndWait(t, "SELECT x FROM d.ok;\nSELECT CASE WHEN x = 1\n  FROM d.orders")

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	res, err := h.b.DocumentTables(ctx, testURI, []string{"d.orders"})
	if err != nil {
		t.Fatal(err)
	}

	// The statement that parses lists its table, and so does the one that
	// does not (statement 1).
	if got, want := entryKeys(res), []string{"p.d.ok read@0", "p.d.orders read@1"}; !slices.Equal(got, want) {
		t.Errorf("entries = %q, want %q", got, want)
	}

	if len(res.Extra) != 1 || res.Extra[0].Ref != "p.d.orders" {
		t.Errorf("extra = %+v, want p.d.orders", res.Extra)
	}
}

func TestSamePath(t *testing.T) {
	for _, tc := range []struct {
		uri, path string
		want      bool
	}{
		{"file:///users/me/library/wb/q.sql", "/Users/Me/Library/wb/Q.sql", true},
		{"file:///users/me/my%20wb/q%231.sql", "/Users/me/My WB/q#1.sql", true},
		{"file:///users/me/relat%c3%b3rio.sql", "/Users/me/Relatório.sql", true},
		{"file:///users/me/relatório.sql", "/Users/me/Relatório.sql", true},
		{"file:///users/me/a.sql", "/Users/me/b.sql", false},
		{"bqui-object:/p.d.t", "/p.d.t", false},
		{"file:///users/me/a.sql", "", false},
	} {
		if got := SamePath(tc.uri, tc.path); got != tc.want {
			t.Errorf("SamePath(%q, %q) = %v, want %v", tc.uri, tc.path, got, tc.want)
		}
	}
}

func TestURIPathAndSamePathPercent(t *testing.T) {
	p1, ok1 := URIPath("file:///users/me/queries/top_10%_users.sql")
	if !ok1 || p1 != "/users/me/queries/top_10%_users.sql" {
		t.Fatalf("URIPath raw %% = (%q, %v), want (/users/me/queries/top_10%%_users.sql, true)", p1, ok1)
	}

	if !SamePath("file:///users/me/queries/top_10%_users.sql", "/Users/me/queries/top_10%_users.sql") {
		t.Fatal("SamePath failed on raw % filename")
	}

	if !SamePath("file:///users/me/queries/rate_%20_check.sql", "/Users/me/queries/rate_%20_check.sql") {
		t.Fatal("SamePath failed on literal %20 filename")
	}

	if !SamePath("file:///users/me/queries/100%25_%231%3f.sql", "/Users/me/queries/100%_#1?.sql") {
		t.Fatal("SamePath failed on standard percent-encoded filename")
	}

	if !SamePath("file:///users/me/queries/rate_%20_%231%3F.sql", "/Users/me/queries/rate_%20_#1?.sql") {
		t.Fatal("SamePath failed on skipEncoding filename with literal %20 and #/?")
	}
}
