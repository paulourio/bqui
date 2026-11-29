package app

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
)

func syntaxProblem(at string) Problem {
	return Explain(&bq.QueryError{Status: 400, Reason: "invalidQuery", Message: `Syntax error: Unexpected identifier "SELEC" at ` + at})
}

func TestPlaceRunErrorAtPosition(t *testing.T) {
	// A statement at the cursor that starts on document line 40.
	e := PlaceRunError(syntaxProblem("[1:3]"), "  SELEC x", RunOrigin{Line: 39}, "", "")
	if e.Line != 40 || e.Column != 3 || e.Problem.Hint != "Line 40, column 3 in the editor." {
		t.Errorf("at cursor: %+v", e)
	}

	if e.Message != `Syntax error: Unexpected identifier "SELEC"` || !strings.HasSuffix(e.Problem.Detail, "at [1:3]") {
		t.Errorf("message %q, detail %q", e.Message, e.Problem.Detail)
	}

	// The whole text: the server's position is the editor's.
	e = PlaceRunError(syntaxProblem("[2:1]"), "SELECT 1;\nSELEC x", RunOrigin{}, "", "")
	if e.Line != 2 || e.Column != 1 || e.Problem.Hint != "" {
		t.Errorf("whole text: %+v", e)
	}

	// An existing hint is kept above the position.
	p := syntaxProblem("[1:1]")
	p.Hint = "Check it."

	if e = PlaceRunError(p, "SELEC", RunOrigin{Line: 2}, "", ""); e.Problem.Hint != "Check it.\nLine 3, column 1 in the editor." {
		t.Errorf("hint %q", e.Problem.Hint)
	}

	if e = PlaceRunError(syntaxProblem("[3:1]"), "SELEC", RunOrigin{}, "", ""); e.Placed() {
		t.Errorf("outside the SQL: %+v", e)
	}

	if e = PlaceRunError(Explain(&bq.QueryError{Reason: "invalidQuery", Message: "No position"}), "SELEC", RunOrigin{}, "", ""); e.Placed() {
		t.Errorf("no position: %+v", e)
	}
}

func TestRunErrorMoveToRewritesHint(t *testing.T) {
	p := syntaxProblem("[1:3]")
	p.Hint = "Check it."

	e := PlaceRunError(p, "  SELEC x", RunOrigin{Line: 39}, "", "")

	// Two lines inserted above the statement.
	e.MoveTo(RunError{Line: 42, Column: 3})

	if e.Line != 42 || e.Column != 3 || e.Problem.Hint != "Check it.\nLine 42, column 3 in the editor." {
		t.Errorf("moved: %+v", e)
	}

	// Moved back onto the server's own position: no position line.
	e.MoveTo(RunError{Line: 1, Column: 3})

	if e.Problem.Hint != "Check it." {
		t.Errorf("at the server position: hint %q", e.Problem.Hint)
	}

	// An object reference has no server position and never gets one.
	d := PlaceRunError(deniedProblem("Table bqui-demo:secret.forbidden"), "SELECT a FROM `bqui-demo.secret.forbidden`", RunOrigin{}, "", "")
	before := d.Problem.Hint
	d.MoveTo(RunError{Line: 5, Column: 15, EndLine: 5, EndColumn: 43})

	if d.Line != 5 || d.EndColumn != 43 || d.Problem.Hint != before {
		t.Errorf("object moved: %+v (hint %q, was %q)", d, d.Problem.Hint, before)
	}
}

