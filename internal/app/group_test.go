package app

import (
	"strings"
	"testing"
	"time"
)

// loopScript is the live probe of 2026-12-06: a LOOP whose odd turns run
// a SELECT, a failing SELECT an EXCEPTION handler catches and the
// handler's SELECT, then a final SELECT; the parent succeeded.
func loopScript() Script {
	at := func(line, col int) SQLPos { return SQLPos{Line: line, Column: col} }
	st := func(text string, pos SQLPos, state, err string) Statement {
		return Statement{Text: text, Pos: pos, Leaf: pos, State: state, Error: err}
	}

	var s Script

	for _, boom := range []string{"boom 1", "boom 3", "boom 5"} {
		s.Statements = append(s.Statements,
			st("SELECT i AS odd", at(6, 3), StatementDone, ""),
			st("SELECT ERROR(CONCAT('boom ', CAST(i AS STRING))) AS e", at(8, 5), StatementFailed, boom),
			st("SELECT @@error.message AS handled", at(10, 5), StatementDone, ""))
	}

	s.Statements = append(s.Statements, st("SELECT 'after' AS done", at(13, 1), StatementDone, ""))

	for i := range s.Statements {
		s.Statements[i].Number = i + 1
	}

	return s
}

func TestGroupStatements(t *testing.T) {
	s := MarkHandled(loopScript(), true)
	groups := GroupStatements(s)

	if len(groups) != 4 {
		t.Fatalf("%d groups", len(groups))
	}

	want := [][]int{{0, 3, 6}, {1, 4, 7}, {2, 5, 8}, {9}}
	for g, grp := range groups {
		if !equalInts(grp.Runs, want[g]) {
			t.Errorf("group %d runs %v, want %v", g, grp.Runs, want[g])
		}
	}

	if got := GroupLabel(s, groups[0]); got != "×3  SELECT i AS odd" {
		t.Errorf("label %q", got)
	}

	if got := GroupState(s, groups[1]); got != GroupHandled || GroupFailures(s, groups[1]) != 3 {
		t.Errorf("ERROR group: %q, %d failed", got, GroupFailures(s, groups[1]))
	}

	if got := GroupState(s, groups[0]); got != StatementDone {
		t.Errorf("odd group %q", got)
	}

	rows := JobListRows(nil, s, time.Now())
	var labels []string
	for _, r := range rows[1:] {
		labels = append(labels, r.Label)
	}

	if len(rows) != 1+3*4+1 || labels[1] != "#1 of 3" || labels[len(labels)-1] != "10  SELECT 'after' AS done" ||
		rows[1].Group != 0 || rows[2].InGroup != 0 || rows[5].Note != "3 failed" {
		t.Errorf("rows %q", labels)
	}

	if !strings.Contains(rows[6].ToolTip, "Failed, handled: boom 1") {
		t.Errorf("a handled run's tooltip %q", rows[6].ToolTip)
	}
}

// Statements inside one CALLed procedure share the CALL's outer frame but
// keep their own leaf frames: they are not one group.
func TestGroupKeysInProcedures(t *testing.T) {
	call := SQLPos{Line: 5, Column: 1}
	s := Script{Statements: []Statement{
		{Pos: call, Procedure: "p.d.proc", Leaf: SQLPos{Line: 2, Column: 3}},
		{Pos: call, Procedure: "p.d.proc", Leaf: SQLPos{Line: 3, Column: 3}},
		{Pos: call, Procedure: "p.d.other", Leaf: SQLPos{Line: 2, Column: 3}},
		{Pos: call, Procedure: "p.d.proc", Leaf: SQLPos{Line: 2, Column: 3}},
	}}

	groups := GroupStatements(s)
	if len(groups) != 3 || !equalInts(groups[0].Runs, []int{0, 3}) {
		t.Errorf("groups %+v", groups)
	}
}

