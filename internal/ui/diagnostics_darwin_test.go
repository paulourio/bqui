//go:build darwin

package ui

import (
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
)

func TestDiagnosticsPaneBadgeFilterCopyAndBannerLink(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		if tab, _ := bottomTabFor("diags"); tab != TabDiags {
			t.Fatalf("bottomTabFor(\"diags\") = %d, want %d", tab, TabDiags)
		}

		if tab, _ := bottomTabFor("diagnostics"); tab != TabDiags {
			t.Fatalf("bottomTabFor(\"diagnostics\") = %d, want %d", tab, TabDiags)
		}

		if !s.TabSegmentEnabled(TabDiags) {
			t.Fatal("TabDiags should be enabled without an active job")
		}

		seg := segOf(s.tabOrder, TabDiags)
		if seg != 4 || s.Tabs().SegmentLabel(seg) != "Diags" {
			t.Fatalf("initial Diags segment = %d (%q)", seg, s.Tabs().SegmentLabel(seg))
		}

		if s.Diags.SummaryText() != "No problems" || objc.Send[bool](s.Diags.NoteView(), "isHidden") {
			t.Fatalf("empty state: summary=%q noteHidden=%v", s.Diags.SummaryText(), objc.Send[bool](s.Diags.NoteView(), "isHidden"))
		}

		// Inject 1 error, 1 warning, 1 hint -> "Diags (3)".
		s.ApplyDiagnostics(editor.DiagnosticList{
			URI:      "file:///bqui/tab-1.sql",
			Total:    3,
			Errors:   1,
			Warnings: 1,
			Hints:    1,
			Diagnostics: []editor.Diagnostic{
				{Severity: editor.SeverityError, Line: 10, Column: 4, Code: "catalog", Source: "bqls", Message: "Unrecognized name: bad_col"},
				{Severity: editor.SeverityWarning, Line: 18, Column: 6, Code: "BQP001", Source: "bqls", Message: "Table requires a partition filter"},
				{Severity: editor.SeverityHint, Line: 22, Column: 1, Code: "CV04", Source: "bqlint", Message: "Prefer COUNT(*) over COUNT(1)"},
			},
		})

		if got := s.Tabs().SegmentLabel(seg); got != "Diags (3)" {
			t.Fatalf("badge label = %q, want \"Diags (3)\"", got)
		}

		if got := s.Diags.SummaryText(); got != "1 error, 1 warning, 1 hint" {
			t.Fatalf("summary = %q", got)
		}

		if !objc.Send[bool](s.Diags.NoteView(), "isHidden") {
			t.Fatal("empty note stayed visible with 3 rows")
		}

		// GoToRow moves editor target to 1-based line and column.
		s.Diags.GoToRow(1)
		if ln, col := s.Editor.LastGoTo(); ln != 18 || col != 6 {
			t.Fatalf("LastGoTo = %d:%d, want 18:6", ln, col)
		}

		// Copy All puts formatted diagnostics on the pasteboard.
		s.Diags.CopyAll()
		clip := appkit.PasteboardString()
		if !strings.Contains(clip, "[Error] 10:4 catalog: Unrecognized name: bad_col") ||
			!strings.Contains(clip, "[Warning] 18:6 BQP001: Table requires a partition filter") {
			t.Fatalf("CopyAll pasteboard = %q", clip)
		}

		// Filter narrows rows and updates summary; unmatched filter shows note.
		s.Diags.SetFilter("BQP001")
		if len(s.Diags.Rows()) != 1 || s.Diags.SummaryText() != "1 of 3 problems" {
			t.Fatalf("filtered = %d rows, summary %q", len(s.Diags.Rows()), s.Diags.SummaryText())
		}

		s.Diags.SetFilter("no-such-code")
		if len(s.Diags.Rows()) != 0 || objc.Send[bool](s.Diags.NoteView(), "isHidden") || appkit.StringValue(s.Diags.NoteView()) != diagsNoMatchNote {
			t.Fatalf("unmatched filter note = %q (hidden=%v)", appkit.StringValue(s.Diags.NoteView()), objc.Send[bool](s.Diags.NoteView(), "isHidden"))
		}

		s.Diags.SetFilter("")

		// Clearing diagnostics restores "Diags".
		s.ApplyDiagnostics(editor.DiagnosticList{})
		if got := s.Tabs().SegmentLabel(seg); got != "Diags" {
			t.Fatalf("cleared badge label = %q, want \"Diags\"", got)
		}

		// Overflow banner (>5 errors) appends "Show all in Diags" link that opens TabDiags.
		s.SelectTab(TabResults)
		s.ApplyCost(app.DocCost{
			ErrorCount: 7,
			Errors: []app.CostError{
				{Line: 1, Column: 1, Message: "e1"},
				{Line: 2, Column: 1, Message: "e2"},
				{Line: 3, Column: 1, Message: "e3"},
				{Line: 4, Column: 1, Message: "e4"},
				{Line: 5, Column: 1, Message: "e5"},
				{Line: 6, Column: 1, Message: "e6"},
				{Line: 7, Column: 1, Message: "e7"},
			},
		})

		rows := s.SQLErrors.LinkRows()
		if len(rows) != 6 || rows[5] != "Show all in Diags (and 2 more)" {
			t.Fatalf("overflow banner rows = %q", rows)
		}

		objc.Msg(s.SQLErrors.LinkButton(5), "performClick:", objc.Nil)
		if s.SelectedTab() != TabDiags {
			t.Fatalf("clicking Show all in Diags selected tab %d, want %d", s.SelectedTab(), TabDiags)
		}
	})
}
