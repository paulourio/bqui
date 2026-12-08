package app

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/editor"
)

// DiagSeverity classifies a problem in the Diagnostics tab, ordered from most
// to least severe.
type DiagSeverity int

// Diagnostic severities, matching LSP severity ordering.
const (
	DiagError   DiagSeverity = 1
	DiagWarning DiagSeverity = 2
	DiagInfo    DiagSeverity = 3
	DiagHint    DiagSeverity = 4
)

// Label returns a concise severity word.
func (s DiagSeverity) Label() string {
	switch s {
	case DiagError:
		return "Error"
	case DiagWarning:
		return "Warning"
	case DiagInfo:
		return "Info"
	case DiagHint:
		return "Hint"
	default:
		return "Error"
	}
}

const (
	// MaxDiagnosticSummaryRunes bounds the single-line summary shown in a
	// Diagnostics table cell; the full bounded message stays in Message.
	MaxDiagnosticSummaryRunes = 512
	// MaxDiagnosticBadgeCount caps the number formatted in the Diags tab label
	// ("Diags (999+)") so the tab segment width stays bounded.
	MaxDiagnosticBadgeCount = 999
)

// DiagnosticRow is one problem shown in the Diagnostics tab.
type DiagnosticRow struct {
	Severity DiagSeverity
	Line     int    // 1-based line (0 = unplaced)
	Column   int    // 1-based column (0 = unknown)
	Code     string // rule or category code (e.g. "BQP001", "CV04", "syntax")
	Source   string // origin (e.g. "bqls", "bqlint", "bigquery")
	Summary  string // single-line cell text, <= MaxDiagnosticSummaryRunes
	Message  string // bounded full message for tooltip and Copy
}

// Where formats the 1-based line and column as "14:9" ("14" without column,
// "" when unplaced).
func (r DiagnosticRow) Where() string {
	switch {
	case r.Line <= 0:
		return ""
	case r.Column <= 0:
		return strconv.Itoa(r.Line)
	default:
		return strconv.Itoa(r.Line) + ":" + strconv.Itoa(r.Column)
	}
}

// CodeLabel returns Code when present, falling back to Source.
func (r DiagnosticRow) CodeLabel() string {
	if r.Code != "" {
		return r.Code
	}

	return r.Source
}

// Diagnostics is the merged, bounded set of query problems for the open query.
type Diagnostics struct {
	Rows     []DiagnosticRow // len <= editor.MaxDiagnostics
	Total    int
	Errors   int
	Warnings int
	Infos    int // Info + Hint
}

// Truncated reports whether Rows was cut at editor.MaxDiagnostics.
func (d Diagnostics) Truncated() bool { return d.Total > len(d.Rows) }

// TabLabel returns the bottom tab segment label: "Diags", "Diags (3)", or
// "Diags (999+)" past MaxDiagnosticBadgeCount.
func (d Diagnostics) TabLabel() string {
	if d.Total <= 0 {
		return "Diags"
	}

	if d.Total > MaxDiagnosticBadgeCount {
		return fmt.Sprintf("Diags (%d+)", MaxDiagnosticBadgeCount)
	}

	return fmt.Sprintf("Diags (%d)", d.Total)
}

// HeaderSummary describes the counts shown in the Diagnostics tab header.
func (d Diagnostics) HeaderSummary(filter string, shown int) string {
	if strings.TrimSpace(filter) != "" {
		if d.Total == 1 {
			return fmt.Sprintf("%d of 1 problem", shown)
		}

		return fmt.Sprintf("%d of %d problems", shown, d.Total)
	}

	if d.Total == 0 {
		return "No problems"
	}

	var parts []string
	if d.Errors > 0 {
		parts = append(parts, countNoun(d.Errors, "error", "errors"))
	}

	if d.Warnings > 0 {
		parts = append(parts, countNoun(d.Warnings, "warning", "warnings"))
	}

	if d.Infos > 0 {
		parts = append(parts, countNoun(d.Infos, "hint", "hints"))
	}

	if len(parts) == 0 {
		parts = append(parts, countNoun(d.Total, "problem", "problems"))
	}

	s := strings.Join(parts, ", ")
	if d.Truncated() {
		s += fmt.Sprintf(" (showing %d of %d)", len(d.Rows), d.Total)
	}

	return s
}

func countNoun(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}

	return strconv.Itoa(n) + " " + many
}

// Filter returns the rows matching every whitespace-separated term in query
// (case-insensitive) across severity, location, code, source, or message.
func (d Diagnostics) Filter(query string) []DiagnosticRow {
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return d.Rows
	}

	out := make([]DiagnosticRow, 0, len(d.Rows))
	for _, r := range d.Rows {
		if rowMatchesTerms(r, terms) {
			out = append(out, r)
		}
	}

	return out
}

func rowMatchesTerms(r DiagnosticRow, terms []string) bool {
	sev := strings.ToLower(r.Severity.Label())
	where := strings.ToLower(r.Where())
	code := strings.ToLower(r.Code)
	src := strings.ToLower(r.Source)
	msg := strings.ToLower(r.Message)

	for _, term := range terms {
		if !strings.Contains(msg, term) &&
			!strings.Contains(code, term) &&
			!strings.Contains(src, term) &&
			!strings.Contains(where, term) &&
			!strings.Contains(sev, term) {
			return false
		}
	}

	return true
}

