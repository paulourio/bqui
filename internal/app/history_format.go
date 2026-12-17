package app

import (
	"fmt"
	"math"
	"strings"

	"github.com/paulourio/bqui/internal/store"
)

// JobCostTotals summarizes slot time across listed History jobs.
type JobCostTotals struct {
	SlotMs          int64
	Priced          int // rows counted with SlotMs > 0
	SkippedChildren int // child jobs skipped because their parent script is also listed
}

// SumJobSlotMs totals slot time across rows, skipping any script child job
// whose parent job is also present in rows so script slot time is not
// double-counted. When a filter matches only child jobs without their parent,
// those children are included.
func SumJobSlotMs(rows []JobRow) JobCostTotals {
	var hasChild bool
	for i := range rows {
		if rows[i].ParentJobID != "" {
			hasChild = true

			break
		}
	}

	var listed map[string]struct{}
	if hasChild {
		listed = make(map[string]struct{}, len(rows))
		for i := range rows {
			if id := rows[i].Ref.JobID; id != "" {
				listed[id] = struct{}{}
			}
		}
	}

	var out JobCostTotals
	for i := range rows {
		r := &rows[i]
		if r.ParentJobID != "" {
			if _, hasParent := listed[r.ParentJobID]; hasParent {
				out.SkippedChildren++

				continue
			}
		}

		if r.SlotMs > 0 {
			out.SlotMs = addInt64Sat(out.SlotMs, r.SlotMs)
			out.Priced++
		}
	}

	return out
}

// RunCostTotals summarizes slot time across listed local runs.
type RunCostTotals struct {
	SlotMs int64
	Priced int // runs with recorded SlotMs > 0
}

// SumRunSlotMs totals recorded slot time across local runs.
func SumRunSlotMs(runs []store.Run) RunCostTotals {
	var out RunCostTotals
	for i := range runs {
		if runs[i].SlotMs > 0 {
			out.SlotMs = addInt64Sat(out.SlotMs, runs[i].SlotMs)
			out.Priced++
		}
	}

	return out
}

func addInt64Sat(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}

	return a + b
}

// FormatHistoryHeaderCount builds the History header's count/cost summary and
// tooltip for the jobs scopes (My jobs / Project jobs).
func FormatHistoryHeaderCount(n int, hasMore bool, cut, cutTip string, totals JobCostTotals, pricing Pricing) (text, tip string) {
	more := ""
	if hasMore {
		more = "+"
	}

	text = CountInt(int64(n)) + more + " jobs"

	var costTip string
	if n > 0 && pricing.Shown() {
		cost := pricing.Format(pricing.Cost(totals.SlotMs))
		text += " · " + cost + more

		costTip = fmt.Sprintf("Slot-time cost of %s listed %s: %s (%s at %s)",
			CountInt(int64(n)), pluralWord(n, "job", "jobs"), cost, FormatSlotTime(totals.SlotMs), pricing.Rate())
		if hasMore {
			costTip += "; scroll to load more"
		}

		if totals.SkippedChildren > 0 {
			costTip += fmt.Sprintf(" (%s script %s already included in parent)",
				CountInt(int64(totals.SkippedChildren)), pluralWord(totals.SkippedChildren, "child", "children"))
		}
	}

	if cut != "" {
		text += " · " + cut
	}

	switch {
	case costTip != "" && cutTip != "":
		tip = costTip + "\n" + cutTip
	case costTip != "":
		tip = costTip
	default:
		tip = cutTip
	}

	return text, tip
}

// FormatRunsHeaderCount builds the History header's count/cost summary and
// tooltip for the Runs scope. When no listed run has recorded slot time (e.g.
// runs recorded before slot_ms was stored), the cost total is omitted.
func FormatRunsHeaderCount(n int, more bool, totals RunCostTotals, pricing Pricing) (text, tip string) {
	plus := ""
	if more {
		plus = "+"
	}

	text = CountInt(int64(n)) + plus + " runs"

	if n > 0 && pricing.Shown() && totals.SlotMs > 0 {
		cost := pricing.Format(pricing.Cost(totals.SlotMs))
		text += " · " + cost + plus

		tip = fmt.Sprintf("Slot-time cost: %s (%s at %s)", cost, FormatSlotTime(totals.SlotMs), pricing.Rate())
		if totals.Priced < n {
			tip += fmt.Sprintf(" across %s of %s runs with recorded slot time",
				CountInt(int64(totals.Priced)), CountInt(int64(n)))
		}

		if more {
			tip += "; list capped at newest runs"
		}
	}

	return text, tip
}

func pluralWord(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}

	return plural
}

// StatementBadgeKind categorizes an inline query-column pill for visual
// styling.
type StatementBadgeKind uint8

