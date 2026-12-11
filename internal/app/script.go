package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Bounds of a script's statement listing.
const (
	// MaxStatementTextBytes bounds the SQL kept per statement; a longer
	// statement is cut (Statement.TextCut) and the listing says so.
	MaxStatementTextBytes = 64 << 10
	// statementLabelBytes bounds a statement's label in the job tree and
	// its SQL in the listing's JSON.
	statementLabelBytes = 200
	// MaxJobJSONBytes bounds Copy as JSON: a job's jobs.get answer past
	// it is not copied.
	MaxJobJSONBytes = 8 << 20
)

// Statement states (Statement.State, JobListRow.State).
const (
	StatementDone      = "done"
	StatementRunning   = "running"
	StatementPending   = "pending"
	StatementFailed    = "error"
	StatementCancelled = "cancelled"
	// StatementUnknown is a statement BigQuery still lists as running or
	// pending well after its script ended (MarkUnsettled).
	StatementUnknown = "unknown"
)

// UnsettledNote explains a StatementUnknown statement.
const UnsettledNote = "Unknown: BigQuery still reports it running after its script ended"

// Statement is one child job of a script, as jobs.list lists it.
type Statement struct {
	Ref    bq.JobRef
	Number int    // 1-based, in execution order (offset by the cut)
	State  string // StatementDone, …
	SlotMs int64  // totalSlotMs, for the cost column
	Error  string
	Kind   string // statementType
	// Target is the bare target object name reported by jobs.list (DDL or
	// DCL target, or rename destination), and TargetTemp says it lives in
	// a hidden script/session dataset.
	Target     string
	TargetTemp bool
	// Expression is a child job that evaluates an IF or WHILE condition
	// or a SET with a query (scriptStatistics.evaluationKind EXPRESSION).
	Expression bool
	// Pos and End are where the statement is in the script: the
	// outermost stack frame outside a procedure (a CALL's own position
	// for a statement inside the procedure it calls).
	Pos, End SQLPos
	// Procedure is the procedure the statement runs in ("" outside a
	// CALL): the leaf frame's procedureId; Leaf is where the leaf frame
	// starts (its source identity with Procedure: Key).
	Procedure string
	Leaf      SQLPos
	// Stack is every frame's procedure and start, leaf first: the
	// statement's source identity (Key).
	Stack string
	// Handled marks a failed statement an EXCEPTION handler caught: a
	// later job ran, or the script succeeded (MarkHandled).
	Handled bool
	// Text is the statement's SQL (the leaf frame's, else the job's
	// query), at most MaxStatementTextBytes; TextCut says it was cut.
	Text           string
	TextCut        bool
	Started, Ended time.Time
	Processed      int64
	CacheHit       bool
	// Stages is the plan's stage count when the listing carries a plan
	// (Known false otherwise: a jobs.get fills it in).
	Stages StageCount
}

// StageCount is how many of a job's stages are complete.
type StageCount struct {
	Done, Total int
	Known       bool
}

// Script is a script job's statements, in execution order.
type Script struct {
	Parent     bq.JobRef
	Statements []Statement
	Total      int64 // the parent's numChildJobs (0: unknown)
	Cut        bool  // MaxChildJobs reached: the oldest are left out
	Final      bool  // listed after the parent finished
}

// StatementFromList reads one child job of a jobs.list answer.
func StatementFromList(c *bigquery.JobListJobs) Statement {
	var st Statement
	if c == nil {
		return st
	}

	if r := c.JobReference; r != nil {
		st.Ref = bq.JobRef{Project: r.ProjectId, JobID: r.JobId, Location: r.Location}
	}

	st.State = strings.ToLower(c.State)

	e := c.ErrorResult
	if e == nil && c.Status != nil {
		e = c.Status.ErrorResult
	}

	if e != nil {
		st.State, st.Error = StatementFailed, e.Message
		if e.Reason == "stopped" {
			st.State = StatementCancelled
		}
	}

	if c.Configuration != nil && c.Configuration.Query != nil {
		st.Text = c.Configuration.Query.Query
	}

	s := c.Statistics
	if s == nil {
		st.Text, st.TextCut = clipText(st.Text, MaxStatementTextBytes)

		return st
	}

	st.SlotMs = s.TotalSlotMs
	st.Started, st.Ended = MillisTime(s.StartTime), MillisTime(s.EndTime)

	if q := s.Query; q != nil {
		st.Kind, st.Processed, st.CacheHit = q.StatementType, q.TotalBytesProcessed, q.CacheHit
		st.Target, st.TargetTemp = statementTarget(q)
		st.Stages = planStages(q.QueryPlan, false)
	}

	if ss := s.ScriptStatistics; ss != nil {
		st.Expression = ss.EvaluationKind == "EXPRESSION"
		readFrames(&st, ss.StackFrames)
	}

	st.Text, st.TextCut = clipText(st.Text, MaxStatementTextBytes)

	return st
}