// BuildDiagnostics merges bqpls LSP diagnostics, dry-run cost errors (when
// costMatchesDoc is true), and a placed or active editor run error into a
// deduplicated, severity-sorted, bounded Diagnostics snapshot.
func BuildDiagnostics(lsp editor.DiagnosticList, cost DocCost, costMatchesDoc bool, run *RunError) Diagnostics {
	rows := make([]DiagnosticRow, 0, len(lsp.Diagnostics)+2)

	for _, item := range lsp.Diagnostics {
		rows = append(rows, makeDiagnosticRow(
			DiagSeverity(item.Severity),
			item.Line, item.Column,
			item.Code, item.Source, item.Message,
		))
	}

	out := Diagnostics{
		Total:    lsp.Total,
		Errors:   lsp.Errors,
		Warnings: lsp.Warnings,
		Infos:    lsp.Infos + lsp.Hints,
	}

	// Merge a failed editor run's error if not already represented at the same
	// position and summary.
	if cand, ok := runDiagnosticRow(run); ok && !hasMatchingError(rows, cand, true) {
		rows = append(rows, cand)
		out.Total++
		out.Errors++
	}

	// Merge dry-run / local DocCost errors that bqpls did not already publish
	// at the same line and column.
	if costMatchesDoc {
		for _, ce := range cost.Errors {
			src := cmp.Or(ce.Source, "bqpls")
			cand := makeDiagnosticRow(DiagError, max(ce.Line, 0), max(ce.Column, 0), "", src, ce.Message)
			if cand.Summary == "" || hasMatchingError(rows, cand, false) {
				continue
			}

			rows = append(rows, cand)
			out.Total++
			out.Errors++
		}
	}

	slices.SortStableFunc(rows, compareDiagnosticRows)

	if len(rows) > editor.MaxDiagnostics {
		rows = slices.Clone(rows[:editor.MaxDiagnostics])
	}

	out.Rows = rows

	return out
}

func runDiagnosticRow(run *RunError) (DiagnosticRow, bool) {
	if run == nil {
		return DiagnosticRow{}, false
	}

	msg := cmp.Or(
		strings.TrimSpace(run.Message),
		strings.TrimSpace(run.Problem.Detail),
		strings.TrimSpace(run.Problem.Title),
	)
	if msg == "" {
		return DiagnosticRow{}, false
	}

	return makeDiagnosticRow(DiagError, max(run.Line, 0), max(run.Column, 0), "", "bigquery", msg), true
}

func hasMatchingError(rows []DiagnosticRow, cand DiagnosticRow, requireSameSummary bool) bool {
	for _, r := range rows {
		if r.Severity != DiagError {
			continue
		}

		if r.Line == cand.Line && r.Column == cand.Column {
			if !requireSameSummary || strings.EqualFold(r.Summary, cand.Summary) {
				return true
			}
		}

		if (r.Line == 0 || cand.Line == 0) && strings.EqualFold(r.Summary, cand.Summary) {
			return true
		}
	}

	return false
}

func compareDiagnosticRows(a, b DiagnosticRow) int {
	if c := cmp.Compare(a.Severity, b.Severity); c != 0 {
		return c
	}

	if c := cmp.Compare(a.Line, b.Line); c != 0 {
		return c
	}

	if c := cmp.Compare(a.Column, b.Column); c != 0 {
		return c
	}

	if c := cmp.Compare(a.Code, b.Code); c != 0 {
		return c
	}

	return cmp.Compare(a.Summary, b.Summary)
}

func makeDiagnosticRow(sev DiagSeverity, line, col int, code, source, message string) DiagnosticRow {
	clean := strings.TrimSpace(statementPos.ReplaceAllString(message, ""))
	clean = cutRunes(clean, editor.MaxDiagnosticMessageRunes)
	summary := cutRunes(strings.Join(strings.Fields(clean), " "), MaxDiagnosticSummaryRunes)

	if sev < DiagError || sev > DiagHint {
		sev = DiagError
	}

	return DiagnosticRow{
		Severity: sev,
		Line:     max(line, 0),
		Column:   max(col, 0),
		Code:     cutRunes(strings.TrimSpace(code), editor.MaxDiagnosticCodeRunes),
		Source:   cutRunes(strings.TrimSpace(source), editor.MaxDiagnosticCodeRunes),
		Summary:  summary,
		Message:  clean,
	}
}

func cutRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s
	}

	count := 0
	cutAt := 0

	for i := 0; i < len(s); {
		_, w := utf8.DecodeRuneInString(s[i:])
		count++

		if count == maxRunes-1 {
			cutAt = i + w
		}

		if count > maxRunes {
			return s[:cutAt] + "…"
		}

		i += w
	}

	return s
}

// FormatDiagnosticsCopy formats rows for the pasteboard, enforcing MaxCopyBytes.
// When the formatted text would exceed MaxCopyBytes, ok is false and
// bytesNeeded reports the offending size for ValueTooLarge.
func FormatDiagnosticsCopy(rows []DiagnosticRow) (text string, bytesNeeded int, ok bool) {
	if len(rows) == 0 {
		return "", 0, true
	}

	var b strings.Builder

	for _, r := range rows {
		line := formatDiagnosticCopyLine(r)
		next := b.Len() + len(line) + 1

		if next > MaxCopyBytes {
			return "", next, false
		}

		b.WriteString(line)
		b.WriteByte('\n')
	}

	return b.String(), b.Len(), true
}

func formatDiagnosticCopyLine(r DiagnosticRow) string {
	var b strings.Builder
	b.WriteByte('[')
	b.WriteString(r.Severity.Label())
	b.WriteByte(']')

	if w := r.Where(); w != "" {
		b.WriteByte(' ')
		b.WriteString(w)
	}

	if c := r.CodeLabel(); c != "" {
		b.WriteByte(' ')
		b.WriteString(c)
	}

	if r.Message != "" {
		b.WriteString(": ")
		b.WriteString(r.Message)
	}

	return b.String()
}
