package compose

import (
	"slices"
	"strings"
	"testing"
)

func checkOne(t *testing.T, doc, stmt string, r Reply, format bool) (Prompt, Checked) {
	t.Helper()

	req := Request{Doc: doc, Instruction: "x"}
	if stmt != "" {
		req.Statement = span(t, doc, stmt)
		req.Cursor = req.Statement.End
	}

	p, err := Build(req)
	if err != nil {
		t.Fatal(err)
	}

	e, ok := p.Place(r)
	if !ok {
		t.Fatal("no edit")
	}

	return p, Check(p, e, r.Scope, nil, format)
}

func TestCheckFormatsFormattedStatement(t *testing.T) {
	doc := "SELECT 1;\n\nSELECT a, COUNT(*) AS n\n  FROM t\n GROUP BY a;\n"

	p, c := checkOne(t, doc, "SELECT a, COUNT(*) AS n\n  FROM t\n GROUP BY a",
		Reply{Scope: ScopeStatement, Body: "select a, count(*) as n from t group by a having n > 1;"}, true)

	want := "SELECT 1;\n\nSELECT a, COUNT(*) AS n\n  FROM t\n GROUP BY a\nHAVING n > 1;\n"
	if got := p.Apply(c.Edit); got != want || !c.Formatted || c.ParseError != "" {
		t.Errorf("got %q (formatted %v, parse %q)", got, c.Formatted, c.ParseError)
	}

	// format_result = false keeps the model's layout.
	if _, c = checkOne(t, doc, "SELECT a, COUNT(*) AS n\n  FROM t\n GROUP BY a",
		Reply{Scope: ScopeStatement, Body: "select a from t"}, false); c.Formatted || c.Edit.Text != "select a from t" {
		t.Errorf("format off: %+v", c)
	}
}

// A statement is formatted whether or not it was before.
func TestCheckFormatsUnformattedStatement(t *testing.T) {
	doc := "select 0;\nselect a,count(*) n from t group by a;\n"

	p, c := checkOne(t, doc, "select a,count(*) n from t group by a",
		Reply{Scope: ScopeStatement, Body: "select a,count(*) n from t group by a having n>1"}, true)

	want := "select 0;\nSELECT a, COUNT(*) AS n\n  FROM t\n GROUP BY a\nHAVING n > 1;\n"
	if got := p.Apply(c.Edit); got != want || !c.Formatted {
		t.Errorf("got %q (formatted %v)", got, c.Formatted)
	}
}

// An insert or a selection inside a statement is formatted as that
// statement; the rest of the query keeps its layout.
func TestCheckFormatsFragmentStatement(t *testing.T) {
	doc := "select 0;\nselect a from t;\n"
	stmt := "select a from t"

	p, c := checkOne(t, doc, stmt, Reply{Scope: ScopeInsert, Body: " where a>1"}, true)
	if got := p.Apply(c.Edit); got != "select 0;\nSELECT a\n  FROM t\n WHERE a > 1;\n" || !c.Formatted {
		t.Errorf("insert: got %q (formatted %v)", got, c.Formatted)
	}

	req := Request{Doc: doc, Instruction: "x", Statement: span(t, doc, stmt), Selection: span(t, doc, "a from")}
	req.Cursor = req.Selection.End

	sel, err := Build(req)
	if err != nil {
		t.Fatal(err)
	}

	e, _ := sel.Place(Reply{Scope: ScopeSelection, Body: "a,b from"})
	if c = Check(sel, e, ScopeSelection, nil, true); sel.Apply(c.Edit) != "select 0;\nSELECT a, b\n  FROM t;\n" {
		t.Errorf("selection: got %q", sel.Apply(c.Edit))
	}
}

