package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// listChild is a child job as jobs.list lists it: id, state, the SQL of
// its leaf frame and the frames' start lines (leaf first).
func listChild(id, state, sql string, frames ...*bigquery.ScriptStackFrame) *bigquery.JobListJobs {
	return &bigquery.JobListJobs{
		JobReference: &bigquery.JobReference{ProjectId: "p", JobId: id, Location: "US"},
		State:        state,
		Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{
			Query: "CONFIG " + sql,
		}},
		Statistics: &bigquery.JobStatistics{
			StartTime: 1000, EndTime: 3500, TotalSlotMs: 77,
			Query:            &bigquery.JobStatistics2{StatementType: "SELECT", TotalBytesProcessed: 1 << 20},
			ScriptStatistics: &bigquery.ScriptStatistics{EvaluationKind: "STATEMENT", StackFrames: frames},
		},
	}
}

func frame(line, col, endLine, endCol int64, proc, text string) *bigquery.ScriptStackFrame {
	return &bigquery.ScriptStackFrame{StartLine: line, StartColumn: col, EndLine: endLine, EndColumn: endCol, ProcedureId: proc, Text: text}
}

func TestStatementFromList(t *testing.T) {
	// A statement in the script: one frame.
	st := StatementFromList(listChild("c1", "DONE", "SELECT 1", frame(4, 1, 6, 9, "", "SELECT 1\nFROM t")))
	if st.Ref.JobID != "c1" || st.State != StatementDone || st.Pos != (SQLPos{4, 1}) || st.End != (SQLPos{6, 9}) ||
		st.Text != "SELECT 1\nFROM t" || st.Procedure != "" || st.Kind != "SELECT" || st.Processed != 1<<20 || st.SlotMs != 77 {
		t.Errorf("plain statement: %+v", st)
	}

	if d := st.Duration(time.Now()); d != 2500*time.Millisecond {
		t.Errorf("duration %v", d)
	}

	// Inside a CALL: the leaf frame's text and procedure, the outermost
	// frame's position (the CALL in the script).
	st = StatementFromList(listChild("c2", "DONE", "",
		frame(3, 5, 3, 20, "p.d.proc", "INSERT INTO log VALUES (1)"),
		frame(12, 1, 12, 18, "", "CALL d.proc()")))
	if st.Pos != (SQLPos{12, 1}) || st.Text != "INSERT INTO log VALUES (1)" || st.Procedure != "p.d.proc" {
		t.Errorf("CALL statement: pos %v text %q proc %q", st.Pos, st.Text, st.Procedure)
	}

	// No frames: the job's query.
	st = StatementFromList(listChild("c3", "RUNNING", "SELECT 2"))
	if st.Text != "CONFIG SELECT 2" || st.State != StatementRunning || st.Pos != (SQLPos{}) {
		t.Errorf("no frames: %+v", st)
	}

	// The text cut at MaxStatementTextBytes, with a control just under.
	for _, n := range []int{MaxStatementTextBytes - 1, MaxStatementTextBytes, MaxStatementTextBytes + 1} {
		sql := strings.Repeat("x", n)
		st = StatementFromList(listChild("c4", "DONE", "", frame(1, 1, 1, 1, "", sql)))

		if wantCut := n > MaxStatementTextBytes; st.TextCut != wantCut || len(st.Text) != min(n, MaxStatementTextBytes) {
			t.Errorf("%d bytes: cut %v, kept %d", n, st.TextCut, len(st.Text))
		}
	}

	// An expression.
	c := listChild("c5", "DONE", "", frame(2, 4, 2, 30, "", "(SELECT COUNT(*) FROM t) > 0"))
	c.Statistics.ScriptStatistics.EvaluationKind = "EXPRESSION"

	if st = StatementFromList(c); !st.Expression {
		t.Error("expression not flagged")
	}

	// A listed plan gives the stage count; none leaves it unknown.
	c = listChild("c6", "DONE", "", frame(1, 1, 1, 1, "", "SELECT 3"))
	if st = StatementFromList(c); st.Stages.Known {
		t.Errorf("no plan: %+v", st.Stages)
	}

	c.Statistics.Query.QueryPlan = []*bigquery.ExplainQueryStage{{Status: "COMPLETE"}, {Status: "RUNNING"}}
	if st = StatementFromList(c); st.Stages != (StageCount{Done: 1, Total: 2, Known: true}) {
		t.Errorf("listed plan: %+v", st.Stages)
	}

	if st = StatementFromList(nil); st.Ref.JobID != "" {
		t.Errorf("nil: %+v", st)
	}
}