// readFrames takes the statement's position from the outermost frame
// outside a procedure (frames run leaf first), and its text and procedure
// from the leaf frame.
func readFrames(st *Statement, frames []*bigquery.ScriptStackFrame) {
	if len(frames) == 0 || frames[0] == nil {
		return
	}

	leaf := frames[0]
	st.Procedure = leaf.ProcedureId
	st.Leaf = SQLPos{Line: int(leaf.StartLine), Column: int(leaf.StartColumn)}

	keys := make([]string, 0, len(frames))
	for _, f := range frames {
		if f != nil {
			keys = append(keys, frameKey(f.ProcedureId, SQLPos{Line: int(f.StartLine), Column: int(f.StartColumn)}))
		}
	}

	st.Stack = strings.Join(keys, "|")

	if leaf.Text != "" {
		st.Text = leaf.Text
	}

	for _, f := range slices.Backward(frames) {
		if f != nil && f.ProcedureId == "" {
			st.Pos = SQLPos{Line: int(f.StartLine), Column: int(f.StartColumn)}
			st.End = SQLPos{Line: int(f.EndLine), Column: int(f.EndColumn)}

			return
		}
	}
}

// clipText cuts s to at most n bytes at a rune boundary.
func clipText(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}

	return s[:runeCut(s, n)], true
}

// MillisTime is a BigQuery time in ms since the epoch; zero when unset.
func MillisTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}

	return time.UnixMilli(ms)
}

// planStages counts a plan's complete stages; fetched says the plan
// comes from jobs.get, so a job without one is known to have none.
func planStages(pl []*bigquery.ExplainQueryStage, fetched bool) StageCount {
	if len(pl) == 0 {
		return StageCount{Known: fetched}
	}

	c := StageCount{Total: len(pl), Known: true}

	for _, s := range pl {
		if s != nil && s.Status == "COMPLETE" {
			c.Done++
		}
	}

	return c
}

// StagesOf is the stage count of a job jobs.get returned.
func StagesOf(j *bigquery.Job) StageCount {
	if j == nil || j.Statistics == nil || j.Statistics.Query == nil {
		return StageCount{Known: j != nil}
	}

	return planStages(j.Statistics.Query.QueryPlan, true)
}

// LoadScript lists parent's statements: final says the parent has
// finished, total is its numChildJobs (0: unknown).
func LoadScript(ctx context.Context, be JobsBackend, parent bq.JobRef, final bool, total int64) (Script, error) {
	s := Script{Parent: parent, Total: total, Final: final}

	cut, err := eachChild(ctx, be, parent, func(c *bigquery.JobListJobs) bool {
		s.Statements = append(s.Statements, StatementFromList(c))

		return false
	})
	if err != nil {
		return Script{}, err
	}

	s.Cut = cut
	slices.Reverse(s.Statements) // jobs.list is newest first
	numberStatements(&s)

	return s, nil
}

// Note says what the listing leaves out: "" unless MaxChildJobs cut it.
func (s Script) Note() string {
	if !s.Cut {
		return ""
	}

	shown := CountInt(int64(len(s.Statements)))
	if s.Total > int64(len(s.Statements)) {
		return "Showing the last " + shown + " of " + CountInt(s.Total) + " statements"
	}

	return "Showing the last " + shown + " statements"
}

// Settled reports that no statement is listed running or pending: a
// listing made right after the script ended may still show one so for a
// few seconds (live check 2026-12-06).
func (s Script) Settled() bool {
	return !slices.ContainsFunc(s.Statements, func(st Statement) bool {
		return st.State == StatementRunning || st.State == StatementPending
	})
}

// MarkUnsettled returns s with each statement still listed running or
// pending marked StatementUnknown, UnsettledNote as its error.
func (s Script) MarkUnsettled() Script {
	s.Statements = slices.Clone(s.Statements)

	for i, st := range s.Statements {
		if st.State == StatementRunning || st.State == StatementPending {
			s.Statements[i].State, s.Statements[i].Error = StatementUnknown, UnsettledNote
		}
	}

	return s
}

// ResultStatement is the statement whose result is the script's: the
// last one that is not an expression; -1 when there is none.
func (s Script) ResultStatement() int {
	for i, st := range slices.Backward(s.Statements) {
		if !st.Expression {
			return i
		}
	}

	return -1
}

// FirstLine is a single-line SQL preview of the statement, collapsed
// across lines with leading and inline comments stripped, cut to n bytes
// ("…" marks a cut).
func (st Statement) FirstLine(n int) string {
	return collapseSQL(st.Text, n)
}

