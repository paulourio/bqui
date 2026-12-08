package app

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/editor"
)

func TestBuildDiagnosticsMergeDedupeAndSort(t *testing.T) {
	lsp := editor.DiagnosticList{
		URI:      "file:///queries/a.sql",
		Total:    3,
		Errors:   1,
		Warnings: 1,
		Hints:    1,
		Diagnostics: []editor.Diagnostic{
			{Severity: editor.SeverityHint, Line: 2, Column: 1, Code: "AL01", Source: "bqlint", Message: "Implicit alias"},
			{Severity: editor.SeverityWarning, Line: 8, Column: 6, Code: "BQP001", Source: "bqls", Message: "Table\n  requires partition filter"},
			{Severity: editor.SeverityError, Line: 14, Column: 9, Code: "catalog", Source: "bqls", Message: "Unrecognized name: usr_id [at 2:9]"},
		},
	}

	// Duplicate cost error at 14:9 is ignored; distinct dry-run error at 20:3 is added.
	cost := DocCost{
		URI:        "file:///queries/a.sql",
		ErrorCount: 2,
		Errors: []CostError{
			{Line: 14, Column: 9, Source: "bqls", Message: "Unrecognized name: usr_id [at 2:9]"},
			{Line: 20, Column: 3, Source: "dry_run", Message: "Table p.d.secret: Access Denied"},
		},
	}

	// Run error at 14:9 with a *different* runtime message is preserved, while
	// repeating the exact same message would dedupe.
	run := &RunError{
		Problem: Problem{Title: "Division by zero"},
		Line:    5,
		Column:  12,
		Message: "division by zero: 1 / 0",
	}

	got := BuildDiagnostics(lsp, cost, true, run)
	if got.Total != 5 || got.Errors != 3 || got.Warnings != 1 || got.Infos != 1 {
		t.Fatalf("counts = total:%d err:%d warn:%d info:%d", got.Total, got.Errors, got.Warnings, got.Infos)
	}

	if got.TabLabel() != "Diags (5)" {
		t.Fatalf("TabLabel = %q, want \"Diags (5)\"", got.TabLabel())
	}

	if got.HeaderSummary("", len(got.Rows)) != "3 errors, 1 warning, 1 hint" {
		t.Fatalf("HeaderSummary = %q", got.HeaderSummary("", len(got.Rows)))
	}

	// Order: Errors sorted by line (5:12, 14:9, 20:3), then Warning (8:6), then Hint (2:1).
	wantOrder := []string{"5:12", "14:9", "20:3", "8:6", "2:1"}
	for i, want := range wantOrder {
		if got.Rows[i].Where() != want {
			t.Fatalf("row %d Where = %q, want %q (%+v)", i, got.Rows[i].Where(), want, got.Rows[i])
		}
	}

	if got.Rows[1].Summary != "Unrecognized name: usr_id" {
		t.Fatalf("statementPos suffix not stripped: %q", got.Rows[1].Summary)
	}

	if got.Rows[3].Summary != "Table requires partition filter" {
		t.Fatalf("multiline summary not collapsed: %q", got.Rows[3].Summary)
	}

	// Filter narrows across code, severity, location, and message.
	bqp := got.Filter("warning bqp001")
	if len(bqp) != 1 || bqp[0].Code != "BQP001" {
		t.Fatalf("Filter(\"warning bqp001\") = %+v", bqp)
	}

	if got.HeaderSummary("warning", len(bqp)) != "1 of 5 problems" {
		t.Fatalf("filtered HeaderSummary = %q", got.HeaderSummary("warning", len(bqp)))
	}

	// Stale cost from a previous document is ignored when costMatchesDoc is false.
	withoutStaleCost := BuildDiagnostics(lsp, cost, false, nil)
	if withoutStaleCost.Total != 3 {
		t.Fatalf("stale cost leaked: total=%d", withoutStaleCost.Total)
	}
}

func TestDiagnosticsSummaryBadgeAndCopyBounds(t *testing.T) {
	// Empty state.
	var empty Diagnostics
	if empty.TabLabel() != "Diags" || empty.HeaderSummary("", 0) != "No problems" {
		t.Fatalf("empty = %q / %q", empty.TabLabel(), empty.HeaderSummary("", 0))
	}

	// Badge bound: control at 999 vs crossing 1000.
	atBadge := Diagnostics{Total: MaxDiagnosticBadgeCount, Errors: MaxDiagnosticBadgeCount}
	if atBadge.TabLabel() != "Diags (999)" {
		t.Fatalf("at badge bound = %q", atBadge.TabLabel())
	}

	overBadge := Diagnostics{Total: MaxDiagnosticBadgeCount + 1, Errors: MaxDiagnosticBadgeCount + 1}
	if overBadge.TabLabel() != "Diags (999+)" {
		t.Fatalf("over badge bound = %q", overBadge.TabLabel())
	}

	// Summary rune cap: control at 512 runes vs crossing 513 runes.
	atSum := makeDiagnosticRow(DiagWarning, 1, 1, "CV04", "bqlint", strings.Repeat("x", MaxDiagnosticSummaryRunes))
	if utf8.RuneCountInString(atSum.Summary) != MaxDiagnosticSummaryRunes || strings.HasSuffix(atSum.Summary, "…") {
		t.Fatalf("control at summary bound was cut: runes=%d", utf8.RuneCountInString(atSum.Summary))
	}

	overSum := makeDiagnosticRow(DiagWarning, 1, 1, "CV04", "bqlint", strings.Repeat("x", MaxDiagnosticSummaryRunes+20))
	if utf8.RuneCountInString(overSum.Summary) != MaxDiagnosticSummaryRunes || !strings.HasSuffix(overSum.Summary, "…") {
		t.Fatalf("over summary bound: runes=%d", utf8.RuneCountInString(overSum.Summary))
	}

	if utf8.RuneCountInString(overSum.Message) != MaxDiagnosticSummaryRunes+20 {
		t.Fatalf("Message should retain up to MaxDiagnosticMessageRunes, got %d", utf8.RuneCountInString(overSum.Message))
	}

	// Copy bound: control under MaxCopyBytes vs crossing MaxCopyBytes.
	one := DiagnosticRow{Severity: DiagError, Line: 10, Column: 2, Code: "BQP001", Message: strings.Repeat("m", 1024)}
	txt, _, ok := FormatDiagnosticsCopy([]DiagnosticRow{one})
	if !ok || !strings.HasPrefix(txt, "[Error] 10:2 BQP001: ") {
		t.Fatalf("FormatDiagnosticsCopy single = ok:%v %q", ok, txt[:min(len(txt), 40)])
	}

	lineLen := len(txt)
	fitCount := MaxCopyBytes / lineLen
	underRows := make([]DiagnosticRow, fitCount)
	for i := range underRows {
		underRows[i] = one
	}

	if _, n, ok := FormatDiagnosticsCopy(underRows); !ok || n > MaxCopyBytes {
		t.Fatalf("copy control under MaxCopyBytes failed: ok=%v bytes=%d", ok, n)
	}

	overRows := append(slices.Clone(underRows), one)
	if copied, needed, ok := FormatDiagnosticsCopy(overRows); ok || copied != "" || needed <= MaxCopyBytes {
		t.Fatalf("copy over MaxCopyBytes did not refuse: ok=%v needed=%d", ok, needed)
	}
}