func TestStatementCancelled(t *testing.T) {
	c := listChild("c1", "DONE", "", frame(1, 1, 1, 1, "", "SELECT 1"))
	c.ErrorResult = &bigquery.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled"}

	if st := StatementFromList(c); st.State != StatementCancelled {
		t.Errorf("stopped: %q", st.State)
	}

	c.ErrorResult = &bigquery.ErrorProto{Reason: "invalidQuery", Message: "Syntax error"}
	if st := StatementFromList(c); st.State != StatementFailed || st.Error != "Syntax error" {
		t.Errorf("failed: %q %q", st.State, st.Error)
	}

	// The status's error counts as the entry's own.
	c.ErrorResult = nil
	c.Status = &bigquery.JobStatus{ErrorResult: &bigquery.ErrorProto{Reason: "stopped"}}

	if st := StatementFromList(c); st.State != StatementCancelled {
		t.Errorf("status error: %q", st.State)
	}

	j := &bigquery.Job{Status: &bigquery.JobStatus{State: "DONE", ErrorResult: &bigquery.ErrorProto{Reason: "stopped"}}}
	if got := JobState(j); got != StatementCancelled {
		t.Errorf("JobState stopped: %q", got)
	}

	j.Status.ErrorResult.Reason = "invalidQuery"
	if got := JobState(j); got != StatementFailed {
		t.Errorf("JobState failed: %q", got)
	}
}

// scriptChildren is a childJobs backend of n statements, newest first as
// jobs.list sends them; statement i (0-based, execution order) is
// "s<i>" at line 3i+1.
func scriptChildren(n int) *childJobs {
	be := &childJobs{parent: scriptParent()}
	for i := n - 1; i >= 0; i-- {
		id := "s" + strconv.Itoa(i)
		be.children = append(be.children, listChild(id, "DONE", "", frame(int64(3*i+1), 1, int64(3*i+3), 2, "", "SELECT "+strconv.Itoa(i))))
	}

	return be
}

func TestLoadScriptOrder(t *testing.T) {
	be := scriptChildren(5)

	s, err := LoadScript(context.Background(), be, runRef, true, 5)
	if err != nil {
		t.Fatal(err)
	}

	if len(s.Statements) != 5 || s.Cut || !s.Final || s.Note() != "" {
		t.Fatalf("script %+v", s)
	}

	for i, st := range s.Statements {
		if st.Ref.JobID != "s"+strconv.Itoa(i) || st.Number != i+1 || st.Pos.Line != 3*i+1 {
			t.Errorf("statement %d: %s number %d line %d", i, st.Ref.JobID, st.Number, st.Pos.Line)
		}
	}

	if i := s.Find(bq.JobRef{JobID: "s3"}); i != 3 {
		t.Errorf("Find s3 = %d", i)
	}

	if i := s.Find(bq.JobRef{JobID: "nope"}); i != -1 {
		t.Errorf("Find nope = %d", i)
	}

	// Cut: the newest MaxChildJobs, numbered from the end.
	be = scriptChildren(MaxChildJobs + 4)

	s, err = LoadScript(context.Background(), be, runRef, true, MaxChildJobs+4)
	if err != nil {
		t.Fatal(err)
	}

	if !s.Cut || len(s.Statements) != MaxChildJobs || s.Statements[0].Number != 5 || s.Statements[0].Ref.JobID != "s4" ||
		s.Statements[MaxChildJobs-1].Number != MaxChildJobs+4 {
		t.Errorf("cut: %v, %d statements, first %d %s", s.Cut, len(s.Statements), s.Statements[0].Number, s.Statements[0].Ref.JobID)
	}

	if got := s.Note(); got != "Showing the last 1,000 of 1,004 statements" {
		t.Errorf("note %q", got)
	}

	s.Total = 0
	if got := s.Note(); got != "Showing the last 1,000 statements" {
		t.Errorf("note without a total %q", got)
	}
}

