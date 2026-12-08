package app

import (
	"fmt"
	"regexp"
	"strconv"
)

// DocCost is bqls' bqpls/queryCost notification for the open document: the
// per-statement estimates (the same ones its code lenses show) and the
// local SQL errors it found.
type DocCost struct {
	URI                 string          `json:"uri"`
	Version             int             `json:"version"`
	Summary             string          `json:"summary"`
	Status              string          `json:"status"`
	Pending             bool            `json:"pending"`
	TotalBytesProcessed int64           `json:"totalBytesProcessed"`
	TotalBytesBilled    int64           `json:"totalBytesBilled"`
	FormattedBytes      string          `json:"formattedBytes"`
	FormattedCost       string          `json:"formattedCost"`
	Source              string          `json:"source"`
	ExceedsThreshold    bool            `json:"exceedsThreshold"`
	ErrorCount          int             `json:"errorCount"`
	Errors              []CostError     `json:"errors"`
	Statements          []CostStatement `json:"statements"`
}

// CostError is one local SQL error (1-based line and column; 0 = unknown).
type CostError struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Source  string `json:"source"`
	Message string `json:"message"`
}

// CostStatement is one statement's estimate.
type CostStatement struct {
	Label             string `json:"label"`
	Source            string `json:"source"`
	BytesProcessed    int64  `json:"bytesProcessed"`
	FormattedBytes    string `json:"formattedBytes"`
	PartitionFiltered bool   `json:"partitionFiltered"`
}

// costSourceDryRun marks estimates BigQuery computed (not offline bounds).
const costSourceDryRun = "dry_run"

// costSourceOffline marks bqls' offline upper bounds: whole-table sizes from
// metadata, with no partition pruning.
const costSourceOffline = "offline"

// statementPos is the "[at 1:1]" suffix bqls' parser adds: a position
// within the statement, which contradicts the document line shown first.
var statementPos = regexp.MustCompile(`\s*\[at \d+:\d+\]$`)

// maxListedErrors caps the errors spelled out in ErrorDetail.
const maxListedErrors = 5

// Estimate is the document's total estimate, built like bqls builds its
// summary but kept when some statement has an error: bqls then replaces
// the summary with "Invalid SQL" while its code lenses still show each
// statement's estimate, so the toolbar and the editor disagreed.
func (c DocCost) Estimate() string {
	switch len(c.Statements) {
	case 0:
		if c.ErrorCount > 0 {
			return ""
		}

		return c.Summary
	case 1:
		return c.Statements[0].Label
	}

	prefix := "Est."
	if c.ExceedsThreshold {
		prefix = "⚠ Est."
	}

	for _, st := range c.Statements {
		if st.Source != costSourceDryRun {
			return fmt.Sprintf("%s ≤ %s (%s, offline)", prefix, c.FormattedBytes, c.FormattedCost)
		}
	}

	return fmt.Sprintf("%s %s (%s)", prefix, c.FormattedBytes, c.FormattedCost)
}

// Errored reports whether bqls found SQL errors.
func (c DocCost) Errored() bool { return c.ErrorCount > 0 || len(c.Errors) > 0 }

func (c DocCost) errorCount() int { return max(c.ErrorCount, len(c.Errors)) }

// ErrorTitle heads the error bar under the editor ("1 error in this
// query"): matter-of-fact, since unfinished SQL is the normal case.
func (c DocCost) ErrorTitle() string {
	switch n := c.errorCount(); n {
	case 0:
		return ""
	case 1:
		return "1 error in this query"
	default:
		return strconv.Itoa(n) + " errors in this query"
	}
}

// ErrorList returns the first errors to spell out (messages cleaned up)
// and how many more were left out ("and 2 more").
func (c DocCost) ErrorList() (errs []CostError, more string) {
	errs = make([]CostError, 0, min(len(c.Errors), maxListedErrors))

	for i, e := range c.Errors {
		if i == maxListedErrors {
			break
		}

		e.Message = statementPos.ReplaceAllString(e.Message, "")
		errs = append(errs, e)
	}

	if extra := c.errorCount() - len(errs); extra > 0 {
		more = "and " + strconv.Itoa(extra) + " more"
	}

	return errs, more
}

// Where is "Line 2, column 5" ("" when unknown).
func (e CostError) Where() string {
	switch {
	case e.Line > 0 && e.Column > 0:
		return "Line " + strconv.Itoa(e.Line) + ", column " + strconv.Itoa(e.Column)
	case e.Line > 0:
		return "Line " + strconv.Itoa(e.Line)
	}

	return ""
}