func deniedProblem(name string) Problem {
	return Explain(&bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: " + name + ": User does not have permission."})
}

func TestPlaceRunErrorAtObject(t *testing.T) {
	sql := "SELECT 1;\nSELECT a FROM `bqui-demo.secret.forbidden`;"

	e := PlaceRunError(deniedProblem("Table bqui-demo:secret.forbidden"), sql, RunOrigin{}, "", "")
	if e.Line != 2 || e.Column != 15 || e.EndLine != 2 || e.EndColumn != 15+len("`bqui-demo.secret.forbidden`") {
		t.Errorf("backticked: %+v", e)
	}

	// dataset.table resolved in the billing project; the origin's
	// character shifts only the first line.
	e = PlaceRunError(deniedProblem("Table p:d.t"), "SELECT a FROM d.t", RunOrigin{Line: 3, Character: 4}, "p", "")
	if e.Line != 4 || e.Column != 19 || e.EndColumn != 22 {
		t.Errorf("partial name: %+v", e)
	}

	// A dataset error underlines the first table of that dataset.
	e = PlaceRunError(deniedProblem("Dataset p:d"), "SELECT a FROM p.other.t, p.d.u", RunOrigin{}, "", "")
	if e.Line != 1 || e.Column != 26 || e.EndColumn != 31 {
		t.Errorf("dataset: %+v", e)
	}

	// A CTE named like the table is not the table.
	e = PlaceRunError(deniedProblem("Table p:d.t"), "WITH t AS (SELECT 1)\nSELECT a FROM t", RunOrigin{}, "", "p.d")
	if e.Placed() {
		t.Errorf("CTE: %+v", e)
	}

	// The same name in another dataset is skipped for the real one.
	e = PlaceRunError(deniedProblem("Table p:d.t"), "SELECT a FROM p.x.t JOIN p.d.t", RunOrigin{}, "", "")
	if e.Line != 1 || e.Column != 26 {
		t.Errorf("second occurrence: %+v", e)
	}
}

// The reference search stops at maxRefScanBytes and maxRefCandidates;
// controls just under each bound are placed.
func TestPlaceRunErrorBounds(t *testing.T) {
	p := deniedProblem("Table p:d.t")
	ref := "SELECT a FROM p.d.t"

	pad := func(n int) string { return "--" + strings.Repeat("x", n-3) + "\n" }

	under := pad(maxRefScanBytes-len(ref)) + ref
	if len(under) != maxRefScanBytes {
		t.Fatalf("len %d", len(under))
	}

	if e := PlaceRunError(p, under, RunOrigin{}, "", ""); !e.Placed() {
		t.Error("just under maxRefScanBytes: not placed")
	}

	if e := PlaceRunError(p, pad(maxRefScanBytes-len(ref)+1)+ref, RunOrigin{}, "", ""); e.Placed() {
		t.Error("over maxRefScanBytes: placed")
	}

	decoys := func(n int) string { return strings.Repeat("SELECT p.x.t;\n", n) + ref }

	if e := PlaceRunError(p, decoys(maxRefCandidates-1), RunOrigin{}, "", ""); !e.Placed() {
		t.Error("15 decoys: not placed")
	}

	if e := PlaceRunError(p, decoys(maxRefCandidates+1), RunOrigin{}, "", ""); e.Placed() {
		t.Error("17 decoys: placed")
	}
}

func TestEditorNote(t *testing.T) {
	local := DocCost{ErrorCount: 1, Errors: []CostError{{Line: 3, Column: 3, Source: "bqls", Message: "Syntax error: Unexpected identifier \"SELEC\" [at 3:3]"}}}

	title, errs, more, ok := EditorNote(local, nil)
	if !ok || title != "1 error in this query" || len(errs) != 1 || errs[0].Message != `Syntax error: Unexpected identifier "SELEC"` || more != "" {
		t.Errorf("local only: %q %+v %q %v", title, errs, more, ok)
	}

	run := &RunError{Problem: Problem{Title: "Syntax error"}, Line: 3, Column: 3, Message: `Syntax error: Unexpected identifier "SELEC"`}

	title, errs, more, ok = EditorNote(DocCost{}, run)
	if !ok || title != "Syntax error" || len(errs) != 1 || errs[0].Source != "bigquery" || errs[0].Where() != "Line 3, column 3" || more != "" {
		t.Errorf("run only: %q %+v %q %v", title, errs, more, ok)
	}

	// The same error found by both is listed once.
	if _, errs, _, _ = EditorNote(local, run); len(errs) != 1 || errs[0].Source != "bigquery" {
		t.Errorf("dedupe: %+v", errs)
	}

	many := DocCost{ErrorCount: 8}
	for i := range 7 {
		many.Errors = append(many.Errors, CostError{Line: i + 10, Column: 1, Message: "e"})
	}

	title, errs, more, ok = EditorNote(many, run)
	if !ok || title != "Syntax error" || len(errs) != maxListedErrors || errs[0].Source != "bigquery" || more != "and 4 more" {
		t.Errorf("both: %q %d rows %q %v", title, len(errs), more, ok)
	}

	if _, _, _, ok = EditorNote(DocCost{}, &RunError{Problem: Problem{Title: "Syntax error"}}); ok {
		t.Error("unplaced run error and no local errors: shown")
	}
}

// The fake reports a syntax error at the real position of SELEC and a
// denied table, as BigQuery would.
func TestFakeQueryErrors(t *testing.T) {
	err := fakeQueryError("SELECT 1;\n\n  SELEC broken;")
	p := Explain(err)

	if p.Title != "Syntax error" || p.Pos != (SQLPos{3, 3}) {
		t.Errorf("syntax: %+v", p)
	}

	p = Explain(fakeQueryError("SELECT a FROM `bqui-demo.secret.forbidden`"))
	if p.Title != "Permission denied" || p.Object != (bq.TableRef{Project: FakeProject, Dataset: "secret", Table: "forbidden"}) {
		t.Errorf("forbidden: %+v", p)
	}

	if err := fakeQueryError("SELECT 1"); err != nil {
		t.Errorf("clean: %v", err)
	}
}
