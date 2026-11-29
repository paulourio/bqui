package compose

import (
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

func TestCheckKeepsUnformattedLayout(t *testing.T) {
	doc := "select a,count(*) n from t group by a\n"

	_, c := checkOne(t, doc, "select a,count(*) n from t group by a",
		Reply{Scope: ScopeStatement, Body: "select a,count(*) n from t group by a having n>1"}, true)

	if c.Formatted || c.Edit.Text != "select a,count(*) n from t group by a having n>1" {
		t.Errorf("an unformatted statement was formatted: %+v", c)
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

// A document answer is checked and formatted on the statements it
// changes: the others keep their layout, formatted or not.
func TestCheckDocumentNarrowed(t *testing.T) {
	doc := "select   a from t;\n\nSELECT b\n  FROM u;\n\nselect   c from v;\n"
	answer := "select   a from t;\n\nselect b, x from u;\n\nselect   c from v;\n"

	p, c := checkDocument(t, doc, answer)

	want := "select   a from t;\n\nSELECT b, x\n  FROM u;\n\nselect   c from v;\n"
	if got := p.Apply(c.Edit); got != want || !c.Formatted || c.ParseError != "" {
		t.Errorf("got %q (formatted %v, parse %q)", got, c.Formatted, c.ParseError)
	}

	if r := p.changedRegion(answer); doc[r.Start:r.End] != "SELECT b\n  FROM u;" {
		t.Errorf("region %q", doc[r.Start:r.End])
	}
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

// A change across two statements, or in a comment between statements,
// widens the region to the statements and lines it touches.
func TestCheckDocumentNarrowedWidening(t *testing.T) {
	doc := "SELECT 1;\n-- note\nSELECT 2;\nSELECT 3;\n"

	for _, c := range []struct {
		name, answer, region string
	}{
		{"two statements", "SELECT 1;\n-- note\nSELECT 20;\nSELECT 30;\n", "SELECT 2;\nSELECT 3;"},
		{"comment", "SELECT 1;\n-- a longer note\nSELECT 2;\nSELECT 3;\n", "-- note"},
		// The insertion lands at the start of SELECT 3, whose answer
		// counterpart "SELECT 9;\nSELECT 3;" parses on its own.
		{"inserted statement", "SELECT 1;\n-- note\nSELECT 2;\nSELECT 9;\nSELECT 3;\n", "SELECT 3;"},
	} {
		p, err := Build(Request{Doc: doc, Statements: docStatements(doc), Instruction: "x"})
		if err != nil {
			t.Fatal(err)
		}

		if r := p.changedRegion(c.answer); doc[r.Start:r.End] != c.region {
			t.Errorf("%s: region %q, want %q", c.name, doc[r.Start:r.End], c.region)
		}
	}
}

// For any change, the region holds it: the snapshot and the answer agree
// outside it, and it starts and ends on line boundaries.
func TestChangedRegionProperty(t *testing.T) {
	doc := "SELECT 1;\n-- a\nSELECT 2 FROM t;\n\nSELECT 3; SELECT 4;\nSELECT 5\n"
	p, err := Build(Request{Doc: doc, Statements: docStatements(doc), Instruction: "x"})
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i <= len(doc); i++ {
		for j := i; j <= len(doc) && j <= i+12; j++ {
			for _, ins := range []string{"", "X", "\n", ";\nSELECT 9;"} {
				answer := doc[:i] + ins + doc[j:]
				r := p.changedRegion(answer)
				afterEnd := len(answer) - (len(doc) - r.End)

				ok := r.Start <= r.End && afterEnd >= r.Start &&
					doc[:r.Start] == answer[:r.Start] && doc[r.End:] == answer[afterEnd:] &&
					(r.Start == 0 || doc[r.Start-1] == '\n') && (r.End == len(doc) || doc[r.End] == '\n')
				if !ok {
					t.Fatalf("replace [%d,%d) with %q: region %+v", i, j, ins, r)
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
