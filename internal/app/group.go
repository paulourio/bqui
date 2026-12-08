package app

import (
	"fmt"
	"strconv"
	"time"
)

// Statements BigQuery runs more than once (a loop body, a procedure
// called repeatedly) are grouped in the job tree: the user decided so on
// 2026-12-06 (PLAN rev. 3.1, "Grouped statements"). BigQuery gives no
// iteration index, so runs are numbered in order of execution within
// their group ("#2 of 6").

// StatementKey is a statement's source identity: its whole stack of
// frames, each frame's procedure and start, leaf first. The leaf alone
// is not enough: every EXECUTE IMMEDIATE statement's leaf is the same
// ("Dynamic SQL" at 1:1, live check 2026-12-06), only its outer frame
// tells where it ran. So the runs at one EXECUTE IMMEDIATE group, and a
// procedure's statement called from two CALLs makes two groups.
type StatementKey struct {
	Stack string
}

// Key is the statement's source identity: its frames (Stack), else, for
// a statement listed without them, its leaf.
func (st Statement) Key() StatementKey {
	if st.Stack != "" {
		return StatementKey{Stack: st.Stack}
	}

	return StatementKey{Stack: frameKey(st.Procedure, st.Leaf)}
}

// frameKey is one stack frame's part of a key.
func frameKey(procedure string, at SQLPos) string {
	return procedure + "@" + strconv.Itoa(at.Line) + ":" + strconv.Itoa(at.Column)
}

// StatementGroup is the runs of one source statement, in execution order.
type StatementGroup struct {
	Key  StatementKey
	Runs []int // indexes into Script.Statements
	// Partial says the listing was cut (MaxChildJobs) where older runs
	// of this statement may be: shown as "×N+".
	Partial bool
}

// GroupStatements groups s's statements by Key, in order of first
// execution. A statement without a position is a group of its own.
func GroupStatements(s Script) []StatementGroup {
	var (
		out   []StatementGroup
		index = map[StatementKey]int{}
	)

	for i, st := range s.Statements {
		k := st.Key()
		if st.Stack == "" && st.Leaf.Line <= 0 {
			out = append(out, StatementGroup{Key: k, Runs: []int{i}})

			continue
		}

		g, ok := index[k]
		if !ok {
			g = len(out)
			index[k] = g
			out = append(out, StatementGroup{Key: k})
		}

		out[g].Runs = append(out[g].Runs, i)
	}

	if s.Cut {
		for g := range out {
			out[g].Partial = mayHaveCutRuns(out[g].Runs)
		}
	}

	return out
}

// mayHaveCutRuns reports a statement whose first listed run is near the
// cut: closer to the listing's start than the widest gap between two of
// its listed runs, so an older run fits before it; a statement listed
// once may have run before the cut when it is the first job listed.
func mayHaveCutRuns(runs []int) bool {
	switch len(runs) {
	case 0:
		return false
	case 1:
		return runs[0] == 0
	}

	gap := 0
	for k := 1; k < len(runs); k++ {
		gap = max(gap, runs[k]-runs[k-1])
	}

	return runs[0] < gap
}

// MarkHandled returns s with each failed statement marked Handled when a
// later job ran after it or the script succeeded: an EXCEPTION handler
// caught it (live check 2026-12-06). The failure that ended the script
// stays plain.
func MarkHandled(s Script, scriptSucceeded bool) Script {
	s.Statements = append([]Statement(nil), s.Statements...)

	for i := range s.Statements {
		st := &s.Statements[i]
		st.Handled = st.State == StatementFailed && (i < len(s.Statements)-1 || scriptSucceeded)
	}

	return s
}

// GroupHandled is a group's state when only handled failures stand out:
// the group ran, and some runs failed, each caught.
const GroupHandled = "handled"

// GroupState is the state a group's icon shows: running if a run is
// going; failed if its latest run failed unhandled; GroupHandled if any
// run failed, caught; else the latest run's.
func GroupState(s Script, g StatementGroup) string {
	handled := false

	for _, i := range g.Runs {
		switch st := s.Statements[i]; {
		case st.State == StatementRunning || st.State == StatementPending:
			return StatementRunning
		case st.Handled:
			handled = true
		}
	}

	last := s.Statements[g.Runs[len(g.Runs)-1]]

	switch {
	case last.State == StatementFailed && !last.Handled:
		return StatementFailed
	case handled:
		return GroupHandled
	}

	return last.State
}

// GroupFailures counts a group's failed runs.
func GroupFailures(s Script, g StatementGroup) int {
	n := 0

	for _, i := range g.Runs {
		if s.Statements[i].State == StatementFailed {
			n++
		}
	}

	return n
}

// GroupLabel names a group in the job tree: "×3  SELECT i AS odd", "×150+"
// when the cut may hide runs.
func GroupLabel(s Script, g StatementGroup) string {
	return groupLabel(s, g, "")
}

func groupLabel(s Script, g StatementGroup, scriptSQL string) string {
	plus := ""
	if g.Partial {
		plus = "+"
	}

	return fmt.Sprintf("×%d%s  %s", len(g.Runs), plus, treeDesc(s.Statements[g.Runs[0]], scriptSQL))
}

// RunLabel names run k (0-based) of a group of n: "#2 of 6".
func RunLabel(k, n int) string { return fmt.Sprintf("#%d of %d", k+1, n) }

// GroupSummary is Job info for a picked group: its runs, failures,
// handled failures, bytes, slot time and first and last end time.
func GroupSummary(s Script, g StatementGroup, f Formatter) []Section {
	var (
		bytes, slot     int64
		failed, handled int
		first, last     time.Time
	)

	for _, i := range g.Runs {
		st := s.Statements[i]
		bytes += st.Processed
		slot += st.SlotMs

		if st.State == StatementFailed {
			failed++

			if st.Handled {
				handled++
			}
		}

		if !st.Ended.IsZero() {
			if first.IsZero() || st.Ended.Before(first) {
				first = st.Ended
			}

			if st.Ended.After(last) {
				last = st.Ended
			}
		}
	}

	runs := CountInt(int64(len(g.Runs)))
	if g.Partial {
		runs += "+ (the listing keeps the newest " + CountInt(MaxChildJobs) + " jobs)"
	}

	sec := Section{Title: "Statement runs"}
	sec.add("Statement", s.Statements[g.Runs[0]].FirstLine(statementLabelBytes))
	sec.add("Runs", runs)
	sec.add("Failed", CountInt(int64(failed)))
	sec.add("Failed, handled", CountInt(int64(handled)))
	sec.add("Bytes processed", Bytes(bytes))
	if slot > 0 {
		sec.add("Slot time", (time.Duration(slot) * time.Millisecond).String())

		if f.Pricing.Shown() {
			sec.add("Slot-time cost", f.Pricing.Format(f.Pricing.Cost(slot)))
		}
	}

	if !first.IsZero() {
		sec.add("First run ended", first.In(f.loc()).Format(time.DateTime))
		sec.add("Last run ended", last.In(f.loc()).Format(time.DateTime))
	}

	return []Section{sec}
}
