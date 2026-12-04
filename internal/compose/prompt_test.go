package compose

import (
	"embed"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// goldenFiles embeds testdata so the test binary also runs outside the
// package directory, as make vm-test runs it.
//
//go:embed testdata
var goldenFiles embed.FS

// golden compares got with testdata/name, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()

	if *update {
		if err := os.WriteFile(filepath.Join("testdata", name), []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := goldenFiles.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}

	if got != string(want) {
		t.Errorf("%s differs; run go test -update and review the diff\ngot:\n%s", name, got)
	}
}

const twoStatements = "SELECT 1;\n\nSELECT user_id, COUNT(*) AS n\nFROM `p.d.events`\nGROUP BY user_id;\n"

// span finds sub in doc.
func span(t *testing.T, doc, sub string) Span {
	t.Helper()

	i := strings.Index(doc, sub)
	if i < 0 {
		t.Fatalf("%q not in doc", sub)
	}

	return Span{i, i + len(sub)}
}

func TestBuildCursor(t *testing.T) {
	stmt := span(t, twoStatements, "SELECT user_id, COUNT(*) AS n\nFROM `p.d.events`\nGROUP BY user_id")

	p, err := Build(Request{
		Doc:         twoStatements,
		Statement:   stmt,
		Cursor:      stmt.End,
		Instruction: "  keep users with more than 10 events\n",
		Tables:      "-- read: p.d.events  TABLE\nuser_id STRING\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	golden(t, "prompt_cursor.txt", p.Text)

	want := Scopes(0).with(ScopeInsert).with(ScopeStatement).with(ScopeDocument).with(ScopeAnswer).with(ScopeQuestions)
	if p.Scopes != want {
		t.Errorf("scopes %v, want %v", p.Scopes.Tags(), want.Tags())
	}
}

func TestBuildSelection(t *testing.T) {
	stmt := span(t, twoStatements, "SELECT user_id, COUNT(*) AS n\nFROM `p.d.events`\nGROUP BY user_id")

	p, err := Build(Request{
		Doc:         twoStatements,
		Statement:   stmt,
		Selection:   span(t, twoStatements, "COUNT(*) AS n"),
		Instruction: "count distinct sessions instead",
	})
	if err != nil {
		t.Fatal(err)
	}

	golden(t, "prompt_selection.txt", p.Text)

	if p.Scopes.Has(ScopeInsert) || !p.Scopes.Has(ScopeSelection) {
		t.Errorf("scopes %v", p.Scopes.Tags())
	}
}

// A selection that runs past the statement widens the statement markers
// to cover it.
func TestBuildSelectionAcrossStatements(t *testing.T) {
	sel := Span{strings.Index(twoStatements, "1;"), strings.Index(twoStatements, "COUNT")}
	stmt := span(t, twoStatements, "SELECT 1")

	p, err := Build(Request{Doc: twoStatements, Statement: stmt, Selection: sel, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(p.Text, "⟦STMT⟧SELECT ⟦SEL⟧1;\n\nSELECT user_id, ⟦/SEL⟧⟦/STMT⟧COUNT") {
		t.Errorf("markers:\n%s", p.Text)
	}
}

func TestBuildNoStatement(t *testing.T) {
	p, err := Build(Request{Doc: "-- notes\n", Cursor: 9, Instruction: "write a query"})
	if err != nil {
		t.Fatal(err)
	}

	if p.Scopes.Has(ScopeStatement) || !p.Scopes.Has(ScopeInsert) || !p.Scopes.Has(ScopeDocument) {
		t.Errorf("scopes %v", p.Scopes.Tags())
	}

	if strings.Contains(p.Text, markStmt) || !strings.Contains(p.Text, "-- notes\n⟦CURSOR⟧") {
		t.Errorf("text:\n%s", p.Text)
	}
}

func TestBuildInstruction(t *testing.T) {
	if _, err := Build(Request{Doc: "x", Instruction: " \n"}); !errors.Is(err, ErrEmptyInstruction) {
		t.Errorf("blank: %v", err)
	}

	at := strings.Repeat("a", MaxInstructionBytes)
	if _, err := Build(Request{Doc: "x", Instruction: at}); err != nil {
		t.Errorf("at the bound: %v", err)
	}

	if _, err := Build(Request{Doc: "x", Instruction: at + "a"}); !errors.Is(err, ErrLongInstruction) {
		t.Errorf("over the bound: %v", err)
	}
}

// longDoc builds a document of n lines of width bytes each (newline
// included), with the statement on line stmtLine.
func longDoc(n, width, stmtLine int) (string, Span) {
	var b strings.Builder

	var stmt Span

	line := strings.Repeat("-", width-1) + "\n"
	for i := range n {
		if i == stmtLine {
			stmt.Start = b.Len()
			b.WriteString("SELECT 1")
			b.WriteString(strings.Repeat(" ", width-len("SELECT 1")-1))
			stmt.End = stmt.Start + len("SELECT 1")
			b.WriteString("\n")

			continue
		}

		b.WriteString(line)
	}

	return b.String(), stmt
}

func TestBuildWindow(t *testing.T) {
	// Exactly MaxQueryBytes: the whole query goes, with replace_document.
	doc, stmt := longDoc(MaxQueryBytes/256, 256, 500)

	p, err := Build(Request{Doc: doc, Statement: stmt, Cursor: stmt.End, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	if !p.Scopes.Has(ScopeDocument) || strings.Contains(p.Text, "The query is long") {
		t.Error("a query at the bound was cut")
	}

	// One byte over: the statement plus 100 lines each side.
	doc += "x"

	p, err = Build(Request{Doc: doc, Statement: stmt, Cursor: stmt.End, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	if p.Scopes.Has(ScopeDocument) {
		t.Error("replace_document offered on a cut query")
	}

	if !strings.Contains(p.Text, "this is lines 401–601 of 1025.") {
		t.Errorf("window note: %s", p.Text[len(p.Text)-300:])
	}
}

func TestBuildWindowShrinks(t *testing.T) {
	// Lines of 4 KiB: 201 lines are over the limit, so fewer context
	// lines go, but the statement always does.
	doc, stmt := longDoc(300, 4<<10, 150)

	p, err := Build(Request{Doc: doc, Statement: stmt, Cursor: stmt.Start, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	q := p.Text[strings.Index(p.Text, "<query>"):strings.Index(p.Text, "</query>")]
	if len(q) > MaxQueryBytes+64 || !strings.Contains(q, "⟦STMT⟧⟦CURSOR⟧SELECT 1⟦/STMT⟧") {
		t.Errorf("window %d bytes", len(q))
	}
}

func TestBuildLongStatement(t *testing.T) {
	body := "SELECT " + strings.Repeat("a", MaxQueryBytes)
	doc := body + "\n"

	_, err := Build(Request{Doc: doc, Statement: Span{0, len(body)}, Instruction: "x"})
	if !errors.Is(err, ErrLongStatement) {
		t.Errorf("err = %v", err)
	}
}

func TestPlace(t *testing.T) {
	doc := "SELECT a;\n  SELECT b  FROM t\nGROUP BY x"
	stmtB := span(t, doc, "SELECT b  FROM t\nGROUP BY x")

	tests := []struct {
		name string
		req  Request
		r    Reply
		want string
	}{
		{
			name: "statement drops its own semicolon before the document's",
			req:  Request{Doc: doc, Statement: span(t, doc, "SELECT a"), Cursor: 0},
			r:    Reply{Scope: ScopeStatement, Body: "\nSELECT z ;\n"},
			want: "SELECT z;\n  SELECT b  FROM t\nGROUP BY x",
		},
		{
			name: "statement without a semicolon keeps the answer's",
			req:  Request{Doc: doc, Statement: stmtB, Cursor: stmtB.End},
			r:    Reply{Scope: ScopeStatement, Body: "SELECT c;"},
			want: "SELECT a;\n  SELECT c;",
		},
		{
			name: "insert glues words apart",
			req:  Request{Doc: doc, Statement: stmtB, Cursor: stmtB.End},
			r:    Reply{Scope: ScopeInsert, Body: "HAVING n > 1"},
			want: "SELECT a;\n  SELECT b  FROM t\nGROUP BY x HAVING n > 1",
		},
		{
			name: "insert with its own newline",
			req:  Request{Doc: doc, Statement: stmtB, Cursor: stmtB.End},
			r:    Reply{Scope: ScopeInsert, Body: "\nHAVING n > 1"},
			want: "SELECT a;\n  SELECT b  FROM t\nGROUP BY x\nHAVING n > 1",
		},
		{
			name: "selection keeps its surrounding space",
			req:  Request{Doc: doc, Statement: stmtB, Selection: span(t, doc, "  SELECT b  ")},
			r:    Reply{Scope: ScopeSelection, Body: "SELECT b, c"},
			want: "SELECT a;\n  SELECT b, c  FROM t\nGROUP BY x",
		},
		{
			name: "empty selection answer deletes it",
			req:  Request{Doc: doc, Statement: stmtB, Selection: span(t, doc, "\nGROUP BY x")},
			r:    Reply{Scope: ScopeSelection, Body: "\n"},
			want: "SELECT a;\n  SELECT b  FROM t",
		},
		{
			name: "document keeps the final newline",
			req:  Request{Doc: "SELECT 1\n", Statement: Span{0, 8}},
			r:    Reply{Scope: ScopeDocument, Body: "SELECT 2"},
			want: "SELECT 2\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.Instruction = "x"

			p, err := Build(tt.req)
			if err != nil {
				t.Fatal(err)
			}

			e, ok := p.Place(tt.r)
			if !ok {
				t.Fatal("no edit")
			}

			if got := p.Apply(e); got != tt.want {
				t.Errorf("got %q\nwant %q", got, tt.want)
			}
		})
	}

	p, _ := Build(Request{Doc: doc, Instruction: "x"})
	if _, ok := p.Place(Reply{Scope: ScopeAnswer, Body: "text"}); ok {
		t.Error("an answer placed an edit")
	}
}

func TestRefineAndRetry(t *testing.T) {
	p, err := Build(Request{Doc: "SELECT 1", Statement: Span{0, 8}, Cursor: 8, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := p.Refine(" shorter ")
	if err != nil {
		t.Fatal(err)
	}

	golden(t, "prompt_refine.txt", got+"---\n"+p.RetryParse("Syntax error: Unexpected end of script [at 1:9]"))

	if _, err := p.Refine(""); !errors.Is(err, ErrEmptyInstruction) {
		t.Errorf("empty refine: %v", err)
	}
}