// Statement badge categories.
const (
	BadgeNone        StatementBadgeKind = iota
	BadgeRead                           // SELECT (when hidden behind comments or a long WITH)
	BadgeScript                         // SCRIPT
	BadgeDML                            // INSERT, UPDATE, MERGE
	BadgeDestructive                    // DELETE, DROP, TRUNCATE
	BadgeDDL                            // CTAS, CREATE, ALTER
	BadgeData                           // LOAD, EXTRACT, COPY, EXPORT
	BadgeOther                          // CALL, ASSERT, transactions, etc.
)

// StatementBadge is the optional inline pill shown ahead of a job's SQL
// summary in History's Query column.
type StatementBadge struct {
	Label string
	Full  string // full BigQuery statement or job type for tooltips
	Kind  StatementBadgeKind
}

// badgeProbeBytes bounds how far into the collapsed SQL summary we look for a
// visible SELECT or FROM keyword before deciding to show a SELECT badge.
const badgeProbeBytes = 48

// JobQueryBadge returns the inline statement badge for row's Query cell, or a
// zero StatementBadge when the cell needs no badge. Plain SELECT queries whose
// leading summary already shows SELECT or FROM omit the badge; hidden SELECTs
// (leading comments or long WITH clauses) and all non-SELECT or non-query jobs
// show a compact pill.
func JobQueryBadge(row JobRow, summary string) StatementBadge {
	if _, ok := ResortLabel(row.SQL); ok {
		return StatementBadge{}
	}

	if _, ok := DeriveLabel(row.SQL); ok {
		return StatementBadge{}
	}

	stmt := strings.ToUpper(strings.TrimSpace(row.Statement))
	if stmt == "" {
		typ := strings.ToUpper(strings.TrimSpace(row.Type))
		if typ == "" || typ == "QUERY" {
			return StatementBadge{}
		}

		return StatementBadge{Label: typ, Full: typ, Kind: BadgeData}
	}

	if stmt == "SELECT" {
		if hasLeadingSelectOrFrom(summary, badgeProbeBytes) {
			return StatementBadge{}
		}

		return StatementBadge{Label: "SELECT", Full: "SELECT", Kind: BadgeRead}
	}

	label, kind := compactStatement(stmt)

	return StatementBadge{Label: label, Full: stmt, Kind: kind}
}

// JobQueryTip returns the tooltip for a History Query cell: the full statement
// or job type (when a badge is shown) followed by sqlTip.
func JobQueryTip(badge StatementBadge, sqlTip string) string {
	if badge.Full == "" {
		return sqlTip
	}

	if sqlTip == "" {
		return badge.Full
	}

	return badge.Full + "\n" + sqlTip
}

func compactStatement(stmt string) (string, StatementBadgeKind) {
	switch stmt {
	case "SCRIPT":
		return "SCRIPT", BadgeScript
	case "CREATE_TABLE_AS_SELECT":
		return "CTAS", BadgeDDL
	case "CREATE_MATERIALIZED_VIEW":
		return "CREATE MV", BadgeDDL
	case "INSERT", "UPDATE", "MERGE":
		return stmt, BadgeDML
	case "DELETE":
		return "DELETE", BadgeDestructive
	case "TRUNCATE_TABLE":
		return "TRUNCATE", BadgeDestructive
	case "EXPORT_DATA":
		return "EXPORT", BadgeData
	case "LOAD_DATA":
		return "LOAD", BadgeData
	case "BEGIN_TRANSACTION":
		return "BEGIN TXN", BadgeOther
	case "COMMIT_TRANSACTION":
		return "COMMIT", BadgeOther
	case "ROLLBACK_TRANSACTION":
		return "ROLLBACK", BadgeOther
	}

	switch {
	case strings.HasPrefix(stmt, "CREATE_"):
		return "CREATE", BadgeDDL
	case strings.HasPrefix(stmt, "ALTER_"):
		return "ALTER", BadgeDDL
	case strings.HasPrefix(stmt, "DROP_"):
		return "DROP", BadgeDestructive
	default:
		return strings.ReplaceAll(stmt, "_", " "), BadgeOther
	}
}

// hasLeadingSelectOrFrom reports whether s contains a whole-word ASCII
// "SELECT" or "FROM" (case-insensitive) starting within its first maxBytes.
func hasLeadingSelectOrFrom(s string, maxBytes int) bool {
	i := 0
	for i < len(s) && i < maxBytes {
		if !isASCIIWord(s[i]) {
			i++

			continue
		}

		start := i
		for i < len(s) && isASCIIWord(s[i]) {
			i++
		}

		word := s[start:i]
		if strings.EqualFold(word, "SELECT") || strings.EqualFold(word, "FROM") {
			return true
		}
	}

	return false
}

func isASCIIWord(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