// A failure that ended the script is plain; one a later job followed, or
// under a succeeded script, was handled.
func TestMarkHandled(t *testing.T) {
	s := Script{Statements: []Statement{{State: StatementFailed}, {State: StatementDone}, {State: StatementFailed}}}

	got := MarkHandled(s, false)
	if !got.Statements[0].Handled || got.Statements[2].Handled {
		t.Errorf("script failed: %+v", got.Statements)
	}

	if got = MarkHandled(s, true); !got.Statements[2].Handled {
		t.Error("script succeeded: the last failure is not handled")
	}

	if s.Statements[0].Handled {
		t.Error("MarkHandled changed its argument")
	}

	g := StatementGroup{Runs: []int{0, 2}}
	if st := GroupState(MarkHandled(s, false), g); st != StatementFailed {
		t.Errorf("latest run failed unhandled: %q", st)
	}
}

// In a cut listing a group whose first listed run is nearer the cut than
// its widest gap may have older runs: "×N+". The control: its first run
// one place past that gap is whole.
func TestGroupPartialUnderCut(t *testing.T) {
	mk := func() Script {
		s := Script{Cut: true}
		for i := range 20 {
			s.Statements = append(s.Statements, Statement{Leaf: SQLPos{Line: 1 + i%7, Column: 1}})
		}

		return s
	}

	groups := GroupStatements(mk())
	if !groups[0].Partial || !strings.HasSuffix(strings.SplitN(GroupLabel(mk(), groups[0]), "  ", 2)[0], "+") {
		t.Errorf("first group of a cut listing: partial %v", groups[0].Partial)
	}

	// Runs at 3, 10, 17 (gap 7): partial while 3 < 7.
	if !groups[3].Partial {
		t.Error("runs from 3 with gap 7: not partial")
	}

	// The control: a group whose first run is at its gap.
	s := Script{Cut: true, Statements: make([]Statement, 12)}
	for i := range s.Statements {
		s.Statements[i].Leaf = SQLPos{Line: 100 + i, Column: 1}
	}

	for _, i := range []int{4, 8} { // runs at 4 and 8: gap 4, first at 4
		s.Statements[i].Leaf = SQLPos{Line: 1, Column: 1}
	}

	for _, grp := range GroupStatements(s) {
		if len(grp.Runs) == 2 && grp.Partial {
			t.Errorf("runs %v: partial, the first run is at the gap", grp.Runs)
		}

		// Listed once: partial only as the first job listed.
		if len(grp.Runs) == 1 && grp.Partial != (grp.Runs[0] == 0) {
			t.Errorf("single run %v: partial %v", grp.Runs, grp.Partial)
		}
	}

	if rows := JobListRows(nil, s, time.Now()); !strings.HasPrefix(rows[1].Label, "×1+  ") {
		t.Errorf("the first job listed after a cut: %q, want ×1+", rows[1].Label)
	}

	whole := mk()
	whole.Cut = false

	for _, grp := range GroupStatements(whole) {
		if grp.Partial {
			t.Error("a whole listing marked partial")
		}
	}
}

// A plain row turns into a group when its statement runs again.
func TestGroupGrows(t *testing.T) {
	s := Script{Statements: []Statement{{Leaf: SQLPos{Line: 1, Column: 1}, Number: 1}, {Leaf: SQLPos{Line: 2, Column: 1}, Number: 2}}}
	if rows := JobListRows(nil, s, time.Now()); len(rows) != 3 || rows[1].Group != -1 {
		t.Fatalf("one run each: %+v", rows)
	}

	s.Statements = append(s.Statements, Statement{Leaf: SQLPos{Line: 1, Column: 1}, Number: 3})

	rows := JobListRows(nil, s, time.Now())
	if len(rows) != 5 || rows[1].Group != 0 || rows[2].Stmt != 0 || rows[2].Label != "#1 of 2" || rows[3].Stmt != 2 {
		t.Errorf("grown: %+v", rows)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
