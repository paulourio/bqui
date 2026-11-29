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
