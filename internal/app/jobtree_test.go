package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

func TestRunNodeLabel(t *testing.T) {
	now := time.Date(2026, 12, 10, 14, 32, 0, 0, time.Local)
	midnight := time.Date(2026, 12, 10, 0, 0, 0, 0, time.Local)

	for _, c := range []struct {
		started time.Time
		want    string
	}{
		{now.Add(-time.Hour), "Today 13:32"},
		{midnight.Add(time.Minute), "Today 00:01"},
		{midnight.Add(-time.Minute), "Yesterday 23:59"},
		{time.Date(2026, 12, 9, 17, 20, 0, 0, time.Local), "Yesterday 17:20"},
		{time.Date(2026, 12, 8, 14, 32, 0, 0, time.Local), "Dec 8 14:32"},
		{now.Add(time.Minute), "Today 14:33"},    // the clock moved back
		{now.Add(48 * time.Hour), "Today 14:32"}, // far ahead: still not a past day
	} {
		if got := RunNodeLabel(c.started, now); got != c.want {
			t.Errorf("RunNodeLabel(%v) = %q, want %q", c.started, got, c.want)
		}
	}
}

// pastFixture is the brief's example: the current script ran Today 14:32;
// past runs at 13:10 (failed), 12:05 (a script, not listed), Yesterday
// 17:20 (a script, listed) and 16:02 (a query).
func pastFixture() (JobTree, time.Time) {
	now := time.Date(2026, 12, 10, 14, 33, 0, 0, time.Local)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.Local) }

	cur := JobListRows(nil, Script{Statements: []Statement{
		{Number: 1, Text: "CREATE TEMP TABLE a AS SELECT 1", State: StatementDone, Leaf: SQLPos{Line: 1, Column: 1}},
		{Number: 2, Text: "SELECT 2", State: StatementDone, Leaf: SQLPos{Line: 2, Column: 1}},
	}}, now)
	cur[0].Duration = 64 * time.Second

	listed := Script{Statements: []Statement{{Number: 1, Text: "SELECT 3", State: StatementDone}}}

	return JobTree{
		Current: cur, CurrentStart: at(10, 14, 32), CurrentJob: "j_cur",
		Past: []PastNode{
			{Run: store.Run{ID: 5, JobID: "j_1310", Started: at(10, 13, 10), State: "failed", Elapsed: 3 * time.Second, Error: "Syntax error\nat [1:1]"}},
			{Run: store.Run{ID: 4, JobID: "j_1205", Started: at(10, 12, 5), State: "done", Elapsed: 58 * time.Second, Script: true}},
			{Run: store.Run{ID: 3, JobID: "j_1720", Started: at(9, 17, 20), State: "done", Elapsed: 130 * time.Second, Script: true}, Script: &listed},
			{Run: store.Run{ID: 2, JobID: "j_1602", Started: at(9, 16, 2), State: "done", Elapsed: 41 * time.Second}},
		},
	}, now
}

func TestJobTreeRowsExample(t *testing.T) {
	tree, now := pastFixture()
	rows := tree.Rows(now)

	type want struct {
		label string
		past  int64
		stmt  int
		state string
		dur   time.Duration
		lazy  bool
	}

	wants := []want{
		{"Today 14:32", 0, -1, StatementPending, 64 * time.Second, false},
		{"1  CREATE TEMP a", 0, 0, StatementDone, 0, false},
		{"2  SELECT 2", 0, 1, StatementDone, 0, false},
		{"Today 13:10", 5, -1, StatementFailed, 3 * time.Second, false},
		{"Today 12:05", 4, -1, StatementDone, 58 * time.Second, true},
		{"Yesterday 17:20", 3, -1, StatementDone, 130 * time.Second, false},
		{"1  SELECT 3", 3, 0, StatementDone, 0, false},
		{"Yesterday 16:02", 2, -1, StatementDone, 41 * time.Second, false},
	}

	if len(rows) != len(wants) {
		t.Fatalf("%d rows, want %d: %+v", len(rows), len(wants), rows)
	}

	for i, w := range wants {
		r := rows[i]
		if r.Label != w.label || r.Past != w.past || r.Stmt != w.stmt || r.State != w.state || r.Lazy != w.lazy ||
			w.dur != 0 && r.Duration != w.dur {
			t.Errorf("row %d = %+v, want %+v", i, r, w)
		}
	}

	if tree.Current[0].Label == rows[0].Label {
		t.Error("Rows relabelled the caller's current root in place")
	}
}