// Label names the statement in the job tree: "1  CREATE foo",
// "2  CREATE TEMP abc", or collapsed SQL for queries.
func (st Statement) Label() string {
	return statementLabel(st, "")
}

func statementLabel(st Statement, scriptSQL string) string {
	return fmt.Sprintf("%d  %s", st.Number, treeDesc(st, scriptSQL))
}

// Duration is how long the statement ran (until now while it runs).
func (st Statement) Duration(now time.Time) time.Duration {
	return span(st.Started, st.Ended, now)
}

func span(start, end, now time.Time) time.Duration {
	switch {
	case start.IsZero():
		return 0
	case end.IsZero():
		return max(now.Sub(start), 0)
	}

	return max(end.Sub(start), 0)
}

// JobListRow is one node of the job tree: the run's job (Stmt -1, the
// root) or a statement (its child).
type JobListRow struct {
	Stmt int // the statement (-1: the root, or a group)
	// Group is the group a group node stands for (-1: none); InGroup the
	// group a run belongs to (-1: a top-level row).
	Group, InGroup int
	Label          string
	State          string
	Duration       time.Duration
	Expression     bool
	ToolTip        string
	// Note is the right-hand column in place of the duration ("3
	// failed" on a group).
	Note string
	// Past is the store ID of the past run the row belongs to (0: a row
	// of the current run).
	Past int64
	// Lazy marks a past script's root whose statements are not listed
	// yet: the tree shows it expandable and lists them when it is
	// expanded or picked.
	Lazy bool
}

// JobState is a job's state as the job tree shows it.
func JobState(j *bigquery.Job) string {
	if j == nil || j.Status == nil {
		return StatementPending
	}

	if e := j.Status.ErrorResult; e != nil {
		if e.Reason == "stopped" {
			return StatementCancelled
		}

		return StatementFailed
	}

	return strings.ToLower(j.Status.State)
}

// JobListRows are the job tree's nodes in tree order: the run's job,
// then, in order of first execution, each statement run once and each
// group of a statement run more than once, the group followed by its
// runs ("#k of N").
func JobListRows(parent *bigquery.Job, s Script, now time.Time) []JobListRow {
	rows := make([]JobListRow, 0, len(s.Statements)+1)

	root := JobListRow{Stmt: -1, Group: -1, InGroup: -1, Label: JobListTitle(parent), State: JobState(parent)}
	if parent != nil && parent.Statistics != nil {
		root.Duration = span(MillisTime(parent.Statistics.StartTime), MillisTime(parent.Statistics.EndTime), now)
	}

	if parent != nil && parent.JobReference != nil {
		root.ToolTip = parent.JobReference.JobId
	}

	rows = append(rows, root)

	return append(rows, scriptRows(s, parentSQL(parent), now)...)
}

// scriptRows are a script's statement nodes in tree order: in order of
// first execution, each statement run once and each group of a
// statement run more than once, the group followed by its runs.
func scriptRows(s Script, scriptSQL string, now time.Time) []JobListRow {
	rows := make([]JobListRow, 0, len(s.Statements))

	for g, grp := range GroupStatements(s) {
		if len(grp.Runs) == 1 {
			i := grp.Runs[0]
			row := statementRow(s, i, -1, statementLabel(s.Statements[i], scriptSQL), scriptSQL, now)

			if grp.Partial { // listed once, but older runs may be past the cut
				row.Label = groupLabel(s, grp, scriptSQL)
				row.ToolTip += "\nOlder runs may be past the newest " + CountInt(MaxChildJobs) + " jobs the listing keeps"
			}

			rows = append(rows, row)

			continue
		}

		first := s.Statements[grp.Runs[0]]
		row := JobListRow{
			Stmt: -1, Group: g, InGroup: -1, Label: groupLabel(s, grp, scriptSQL), State: GroupState(s, grp),
			Expression: first.Expression, ToolTip: rowToolTip(first, scriptSQL),
		}

		if grp.Partial {
			row.ToolTip += "\n" + "Older runs may be past the newest " + CountInt(MaxChildJobs) + " jobs the listing keeps"
		}

		if n := GroupFailures(s, grp); n > 0 {
			row.Note = CountInt(int64(n)) + " failed"
		}

		rows = append(rows, row)

		for k, i := range grp.Runs {
			rows = append(rows, statementRow(s, i, g, RunLabel(k, len(grp.Runs)), scriptSQL, now))
		}
	}

	return rows
}