// An answer that replaces the whole query is formatted whole: a query
// written into an empty editor, or a statement that is all of it.
func TestCheckFormatsWholeQuery(t *testing.T) {
	p, err := Build(Request{Doc: "", Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	e, _ := p.Place(Reply{Scope: ScopeInsert, Body: "select a,b from t where a>1"})
	if c := Check(p, e, ScopeInsert, nil, true); p.Apply(c.Edit) != "SELECT a, b\n  FROM t\n WHERE a > 1" || !c.Formatted {
		t.Errorf("empty query: got %q (formatted %v)", p.Apply(c.Edit), c.Formatted)
	}

	doc := "select a from t;\n"
	if p, c := checkOne(t, doc, "select a from t", Reply{Scope: ScopeStatement, Body: "select a,b from t"}, true); p.Apply(c.Edit) != "SELECT a, b\n  FROM t;\n" {
		t.Errorf("only statement: got %q", p.Apply(c.Edit))
	}
}

// Formatting never reports an error: an answer that does not parse
// stays as the model wrote it, whether it went into an empty query or a
// draft that did not parse either.
func TestCheckUnparsedAnswerStaysSilently(t *testing.T) {
	p, err := Build(Request{Doc: "", Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	e, _ := p.Place(Reply{Scope: ScopeInsert, Body: "a, b,"})
	if c := Check(p, e, ScopeInsert, nil, true); c.Formatted || c.ParseError != "" || c.Edit.Text != "a, b," {
		t.Errorf("fragment: %+v", c)
	}

	draft := "select a from t where\n"
	if _, c := checkOne(t, draft, "select a from t where", Reply{Scope: ScopeInsert, Body: " and"}, true); c.Formatted || c.ParseError != "" {
		t.Errorf("draft: %+v", c)
	}
}

func TestCheckParse(t *testing.T) {
	doc := "SELECT a\n  FROM t\n"

	_, c := checkOne(t, doc, "SELECT a\n  FROM t", Reply{Scope: ScopeInsert, Body: "\n WHERE"}, true)
	if !strings.HasPrefix(c.ParseError, "Syntax error: Unexpected end of script") {
		t.Errorf("parse error %q", c.ParseError)
	}

	// A draft that did not parse before is not checked.
	draft := "SELECT a FROM t WHERE\n"

	_, c = checkOne(t, draft, "SELECT a FROM t WHERE", Reply{Scope: ScopeInsert, Body: " AND"}, true)
	if c.ParseError != "" {
		t.Errorf("draft checked: %q", c.ParseError)
	}

	// Template tags parse through bqlang's template support.
	tmpl := "SELECT a\n  FROM {{ ref('orders') }}\n"

	_, c = checkOne(t, tmpl, "SELECT a\n  FROM {{ ref('orders') }}",
		Reply{Scope: ScopeStatement, Body: "SELECT a\n  FROM {{ ref('orders') }}\n WHERE x = {{ var('x') }}"}, true)
	if c.ParseError != "" {
		t.Errorf("template: %q", c.ParseError)
	}
}

func TestCheckDocument(t *testing.T) {
	doc := "SELECT 1;\n\nSELECT 2;"

	p, c := checkOne(t, doc, "SELECT 2", Reply{Scope: ScopeDocument, Body: "select 1;\nselect 3;"}, true)
	if got := p.Apply(c.Edit); got != "SELECT 1;\n\nSELECT 3;" || !c.Formatted {
		t.Errorf("got %q, formatted %v", got, c.Formatted)
	}
}

// docStatements are the byte spans of the "SELECT …" statements of doc,
// each up to its semicolon or, without one, the end of its line, as
// bqpls reports them. Every round moves past the statement it found.
func docStatements(doc string) []Span {
	var out []Span

	for i := 0; i < len(doc); {
		j := strings.Index(doc[i:], "SELECT")
		if j < 0 {
			break
		}

		start := i + j

		end := strings.IndexByte(doc[start:], ';')
		if end < 0 {
			if end = strings.IndexByte(doc[start:], '\n'); end < 0 {
				end = len(doc) - start
			}
		}

		out = append(out, Span{start, start + end})
		i = start + max(end, 1)
	}

	return out
}

// checkDocument checks a whole-document answer with the statements known.
func checkDocument(t *testing.T, doc, answer string) (Prompt, Checked) {
	t.Helper()

	p, err := Build(Request{Doc: doc, Statements: docStatements(doc), Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	e, _ := p.Place(Reply{Scope: ScopeDocument, Body: answer})

	return p, Check(p, e, ScopeDocument, nil, true)
}

// A document answer is formatted whole, the statements it left alone
// included.
func TestCheckDocumentWhole(t *testing.T) {
	doc := "select   a from t;\n\nSELECT b\n  FROM u;\n\nselect   c from v;\n"
	answer := "select   a from t;\n\nselect b, x from u;\n\nselect   c from v;\n"

	p, c := checkDocument(t, doc, answer)

	want := "SELECT a\n  FROM t;\n\nSELECT b, x\n  FROM u;\n\nSELECT c\n  FROM v;\n"
	if got := p.Apply(c.Edit); got != want || !c.Formatted || c.ParseError != "" {
		t.Errorf("got %q (formatted %v, parse %q)", got, c.Formatted, c.ParseError)
	}
}

// When the whole query does not parse, a document answer is checked and
// formatted on the statements it changes: the others keep their layout.
func TestCheckDocumentNarrowed(t *testing.T) {
	doc := "select   a from t where;\n\nSELECT b\n  FROM u;\n\nselect   c from v;\n"
	answer := "select   a from t where;\n\nselect b, x from u;\n\nselect   c from v;\n"

	p, c := checkDocument(t, doc, answer)

	want := "select   a from t where;\n\nSELECT b, x\n  FROM u;\n\nselect   c from v;\n"
	if got := p.Apply(c.Edit); got != want || !c.Formatted || c.ParseError != "" {
		t.Errorf("got %q (formatted %v, parse %q)", got, c.Formatted, c.ParseError)
	}

	if got := regionTexts(p, answer); !slices.Equal(got, []string{"SELECT b\n  FROM u;\n"}) {
		t.Errorf("regions %q", got)
	}
}

// regionTexts are the snapshot's text of each changed region.
func regionTexts(p Prompt, answer string) []string {
	var out []string
	for _, r := range p.changedRegions(answer) {
		out = append(out, p.doc[r.before.Start:r.before.End])
	}

	return out
}

// A statement that does not parse elsewhere in a draft does not hide a
// break in the statement the answer changed.
func TestCheckDocumentNarrowedParse(t *testing.T) {
	doc := "SELECT a FROM t WHERE;\n\nSELECT b\n  FROM u;\n"
	answer := "SELECT a FROM t WHERE;\n\nSELECT b\n  FROM u WHERE;\n"

	if _, c := checkDocument(t, doc, answer); !strings.HasPrefix(c.ParseError, "Syntax error") {
		t.Errorf("parse error %q", c.ParseError)
	}

	// Checked whole, the same draft is skipped: it never parsed.
	p, err := Build(Request{Doc: doc, Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	e, _ := p.Place(Reply{Scope: ScopeDocument, Body: answer})
	if c := Check(p, e, ScopeDocument, nil, true); c.ParseError != "" {
		t.Errorf("whole-document check of a draft: %q", c.ParseError)
	}
}

// Each change widens to the statements on its lines; separate changes
// stay separate regions.
func TestCheckDocumentNarrowedWidening(t *testing.T) {
	doc := "SELECT 1;\n-- note\nSELECT 2;\nSELECT 3;\n\n"

	for _, c := range []struct {
		name, answer string
		regions      []string
	}{
		{"two statements", "SELECT 1;\n-- note\nSELECT 20;\nSELECT 30;\n\n", []string{"SELECT 2;\nSELECT 3;\n"}},
		{"comment", "SELECT 1;\n-- a longer note\nSELECT 2;\nSELECT 3;\n\n", []string{"-- note\n"}},
		// An inserted line may belong to the statement on either side.
		{"inserted statement", "SELECT 1;\n-- note\nSELECT 2;\nSELECT 9;\nSELECT 3;\n\n", []string{"SELECT 2;\nSELECT 3;\n"}},
		// A change at each end is two small regions, not one spanning
		// the query: the first statement, and the dropped blank line.
		{"both ends", "SELECT 10;\n-- note\nSELECT 2;\nSELECT 3;\n", []string{"SELECT 1;\n", "\n"}},
		{"no change", doc, nil},
	} {
		p, err := Build(Request{Doc: doc, Statements: docStatements(doc), Instruction: "x"})
		if err != nil {
			t.Fatal(err)
		}

		if got := regionTexts(p, c.answer); !slices.Equal(got, c.regions) {
			t.Errorf("%s: regions %q, want %q", c.name, got, c.regions)
		}
	}
}

// For any change, putting each region's answer text in place of its
// snapshot text rebuilds the answer, and the regions are ordered,
// disjoint and on line boundaries.
func TestChangedRegionsProperty(t *testing.T) {
	doc := "SELECT 1;\n-- a\nSELECT 2 FROM t;\n\nSELECT 3; SELECT 4;\nSELECT 5\n"
	p, err := Build(Request{Doc: doc, Statements: docStatements(doc), Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	atLine := func(s string, i int) bool { return i == 0 || i == len(s) || s[i-1] == '\n' }

	for i := 0; i <= len(doc); i++ {
		for j := i; j <= len(doc) && j <= i+12; j++ {
			for _, ins := range []string{"", "X", "\n", ";\nSELECT 9;"} {
				answer := doc[:i] + ins + doc[j:] + "\n"

				var b strings.Builder

				at := 0
				for _, r := range p.changedRegions(answer) {
					if r.before.Start < at || r.before.End < r.before.Start || r.after.End < r.after.Start ||
						!atLine(doc, r.before.Start) || !atLine(doc, r.before.End) {
						t.Fatalf("replace [%d,%d) with %q: bad region %+v", i, j, ins, r)
					}

					b.WriteString(doc[at:r.before.Start])
					b.WriteString(answer[r.after.Start:r.after.End])
					at = r.before.End
				}

				b.WriteString(doc[at:])

				if b.String() != answer {
					t.Fatalf("replace [%d,%d) with %q: regions rebuild %q", i, j, ins, b.String())
				}
			}
		}
	}
}

func TestFitFormatted(t *testing.T) {
	for _, c := range []struct{ orig, formatted, want string }{
		{"select 1;", "SELECT 1\n", "SELECT 1;"},
		{"select 1;\n", "SELECT 1\n", "SELECT 1;\n"},
		{"select 1", "SELECT 1\n", "SELECT 1"},
		{"select 1;\nselect 2;", "SELECT 1;\n\nSELECT 2;\n", "SELECT 1;\n\nSELECT 2;"},
	} {
		if got := fitFormatted(c.orig, c.formatted); got != c.want {
			t.Errorf("fitFormatted(%q, %q) = %q, want %q", c.orig, c.formatted, got, c.want)
		}
	}
}

// A document answer up to wholeFormatBytes is formatted whole; one byte
// over, only the statement it changed is.
func TestCheckWholeFormatBound(t *testing.T) {
	const stmt = "SELECT   a FROM t;\n" // unformatted

	answerOf := func(n int) (doc, answer string) {
		head, edited := "SELECT   b FROM u;\n", "SELECT b, c FROM u;\n"
		body := strings.Repeat(stmt, (n-len(edited)-64)/len(stmt))
		pad := "-- " + strings.Repeat("x", n-len(edited)-len(body)-4) + "\n" // makes the answer n bytes

		return head + body + pad, edited + body + pad
	}

	for _, c := range []struct {
		name  string
		n     int
		whole bool
	}{{"at the bound", wholeFormatBytes, true}, {"over the bound", wholeFormatBytes + 1, false}} {
		doc, answer := answerOf(c.n)
		if len(answer) != c.n {
			t.Fatalf("%s: answer is %d bytes", c.name, len(answer))
		}

		p, chk := checkDocument(t, doc, answer)
		got := p.Apply(chk.Edit)

		if !strings.HasPrefix(got, "SELECT b, c\n  FROM u;\n") || !chk.Formatted {
			t.Errorf("%s: edited statement not formatted: %.40q", c.name, got)
		}

		if kept := strings.Contains(got, stmt); kept == c.whole {
			t.Errorf("%s: untouched statements kept their layout %v, want %v", c.name, kept, !c.whole)
		}
	}
}