func TestJobTreeRowsDedupAndOrder(t *testing.T) {
	tree, now := pastFixture()

	// A past run of the current job is the current run: listed once.
	tree.Past[1].Run.JobID = "j_cur"
	for _, r := range tree.Rows(now) {
		if r.Past == 4 {
			t.Errorf("the current job is listed as past run %+v", r)
		}
	}

	// A current run older than a past one sorts by its start.
	tree, now = pastFixture()
	tree.CurrentStart = time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	rows := tree.Rows(now)

	var order []int64
	for _, r := range rows {
		if r.Stmt < 0 && r.Group < 0 {
			order = append(order, r.Past)
		}
	}

	if got := order; len(got) != 5 || got[0] != 5 || got[1] != 4 || got[2] != 0 || got[3] != 3 {
		t.Errorf("run order = %v, want [5 4 0 3 2]", got)
	}

	// An unknown start keeps the current run first, with its own label.
	tree, now = pastFixture()
	tree.CurrentStart = time.Time{}
	tree.Current[0].Label = "Script"

	if rows := tree.Rows(now); rows[0].Past != 0 || rows[0].Label != "Script" {
		t.Errorf("unknown start: first row %+v", rows[0])
	}

	// No current run: past rows only; nothing at all: nil.
	tree, now = pastFixture()
	tree.Current, tree.CurrentJob = nil, ""

	if rows := tree.Rows(now); len(rows) != 5 || rows[0].Past != 5 {
		t.Errorf("past only: %+v", rows)
	}

	if rows := (JobTree{}).Rows(now); rows != nil {
		t.Errorf("empty tree: %+v", rows)
	}
}

func TestJobTreeRowsTooltips(t *testing.T) {
	tree, now := pastFixture()
	tree.Past[3].Error = "denied"
	tree.Cut = true
	rows := tree.Rows(now)

	tips := map[int64]string{}
	for _, r := range rows {
		if r.Stmt < 0 && r.Past != 0 {
			tips[r.Past] = r.ToolTip
		}
	}

	if tip := tips[5]; tip != "j_1310\nFailed: Syntax error" {
		t.Errorf("failed run tooltip %q", tip)
	}

	if tip := tips[2]; !strings.Contains(tip, pastListingFailed+"denied") || !strings.HasSuffix(tip, pastCutNote) {
		t.Errorf("last node tooltip %q", tip)
	}

	for _, id := range []int64{5, 4, 3} {
		if strings.Contains(tips[id], pastCutNote) {
			t.Errorf("node %d carries the cut note: %q", id, tips[id])
		}
	}

	// Control: no cut, no note.
	tree.Cut = false
	for _, r := range tree.Rows(now) {
		if strings.Contains(r.ToolTip, pastCutNote) {
			t.Errorf("cut note without a cut: %+v", r)
		}
	}

	// A long error line is cut.
	tree.Past[0].Run.Error = strings.Repeat("x", 500)
	if tip := tree.Rows(now)[3].ToolTip; len(tip) != len("j_1310\nFailed: ")+pastErrorBytes {
		t.Errorf("long error tooltip is %d bytes", len(tip))
	}
}

func TestJobTreeRowsPastGroups(t *testing.T) {
	now := time.Date(2026, 12, 10, 14, 33, 0, 0, time.Local)
	sc := Script{Statements: []Statement{
		{Leaf: SQLPos{Line: 1, Column: 1}, Number: 1, State: StatementDone},
		{Leaf: SQLPos{Line: 2, Column: 1}, Number: 2, State: StatementDone},
		{Leaf: SQLPos{Line: 1, Column: 1}, Number: 3, State: StatementDone},
	}}
	tree := JobTree{Past: []PastNode{{Run: store.Run{ID: 7, JobID: "j", Started: now.Add(-time.Hour), State: "done", Script: true}, Script: &sc}}}

	rows := tree.Rows(now)
	if len(rows) != 5 || rows[1].Group != 0 || rows[2].InGroup != 0 || rows[3].InGroup != 0 || rows[4].Stmt != 1 {
		t.Fatalf("rows %+v", rows)
	}

	for i, r := range rows {
		if r.Past != 7 {
			t.Errorf("row %d has Past %d", i, r.Past)
		}
	}
}

// A tree open for long leaves out the past runs that aged past the
// window since they were read; the cut note moves to the last one left.
func TestJobTreeRowsWindow(t *testing.T) {
	tree, now := pastFixture()
	tree.Cut = true

	// Yesterday 16:02 is 22 h 31 min old at now; 2 h later it is out.
	later := now.Add(2 * time.Hour)

	var roots []int64

	rows := tree.Rows(later)
	for _, r := range rows {
		if r.Stmt < 0 && r.Group < 0 {
			roots = append(roots, r.Past)
		}
	}

	if want := []int64{0, 5, 4, 3}; !slices.Equal(roots, want) {
		t.Errorf("roots %v two hours later, want %v", roots, want)
	}

	for _, r := range rows {
		if r.Past == 3 && r.Stmt < 0 && !strings.HasSuffix(r.ToolTip, pastCutNote) {
			t.Errorf("the last root left lacks the cut note: %q", r.ToolTip)
		}
	}

	// Control: at now, all four are listed.
	if n := len(tree.Rows(now)); n != 8 {
		t.Errorf("%d rows at now, want 8", n)
	}
}
