package app

import (
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// RunNodeLabel labels a run node of the job tree by its start, local
// time: "Today 14:32", "Yesterday 17:20", else "Dec 8 14:32".
func RunNodeLabel(started, now time.Time) string {
	s, n := started.Local(), now.Local()
	clock := s.Format("15:04")

	sy, sm, sd := s.Date()
	ny, nm, nd := n.Date()

	switch {
	case sy == ny && sm == nm && sd == nd, s.After(n):
		return "Today " + clock
	}

	if yy, ym, yd := n.AddDate(0, 0, -1).Date(); sy == yy && sm == ym && sd == yd {
		return "Yesterday " + clock
	}

	return s.Format("Jan 2 15:04")
}

// PastNode is a past run as the job tree lists it.
type PastNode struct {
	Run    store.Run
	Script *Script // its statements once listed (nil: not listed)
	Error  string  // why they could not be listed ("" none)
}

// JobTree is what the job tree lists: the current run's rows
// (JobListRows, nil without one) and the query's past runs.
type JobTree struct {
	Current      []JobListRow
	CurrentStart time.Time  // zero: unknown (the root keeps its label)
	CurrentJob   string     // a past run of this job is the current one: not listed twice
	Past         []PastNode // newest first (PastRuns)
	Cut          bool       // runs of the window were left out (PastRuns)
}

// Tooltip lines of past run nodes.
const (
	pastCutNote       = "Older runs of the last 24 hours are not listed"
	pastListingFailed = "Statements could not be listed: "
	// pastErrorBytes caps a failed past run's error line in its tooltip.
	pastErrorBytes = 200
)

// Rows are the tree's nodes in tree order: run nodes newest first by
// start, each followed by its statements. Past runs that started
// PastRunWindow or more before now are left out.
func (t JobTree) Rows(now time.Time) []JobListRow {
	cur := t.Current
	if len(cur) > 0 && !t.CurrentStart.IsZero() {
		cur = append([]JobListRow(nil), cur...)
		cur[0].Label = RunNodeLabel(t.CurrentStart, now)
	}

	var rows []JobListRow

	placed := len(cur) == 0

	last := -1 // the last listed past node, which carries the cut note
	listed := func(n PastNode) bool {
		// The window applies at each build, not only when the runs were
		// read: a tree open for long drops the runs that age out.
		return (n.Run.JobID != t.CurrentJob || t.CurrentJob == "") && n.Run.Started.After(now.Add(-PastRunWindow))
	}

	for i, n := range t.Past {
		if listed(n) {
			last = i
		}
	}

	for i, n := range t.Past {
		if !listed(n) {
			continue
		}

		// The current run takes its place by its start; ties and an
		// unknown start keep it first.
		if !placed && (t.CurrentStart.IsZero() || !t.CurrentStart.Before(n.Run.Started)) {
			rows, placed = append(rows, cur...), true
		}

		rows = append(rows, pastRows(n, now, t.Cut && i == last)...)
	}

	if !placed {
		rows = append(rows, cur...)
	}

	return rows
}

// pastRows are a past run's root and, once listed, its statements.
func pastRows(n PastNode, now time.Time, cut bool) []JobListRow {
	r := n.Run
	root := JobListRow{
		Stmt: -1, Group: -1, InGroup: -1, Past: r.ID, Label: RunNodeLabel(r.Started, now),
		State: pastState(r.State), Duration: r.Elapsed, Lazy: r.Script && n.Script == nil,
	}

	tip := []string{r.JobID}
	if root.State == StatementFailed && r.Error != "" {
		line, _, _ := strings.Cut(r.Error, "\n")
		line, _ = clipText(line, pastErrorBytes)
		tip = append(tip, "Failed: "+line)
	}

	if n.Error != "" {
		tip = append(tip, pastListingFailed+n.Error)
	}

	if cut {
		tip = append(tip, pastCutNote)
	}

	root.ToolTip = strings.Join(tip, "\n")

	if n.Script == nil {
		return []JobListRow{root}
	}

	sts := scriptRows(*n.Script, r.SQL, now)
	rows := make([]JobListRow, 0, len(sts)+1)
	rows = append(rows, root)

	for _, s := range sts {
		s.Past = r.ID
		rows = append(rows, s)
	}

	return rows
}

// pastState is a recorded run's state as the job tree shows it.
func pastState(state string) string {
	switch state {
	case "done":
		return StatementDone
	case "failed":
		return StatementFailed
	case "cancelled":
		return StatementCancelled
	}

	return StatementUnknown
}