func TestJobListRows(t *testing.T) {
	long := "SELECT " + strings.Repeat("a", 300)
	s := Script{Statements: []Statement{
		{Number: 1, Text: "\n\n  CREATE TEMP TABLE abc AS\nSELECT 1", State: StatementDone},
		{Number: 2, Text: "(SELECT 1) > 0", Expression: true, State: StatementDone},
		{Number: 3, Text: long, State: StatementRunning},
	}}
	parent := &bigquery.Job{
		JobReference: &bigquery.JobReference{JobId: "parent"},
		Status:       &bigquery.JobStatus{State: "RUNNING"},
		Statistics: &bigquery.JobStatistics{
			NumChildJobs: 3, CreationTime: time.Date(2026, 12, 6, 8, 41, 0, 0, time.Local).UnixMilli(),
		},
	}

	rows := JobListRows(parent, s, time.Now())
	if len(rows) != 4 || rows[0].Stmt != -1 || rows[0].Label != "Script · 08:41" || rows[0].State != StatementRunning {
		t.Fatalf("root %+v", rows[0])
	}

	if rows[1].Label != "1  CREATE TEMP TABLE abc AS" || rows[1].Stmt != 0 {
		t.Errorf("statement 1 %+v", rows[1])
	}

	if !rows[2].Expression || !strings.HasPrefix(rows[2].ToolTip, "Expression: ") {
		t.Errorf("expression %+v", rows[2])
	}

	if l := rows[3].Label; len(l) != len("3  ")+statementLabelBytes+len("…") || !strings.HasSuffix(l, "…") {
		t.Errorf("long label %d bytes", len(l))
	}

	if got := s.ResultStatement(); got != 2 {
		t.Errorf("ResultStatement %d", got)
	}

	s.Statements[2].Expression = true
	if got := s.ResultStatement(); got != 0 {
		t.Errorf("ResultStatement, last two expressions: %d", got)
	}

	if got := (Script{}).ResultStatement(); got != -1 {
		t.Errorf("ResultStatement empty: %d", got)
	}

	single := &bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{StatementType: "SELECT"}}}
	if got := JobListTitle(single); got != "Query" {
		t.Errorf("single title %q", got)
	}
}

func TestScriptSummary(t *testing.T) {
	s := Script{Statements: []Statement{{Processed: 3, SlotMs: 5}, {Processed: 4, SlotMs: 6}}, Total: 3}
	parent := &bigquery.Job{
		Status:     &bigquery.JobStatus{State: "DONE", ErrorResult: &bigquery.ErrorProto{Message: "boom"}},
		Statistics: &bigquery.JobStatistics{StartTime: 1000, EndTime: 6000},
	}

	sum := ScriptSummaryOf(parent, s, time.Now())
	if sum.Elapsed != 5*time.Second || sum.Statements != 3 || sum.State != StatementFailed || sum.Error != "boom" ||
		sum.Processed != 7 || sum.SlotMs != 11 {
		t.Errorf("summary %+v", sum)
	}
}

func TestScriptListingJSON(t *testing.T) {
	s := Script{Statements: []Statement{
		{Number: 1, Ref: bq.JobRef{JobID: "c0"}, State: StatementDone, Pos: SQLPos{1, 1}, Kind: "SELECT", Text: strings.Repeat("y", 300)},
		{Number: 2, Ref: bq.JobRef{JobID: "c1"}, State: StatementFailed, Error: "bad"},
	}}

	lines := ScriptListingJSON(s)
	if len(lines) != 2 {
		t.Fatalf("%d lines", len(lines))
	}

	var o map[string]any
	if err := json.Unmarshal(lines[0], &o); err != nil {
		t.Fatal(err)
	}

	if o["job_id"] != "c0" || o["position"] != "1:1" || len(o["sql"].(string)) > statementLabelBytes+len("…") {
		t.Errorf("line 1 %v", o)
	}

	if !strings.Contains(string(lines[1]), `"error":"bad"`) {
		t.Errorf("line 2 %s", lines[1])
	}
}

func TestJobJSONBound(t *testing.T) {
	// The indented answer grows byte for byte with the query text: size the
	// text so the JSON lands just under and just over the limit.
	job := func(n int) *bigquery.Job {
		return &bigquery.Job{Configuration: &bigquery.JobConfiguration{Query: &bigquery.JobConfigurationQuery{Query: strings.Repeat("x", n)}}}
	}

	base, err := JobJSON(job(1))
	if err != nil {
		t.Fatal(err)
	}

	room := MaxJobJSONBytes - len(base) + 1

	if b, err := JobJSON(job(room)); err != nil || len(b) != MaxJobJSONBytes {
		t.Errorf("at the limit: %d bytes, %v", len(b), err)
	}

	if _, err := JobJSON(job(room + 1)); err == nil || !strings.Contains(err.Error(), "8.00 MiB") {
		t.Errorf("over the limit: %v", err)
	}

	if _, err := JobJSON(nil); err == nil {
		t.Error("nil job copied")
	}
}
