package app

import (
	"fmt"
	"strings"
)

// CostJumpFactor is the multiplier above which an edit's scan increase triggers
// a status-bar warning (strictly greater than 10×).
const CostJumpFactor int64 = 10

// CostJumpFloorBytes is the smallest size a jump is measured from. BigQuery
// bills at least 10 MiB per table read, so smaller estimates, 0 B among
// them, count as 10 MiB: "0 B → 900 MiB" warns, "2 MiB → 30 MiB" does not.
const CostJumpFloorBytes int64 = 10 << 20

// CostDisplay is what the status bar's cost estimate segment shows after a
// bqpls/queryCost update or partition-filter diagnostic update.
type CostDisplay struct {
	Text    string
	ToolTip string
	Warning bool
	// Jump reports that an edit increased estimated scan bytes by >10×.
	Jump bool
	// MissingPartitionFilter reports that a table requiring a partition
	// filter is read without one.
	MissingPartitionFilter bool
}

// CostWatcher tracks a window's open document estimates to warn when an edit
// increases estimated scan bytes by more than 10× or drops a required
// partition filter. Switching documents resets the baseline so opening a
// larger query never triggers a false jump warning.
type CostWatcher struct {
	doc          string
	lastCost     DocCost
	hasCost      bool
	shownCost    DocCost
	hasShownCost bool
	hasBase      bool
	baseBytes    int64 // last non-warning baseline estimate (0 B is one)
	baseOffline  bool  // baseBytes is bqpls' offline upper bound, not a dry run
	jumpActive   bool
	jumpFrom     int64
	jumpTo       int64
	partMessages []string // BQP001 diagnostic messages on the current document
}

// Reset clears all tracked document state, baseline bytes and warnings
// unconditionally (e.g. when opening another document).
func (w *CostWatcher) Reset() {
	*w = CostWatcher{}
}

// SetDocument switches the tracked document and resets the jump baseline and
// partition-filter state. The same document again, in any letter case,
// keeps them.
func (w *CostWatcher) SetDocument(doc string) {
	doc = costDocKey(doc)
	if doc == w.doc {
		return
	}

	*w = CostWatcher{doc: doc}
}

// costDocKey is the key a document URI is tracked under, lowercased, so
// the editor's spelling (file:///Users/…) and every report's compare
// equal (macOS volumes ignore letter case).
func costDocKey(uri string) string { return strings.ToLower(uri) }

// AcknowledgeRun advances the baseline to the latest estimate when the user
// runs the query, clearing an active >10× jump warning. A missing required
// partition filter warning stays until the SQL is fixed.
func (w *CostWatcher) AcknowledgeRun() CostDisplay {
	if w.jumpActive && w.jumpTo > 0 {
		w.baseBytes = w.jumpTo
	}

	w.clearJump()

	return w.Display()
}

// OnCost processes a bqpls/queryCost update for the open document and returns
// the updated status-bar display.
func (w *CostWatcher) OnCost(c DocCost) CostDisplay {
	if c.URI != "" {
		norm := costDocKey(c.URI)
		if w.doc == "" {
			w.doc = norm
		} else if norm != w.doc {
			w.SetDocument(norm)
		}
	}

	w.lastCost = c
	w.hasCost = true

	// A report with SQL errors totals only some statements, and one with no
	// statements has no estimate yet; neither moves the baseline. A clean
	// report of 0 B does: the query reads no partition.
	if len(c.Statements) > 0 && !c.Errored() {
		w.track(effectiveCostBytes(c), isOfflineCost(c), c.Status == "ok" && !c.Pending)
	}

	w.updateShownCost(c)

	return w.Display()
}

func (w *CostWatcher) updateShownCost(c DocCost) {
	if isTerminalCostFailure(c) {
		w.shownCost = DocCost{}
		w.hasShownCost = false
		w.clearJump()

		return
	}

	if len(c.Statements) == 0 {
		// Clearing the document (no statements, no errors, not pending)
		// clears the shown estimate and any active jump warning. Mid-edit
		// errors or pending dry runs keep any established estimate so the
		// status bar does not flash empty.
		if !c.Errored() && !c.Pending && c.Status != "pending" {
			w.shownCost = DocCost{}
			w.hasShownCost = false
			w.clearJump()
		}

		return
	}

	// An intermediate offline upper bound (while a background dry run is still
	// pending, or in legacy reports omitting Status) never replaces an
	// established non-offline estimate; a settled Status=="ok" offline report
	// (!c.Pending, e.g. Jinja template or bigquery_api_enabled=false) updates
	// the baseline and shown estimate normally.
	if isOfflineCost(c) && (c.Pending || c.Status == "pending" || c.Status == "") &&
		w.hasBase && !w.baseOffline && w.hasShownCost && !isOfflineCost(w.shownCost) {
		return
	}

	// A mid-edit error report totals only the statements that parsed, so keep
	// any established estimate steady until the SQL parses cleanly again.
	if c.Errored() && w.hasShownCost {
		return
	}

	w.shownCost = c
	w.hasShownCost = true
}

func isTerminalCostFailure(c DocCost) bool {
	if c.Status == "unavailable" {
		return true
	}

	if len(c.Statements) > 0 || !c.Errored() {
		return false
	}

	hasTerminal := false

	for _, e := range c.Errors {
		if isRequiredPartitionFilterError(e.Message) {
			return false
		}

		if e.Source == costSourceDryRun || e.Source == "config" {
			hasTerminal = true
		}
	}

	return hasTerminal
}