// statementRow is statement i's node: a top-level row, or a run of group
// g labelled label.
func statementRow(s Script, i, g int, label, scriptSQL string, now time.Time) JobListRow {
	st := s.Statements[i]

	tip := rowToolTip(st, scriptSQL)
	if st.Expression {
		tip = "Expression: " + tip
	}

	switch {
	case st.State == StatementUnknown:
		tip = UnsettledNote + "\n" + tip
	case st.Handled:
		tip = "Failed, handled: " + st.Error + "\n" + tip
	case st.State == StatementFailed:
		tip = "Failed: " + st.Error + "\n" + tip
	}

	return JobListRow{
		Stmt: i, Group: -1, InGroup: g, Label: label, State: st.State, Duration: st.Duration(now),
		Expression: st.Expression, ToolTip: tip,
	}
}

// JobListTitle labels the job tree's root: "Script · 08:41" for a script,
// "Query · 08:41" for a single statement (the job's creation time,
// local).
func JobListTitle(parent *bigquery.Job) string {
	kind := "Query"
	if IsScriptJob(parent) {
		kind = "Script"
	}

	if parent == nil || parent.Statistics == nil || parent.Statistics.CreationTime <= 0 {
		return kind
	}

	return kind + " · " + time.UnixMilli(parent.Statistics.CreationTime).Local().Format("15:04")
}

// ScriptSummary is the line over a script's statement listing.
type ScriptSummary struct {
	Elapsed    time.Duration
	Statements int
	State      string
	Error      string
	Processed  int64
	SlotMs     int64
}

// ScriptSummaryOf sums a script up from its job and statements; now
// times a script that still runs.
func ScriptSummaryOf(parent *bigquery.Job, s Script, now time.Time) ScriptSummary {
	sum := ScriptSummary{Statements: len(s.Statements), State: JobState(parent)}
	if s.Total > int64(sum.Statements) {
		sum.Statements = int(s.Total)
	}

	for _, st := range s.Statements {
		sum.Processed += st.Processed
		sum.SlotMs += st.SlotMs
	}

	if parent == nil {
		return sum
	}

	if parent.Status != nil && parent.Status.ErrorResult != nil {
		sum.Error = parent.Status.ErrorResult.Message
	}

	if st := parent.Statistics; st != nil {
		sum.Elapsed = span(MillisTime(st.StartTime), MillisTime(st.EndTime), now)

		if st.TotalSlotMs > 0 {
			sum.SlotMs = st.TotalSlotMs
		}

		if q := st.Query; q != nil && q.TotalBytesProcessed > 0 {
			sum.Processed = q.TotalBytesProcessed
		}
	}

	return sum
}

// listingStatement is one statement of the listing's JSON.
type listingStatement struct {
	Number    int    `json:"number"`
	JobID     string `json:"job_id"`
	State     string `json:"state"`
	Position  string `json:"position,omitempty"`
	Statement string `json:"statement_type,omitempty"`
	Processed int64  `json:"total_bytes_processed"`
	SlotMs    int64  `json:"total_slot_ms"`
	SQL       string `json:"sql"`
	Error     string `json:"error,omitempty"`
}

// ScriptListingJSON is the statement listing as JSON lines (the JSON tab
// with the script picked): one object per statement with its number, job
// ID, state, line:col, statement type, bytes processed, slot ms and the
// first statementLabelBytes of its SQL. Bounded by MaxChildJobs lines of
// a few hundred bytes each.
func ScriptListingJSON(s Script) [][]byte {
	out := make([][]byte, 0, len(s.Statements))

	for _, st := range s.Statements {
		o := listingStatement{
			Number: st.Number, JobID: st.Ref.JobID, State: st.State, Statement: st.Kind,
			Processed: st.Processed, SlotMs: st.SlotMs, SQL: st.FirstLine(statementLabelBytes),
		}
		if st.Pos.Line > 0 {
			o.Position = fmt.Sprintf("%d:%d", st.Pos.Line, st.Pos.Column)
		}

		if st.Error != "" {
			o.Error, _ = clipText(st.Error, statementLabelBytes)
		}

		b, err := json.Marshal(o)
		if err != nil {
			continue // strings and numbers always encode
		}

		out = append(out, b)
	}

	return out
}

// JobJSON is a job's whole jobs.get answer, indented, for Copy as JSON.
// Past MaxJobJSONBytes it fails naming the limit.
func JobJSON(j *bigquery.Job) ([]byte, error) {
	if j == nil {
		return nil, errors.New("app: no job to copy")
	}

	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return nil, err
	}

	if len(b) > MaxJobJSONBytes {
		return nil, fmt.Errorf("the job's JSON is %s, over the %s Copy as JSON copies", Bytes(int64(len(b))), Bytes(MaxJobJSONBytes))
	}

	return b, nil
}
