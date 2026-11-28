package app

import (
	"encoding/json"
	"testing"
)

func TestDocCostKeepsEstimateWithErrors(t *testing.T) {
	// bqls replaces the summary with "Invalid SQL" when a statement has an
	// error, but its code lenses still show both statements' estimates.
	raw := `{"summary":"Invalid SQL (Ln 3)","status":"error","formattedBytes":"2.00 MiB","formattedCost":"<$0.01",
		"errorCount":1,"errors":[{"line":3,"column":8,"source":"semantic","message":"Unrecognized name: wrod [at 1:8]"}],
		"statements":[{"label":"Est. 1.00 MiB (<$0.01)","source":"dry_run"},{"label":"Est. ≤ 1.00 MiB (<$0.01, offline)","source":"offline"}]}`

	var c DocCost
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}

	if got := c.Estimate(); got != "Est. ≤ 2.00 MiB (<$0.01, offline)" {
		t.Errorf("estimate = %q", got)
	}

	if !c.Errored() || c.ErrorTitle() != "1 error in this query" {
		t.Errorf("errors: %v %q", c.Errored(), c.ErrorTitle())
	}

	errs, more := c.ErrorList()
	if len(errs) != 1 || errs[0].Where() != "Line 3, column 8" || errs[0].Line != 3 || errs[0].Column != 8 ||
		errs[0].Message != "Unrecognized name: wrod" || more != "" {
		t.Errorf("list = %+v more %q", errs, more)
	}

	if (CostError{Line: 4}).Where() != "Line 4" || (CostError{}).Where() != "" {
		t.Error("partial positions")
	}
}

func TestDocCostSummaries(t *testing.T) {
	one := DocCost{Summary: "Est. 5 B", Statements: []CostStatement{{Label: "Est. 5 B ($0.00)", Source: "dry_run"}}}
	if one.Estimate() != "Est. 5 B ($0.00)" || one.Errored() || one.ErrorTitle() != "" {
		t.Errorf("one = %q %v", one.Estimate(), one.Errored())
	}

	dry := DocCost{
		FormattedBytes: "3 KiB", FormattedCost: "$0.00", ExceedsThreshold: true,
		Statements: []CostStatement{{Source: "dry_run"}, {Source: "dry_run"}},
	}
	if dry.Estimate() != "⚠ Est. 3 KiB ($0.00)" {
		t.Errorf("dry = %q", dry.Estimate())
	}

	// Nothing to estimate: no estimate, only the errors.
	bad := DocCost{Summary: "Invalid SQL", ErrorCount: 7}
	for i := range 7 {
		bad.Errors = append(bad.Errors, CostError{Line: i + 1, Message: "Syntax error"})
	}

	if bad.Estimate() != "" || bad.ErrorTitle() != "7 errors in this query" {
		t.Errorf("bad = %q %q", bad.Estimate(), bad.ErrorTitle())
	}

	errs, more := bad.ErrorList()
	if len(errs) != maxListedErrors || errs[0].Where() != "Line 1" || errs[0].Message != "Syntax error" || more != "and 2 more" {
		t.Errorf("list = %+v more %q", errs, more)
	}

	if (DocCost{Summary: "—"}).Estimate() != "—" {
		t.Error("empty document summary not kept")
	}
}