// track compares an estimate with the baseline when both are of the same
// kind. After each edit bqpls publishes the offline upper bound (whole
// tables, no partition pruning) until the debounced dry run returns, so an
// offline bound never counts against a dry-run baseline: it would flash a
// false jump after every edit of a pruned query. A dry run replaces an
// offline baseline without a comparison.
func (w *CostWatcher) track(bytes int64, offline, settled bool) {
	if w.hasBase && offline != w.baseOffline {
		if !offline || settled {
			w.clearJump()
			w.setBase(bytes, offline)
		}

		return
	}

	switch {
	case w.jumpActive:
		if exceedsJump(bytes, max(w.jumpFrom, CostJumpFloorBytes)) {
			w.jumpTo = bytes
		} else {
			// The edit brought the scan back within 10× of the baseline.
			w.clearJump()
			w.setBase(bytes, offline)
		}
	case w.hasBase && exceedsJump(bytes, max(w.baseBytes, CostJumpFloorBytes)):
		w.jumpActive = true
		w.jumpFrom = w.baseBytes
		w.jumpTo = bytes
	default:
		w.setBase(bytes, offline)
	}
}

func (w *CostWatcher) setBase(bytes int64, offline bool) {
	w.hasBase, w.baseBytes, w.baseOffline = true, bytes, offline
}

func (w *CostWatcher) clearJump() {
	w.jumpActive = false
	w.jumpFrom = 0
	w.jumpTo = 0
}

// OnPartitionFilter updates the BQP001 required-partition-filter diagnostic
// messages for uri and returns the updated display. Updates for another
// document are ignored.
func (w *CostWatcher) OnPartitionFilter(uri string, messages []string) (CostDisplay, bool) {
	norm := costDocKey(uri)
	if w.doc != "" && norm != "" && norm != w.doc {
		return CostDisplay{}, false
	}

	if w.doc == "" && norm != "" {
		w.doc = norm
	}

	if len(messages) == 0 {
		w.partMessages = nil
	} else {
		w.partMessages = append(w.partMessages[:0], messages...)
	}

	return w.Display(), true
}

// Display renders the current status-bar text, tooltip and warning flags.
// Text is "" when there is no estimate and nothing to warn about.
func (w *CostWatcher) Display() CostDisplay {
	est := ""
	if w.hasShownCost {
		est = w.shownCost.Estimate()
	}

	partErrs := w.partitionFilterReasons()
	missingPart := len(partErrs) > 0

	if !w.jumpActive && !missingPart {
		return CostDisplay{
			Text:    est,
			ToolTip: "Estimated bytes processed (bqpls dry run)",
		}
	}

	d := CostDisplay{
		Warning:                true,
		Jump:                   w.jumpActive,
		MissingPartitionFilter: missingPart,
	}

	var (
		parts []string
		tips  []string
	)

	if w.jumpActive {
		fromStr := Bytes(w.jumpFrom)
		toStr := Bytes(w.jumpTo)
		parts = append(parts, fromStr+" → "+toStr)

		if w.jumpFrom > 0 {
			ratio := float64(w.jumpTo) / float64(w.jumpFrom)
			tips = append(tips, fmt.Sprintf("Cost jump: edit increased estimated scan %.1f× (%s → %s)", ratio, fromStr, toStr))
		} else {
			tips = append(tips, fmt.Sprintf("Cost jump: edit increased estimated scan from %s to %s", fromStr, toStr))
		}
	} else if est != "" {
		parts = append(parts, est)
	}

	if missingPart {
		parts = append(parts, "Partition filter required")
		tips = append(tips, "Required partition filter missing: "+strings.Join(partErrs, "; "))
	}

	d.Text = strings.Join(parts, " · ") + " ⚠"
	d.ToolTip = strings.Join(tips, "\n")

	return d
}

// exceedsJump checks newBytes > prevBytes * CostJumpFactor without int64 overflow.
func exceedsJump(newBytes, prevBytes int64) bool {
	if prevBytes <= 0 || newBytes <= 0 {
		return false
	}

	q := newBytes / CostJumpFactor
	r := newBytes % CostJumpFactor

	return q > prevBytes || (q == prevBytes && r > 0)
}

// isOfflineCost reports whether any statement's estimate is bqpls' offline
// upper bound; the document total then is one too.
func isOfflineCost(c DocCost) bool {
	if c.Source == costSourceOffline {
		return true
	}

	for _, st := range c.Statements {
		if st.Source == costSourceOffline {
			return true
		}
	}

	return false
}

func effectiveCostBytes(c DocCost) int64 {
	if c.TotalBytesProcessed > 0 {
		return c.TotalBytesProcessed
	}

	var sum int64
	for _, st := range c.Statements {
		if st.BytesProcessed > 0 {
			sum += st.BytesProcessed
		}
	}

	return sum
}

func (w *CostWatcher) partitionFilterReasons() []string {
	if len(w.partMessages) > 0 {
		return w.partMessages
	}

	if !w.hasCost {
		return nil
	}

	var out []string

	for _, e := range w.lastCost.Errors {
		if isRequiredPartitionFilterError(e.Message) {
			out = append(out, e.Message)
		}
	}

	return out
}

func isRequiredPartitionFilterError(msg string) bool {
	low := strings.ToLower(msg)

	return strings.Contains(low, "without a filter over column") && strings.Contains(low, "partition elimination")
}
