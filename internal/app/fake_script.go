package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// Fake scripts: SQL with several statements, split at a semicolon that
// ends a line, runs as BigQuery runs a script (no nested blocks: FOR or
// BEGIN bodies split too). The parent job reports statement type SCRIPT
// and no query plan; each statement is a child job, listed by ListJobs
// only for its parent's ParentJobID, recorded as the script progresses
// (the one in progress RUNNING) with its position in the script. A CREATE
// TEMP TABLE child names its table in the script's dataset
// (_script<job>), a SELECT child its anonymous result table there, whose
// rows ResultPage serves. SELECT-like and CTAS children have a small plan
// of their own (fakeChildPlan). A statement the fake fails (fakeQueryError)
// fails its child and stops the script there. The script's own answer is
// its last statement's rows, if any (FakeBackend.scriptAnswer).

// fakeMaxScriptStatements caps the child jobs of one fake script.
const fakeMaxScriptStatements = 200

// fakeChildStep is how far apart a fake script's children start.
const fakeChildStep = 150 * time.Millisecond

// fakeStmt is one statement of a fake script, with where it starts and
// ends in the script (GoogleSQL positions).
type fakeStmt struct {
	sql      string
	pos, end SQLPos
	// A fixture's statement (fake_fixtures.go) may be an expression,
	// fail (an EXCEPTION handler catches it: the script goes on) and
	// return rows of its own.
	expression bool
	fail       *bigquery.ErrorProto
	rows       *fakeRows
	// outer is where an EXECUTE IMMEDIATE ran this statement (zero: the
	// statement is in the script itself): its leaf frame is then
	// "Dynamic SQL" at 1:1, under a frame at outer.
	outer SQLPos
}

// fakeScriptStatements splits sql into statements; one statement is not
// a script (nil).
func fakeScriptStatements(sql string) []fakeStmt {
	if fx := fakeFixture(sql); fx != nil {
		return fx
	}

	var out []fakeStmt

	add := func(from, to int) {
		seg := sql[from:to]
		trimmed := strings.TrimSpace(seg)

		if trimmed == "" || onlyComments(trimmed) {
			return
		}

		start := from + strings.Index(seg, trimmed)
		out = append(out, fakeStmt{sql: trimmed, pos: googleSQLPos(sql, start), end: googleSQLPos(sql, start+len(trimmed))})
	}

	prev := 0

	for _, end := range fakeStatementEnds(sql, fakeMaxScriptStatements+1) {
		add(prev, end)
		prev = end + 1
	}

	add(prev, len(sql))

	if len(out) < 2 {
		return nil
	}

	return out[:min(len(out), fakeMaxScriptStatements)]
}

// fakeScriptFailure is the first statement of stmts the fake fails, and
// its error; len(stmts) and nil when none does.
func fakeScriptFailure(stmts []fakeStmt) (int, error) {
	for i, st := range stmts {
		if err := fakeQueryError(st.sql); err != nil {
			return i, err
		}
	}

	return len(stmts), nil
}

// fakeScriptJob is a fake script's parent job: SCRIPT, with children
// child jobs so far and no plan of its own.
func fakeScriptJob(ref bq.JobRef, sql string, done bool, children int) *bigquery.Job {
	state := "RUNNING"
	if done {
		state = "DONE"
	}

	j := &bigquery.Job{
		JobReference: &bigquery.JobReference{ProjectId: ref.Project, JobId: ref.JobID, Location: ref.Location},
		UserEmail:    fakeUser,
		Status:       &bigquery.JobStatus{State: state},
		Statistics: &bigquery.JobStatistics{
			NumChildJobs: int64(children),
			Query:        &bigquery.JobStatistics2{StatementType: "SCRIPT"},
		},
	}
	if sql != "" {
		j.Configuration = &bigquery.JobConfiguration{
			JobType: "QUERY",
			Query:   &bigquery.JobConfigurationQuery{Query: sql},
		}
	}

	return j
}

// fakeChildID is the job ID of statement i of a fake script.
func fakeChildID(parent bq.JobRef, i int) string {
	return fmt.Sprintf("script_job_%s_%d", parent.JobID, i)
}

// fakeChildJob is statement i of a fake script run as parent, in state
// (RUNNING, DONE), failed with e when e is not nil.
func fakeChildJob(parent bq.JobRef, i int, st fakeStmt, started time.Time, state string, e *bigquery.ErrorProto) *bigquery.Job {
	ds := "_script" + parent.JobID
	sql := st.sql
	at := started.Add(time.Duration(i) * fakeChildStep)
	q := &bigquery.JobStatistics2{StatementType: "OTHER"}
	conf := &bigquery.JobConfigurationQuery{Query: sql, Priority: "INTERACTIVE"}
	planned := false

	switch {
	case fakeCreateTable.MatchString(sql):
		m := fakeCreateTable.FindStringSubmatch(sql)
		q.StatementType, q.DdlOperationPerformed = "CREATE_TABLE", "CREATE"

		if fakeAsQuery.MatchString(sql[len(m[0]):]) {
			q.StatementType, planned = "CREATE_TABLE_AS_SELECT", true
		}

		if m[1] != "" {
			q.DdlOperationPerformed = "REPLACE"
		}

		q.DdlTargetTable = fakeDDLTarget(ds, m[3])
	case fakeDropTable.MatchString(sql):
		m := fakeDropTable.FindStringSubmatch(sql)
		q.StatementType, q.DdlOperationPerformed = "DROP_TABLE", "DROP"
		q.DdlTargetTable = fakeDDLTarget(ds, m[2])
	case fakeSelectLike(sql):
		q.StatementType, planned = "SELECT", true
		conf.DestinationTable = &bigquery.TableReference{ProjectId: FakeProject, DatasetId: ds, TableId: fmt.Sprintf("anon%d", i)}
	}

	stats := &bigquery.JobStatistics{
		CreationTime: at.UnixMilli(), StartTime: at.UnixMilli(), ParentJobId: parent.JobID, Query: q,
		ScriptStatistics: &bigquery.ScriptStatistics{
			EvaluationKind: evaluationKind(st),
			StackFrames:    fakeFrames(st, sql),
		},
	}

	if state == "DONE" {
		stats.EndTime = at.Add(fakeChildStep - 30*time.Millisecond).UnixMilli()

		if planned && e == nil {
			q.QueryPlan = fakeChildPlan(i, at)
			q.TotalBytesProcessed = int64(i+1) << 20
			q.TotalBytesBilled = 10 << 20
			stats.TotalSlotMs = int64(100 * (i + 1))
		}
	}

	return &bigquery.Job{
		JobReference:  &bigquery.JobReference{ProjectId: parent.Project, JobId: fakeChildID(parent, i), Location: parent.Location},
		UserEmail:     fakeUser,
		Configuration: &bigquery.JobConfiguration{JobType: "QUERY", Query: conf},
		Status:        &bigquery.JobStatus{State: state, ErrorResult: e},
		Statistics:    stats,
	}
}

// fakeFrames is a child job's stack, leaf first: the statement's own
// frame, or for dynamic SQL a "Dynamic SQL" leaf at 1:1 over the frame of
// its EXECUTE IMMEDIATE (live check 2026-12-06).
func fakeFrames(st fakeStmt, sql string) []*bigquery.ScriptStackFrame {
	if st.outer.Line > 0 {
		return []*bigquery.ScriptStackFrame{
			{StartLine: 1, StartColumn: 1, EndLine: 1, EndColumn: int64(len(sql) + 1), ProcedureId: DynamicSQLProcedure, Text: sql},
			{StartLine: int64(st.outer.Line), StartColumn: int64(st.outer.Column), EndLine: int64(st.end.Line), EndColumn: int64(st.end.Column)},
		}
	}

	return []*bigquery.ScriptStackFrame{{
		StartLine: int64(st.pos.Line), StartColumn: int64(st.pos.Column),
		EndLine: int64(st.end.Line), EndColumn: int64(st.end.Column), Text: sql,
	}}
}

// evaluationKind is a child job's scriptStatistics.evaluationKind.
func evaluationKind(st fakeStmt) string {
	if st.expression {
		return "EXPRESSION"
	}

	return "STATEMENT"
}

// fakeChildPlan is the plan of a fake script's statement i: min(2+i, 8)
// COMPLETE stages ending 100 ms apart, an input stage that reads
// bqui-demo.analytics.events, aggregates and computes a variable, and an
// output stage last.
func fakeChildPlan(i int, started time.Time) []*bigquery.ExplainQueryStage {
	n := min(2+i, 8)
	out := make([]*bigquery.ExplainQueryStage, 0, n)
	t0 := started.UnixMilli()

	for k := range n {
		st := &bigquery.ExplainQueryStage{
			Id: int64(k), Name: fmt.Sprintf("S%02X: Compute", k), Status: "COMPLETE",
			StartMs: t0 + int64(k)*100, EndMs: t0 + int64(k+1)*100,
			RecordsRead: int64(1000 * (n - k)), RecordsWritten: int64(1000 * (n - k - 1)),
			SlotMs: int64(10 * (k + 1)), ParallelInputs: 1, CompletedParallelInputs: 1,
			Steps: []*bigquery.ExplainQueryStep{
				{Kind: "READ", Substeps: []string{fmt.Sprintf("$%d", 10+k), fmt.Sprintf("FROM __stage%02X_output", k-1)}},
				{Kind: "WRITE", Substeps: []string{fmt.Sprintf("$%d", 20+k), fmt.Sprintf("TO __stage%02X_output", k)}},
			},
		}

		if k > 0 {
			st.InputStages = []int64{int64(k - 1)}
		}

		switch k {
		case 0:
			st.Name = "S00: Input"
			st.Steps = []*bigquery.ExplainQueryStep{
				{Kind: "READ", Substeps: []string{"$1:user_id, $2:day", "FROM bqui-demo.analytics.events"}},
				{Kind: "AGGREGATE", Substeps: []string{"GROUP BY $30 := $1", "$20 := COUNT($2)"}},
				{Kind: "COMPUTE", Substeps: []string{"$3 := CAST($2 AS STRING)"}},
				{Kind: "WRITE", Substeps: []string{"$30, $20, $3", "TO __stage00_output"}},
			}
		case n - 1:
			st.Name = fmt.Sprintf("S%02X: Output", k)
		}

		out = append(out, st)
	}

	return out
}

// fakeDDLTarget is the table a script's DDL statement names, as BigQuery
// reports it: a name without a dataset is a temp table in the script's
// dataset ds, a qualified one is that permanent table.
func fakeDDLTarget(ds, name string) *bigquery.TableReference {
	parts := strings.Split(strings.ReplaceAll(name, "`", ""), ".")
	t := &bigquery.TableReference{ProjectId: FakeProject, DatasetId: ds, TableId: parts[len(parts)-1]}

	switch len(parts) {
	case 2:
		t.DatasetId = parts[0]
	case 3:
		t.ProjectId, t.DatasetId = parts[0], parts[1]
	}

	return t
}

// childOf reports whether j is listed for filter: child jobs only for
// their parent's ParentJobID, other jobs only without one.
func childOf(j *bigquery.Job, filter bq.JobFilter) bool {
	parent := ""
	if j.Statistics != nil {
		parent = j.Statistics.ParentJobId
	}

	return parent == filter.ParentJobID
}

// fakeScriptRun is a fake script while it runs: its statements, the one
// it fails at (len(stmts): none) and how many children it has recorded.
type fakeScriptRun struct {
	parent   bq.JobRef
	stmts    []fakeStmt
	started  time.Time
	failAt   int
	failErr  error
	recorded int
}

// progress records the children a script has started at progress step
// step (1-based) of fakeStages: the finished ones DONE and the one in
// progress RUNNING (none past the failing statement). It returns how many
// children are listed now.
func (f *FakeBackend) progress(sr *fakeScriptRun, step int) int {
	done := min(len(sr.stmts)*(step-1)/fakeStages, sr.failAt)

	for i := sr.recorded; i < done; i++ {
		f.putChild(sr, i, "DONE", nil)
	}

	sr.recorded = max(sr.recorded, done)

	if done < len(sr.stmts) && done < sr.failAt {
		f.putChild(sr, done, "RUNNING", nil)

		return done + 1
	}

	return done
}

// finishScript records the rest of a script's children once it ends:
// all of them DONE after a success, up to the failing one (failed) after
// a statement error, and the one in progress cancelled after a Stop.
func (f *FakeBackend) finishScript(sr *fakeScriptRun, cancelled bool) int {
	if cancelled {
		if sr.recorded < len(sr.stmts) && f.hasJob(fakeChildID(sr.parent, sr.recorded)) {
			f.putChild(sr, sr.recorded, "DONE", &bigquery.ErrorProto{Reason: "stopped", Message: "Job execution was cancelled: User requested cancellation"})
			f.lateChild(fakeChildID(sr.parent, sr.recorded))

			return sr.recorded + 1
		}

		return sr.recorded
	}

	for i := sr.recorded; i < sr.failAt; i++ {
		f.putChild(sr, i, "DONE", nil)
	}

	if sr.failAt < len(sr.stmts) {
		f.putChild(sr, sr.failAt, "DONE", fakeErrorProto(sr.failErr))

		return sr.failAt + 1
	}

	return len(sr.stmts)
}

// putChild records child i of a script, replacing an earlier record of it
// (a record is never changed in place: readers may hold it).
func (f *FakeBackend) putChild(sr *fakeScriptRun, i int, state string, e *bigquery.ErrorProto) {
	if st := sr.stmts[i]; state == "DONE" && e == nil && st.fail != nil {
		e = st.fail // a fixture's statement fails, caught
	}

	j := fakeChildJob(sr.parent, i, sr.stmts[i], sr.started, state, e)

	if q := j.Statistics.Query; state == "DONE" && e == nil && q.DdlTargetTable != nil {
		t := bq.TableRef{Project: q.DdlTargetTable.ProjectId, Dataset: q.DdlTargetTable.DatasetId, Table: q.DdlTargetTable.TableId}

		switch q.StatementType {
		case "CREATE_TABLE_AS_SELECT":
			f.noteCTAS(t, sr.stmts[i].sql)
		case "DROP_TABLE":
			f.dropCTAS(t)
		}
	}

	switch {
	case state != "DONE" || e != nil || j.Configuration.Query.DestinationTable == nil:
	case sr.stmts[i].rows != nil:
		f.setTotal(j.JobReference.JobId, fakeTotal{rows: len(sr.stmts[i].rows.values), custom: sr.stmts[i].rows})
	default:
		n := fakeDefaultRows
		if m := fakeLimit.FindStringSubmatch(sr.stmts[i].sql); m != nil {
			n, _ = strconv.Atoi(m[1])
		}

		n = min(n, fakeMaxRows)
		f.setTotal(j.JobReference.JobId, fakeTotal{rows: n, refunds: fakeRefunds.MatchString(sr.stmts[i].sql)})

		d := j.Configuration.Query.DestinationTable
		f.mu.Lock()
		if f.scriptTables == nil {
			f.scriptTables = map[string]int{}
		}
		f.scriptTables[d.DatasetId+"."+d.TableId] = n
		f.mu.Unlock()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for k, old := range f.jobs {
		if old.JobReference.JobId == j.JobReference.JobId {
			f.jobs[k] = j

			return
		}
	}

	f.jobs = append(f.jobs, j)
}

// lateChild makes child job id read RUNNING in the next
// LateChildListings child listings.
func (f *FakeBackend) lateChild(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.LateChildListings <= 0 {
		return
	}

	if f.late == nil {
		f.late = map[string]int{}
	}

	f.late[id] = f.LateChildListings
}

// listedChild is child job j as a listing sends it: RUNNING without its
// error while it is late (LateChildListings). Called under f.mu.
func (f *FakeBackend) listedChild(j *bigquery.Job) (*bigquery.JobStatus, *bigquery.ErrorProto, string) {
	if n := f.late[j.JobReference.JobId]; n > 0 {
		f.late[j.JobReference.JobId] = n - 1

		return &bigquery.JobStatus{State: "RUNNING"}, nil, "RUNNING"
	}

	return j.Status, j.Status.ErrorResult, j.Status.State
}

// ChildGets counts GetJob calls for script child jobs (smoke checks).
func (f *FakeBackend) ChildGets() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.gets
}

// ChildListings counts ListJobs calls for a script's child jobs (tests).
func (f *FakeBackend) ChildListings() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.lists
}

func (f *FakeBackend) hasJob(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, j := range f.jobs {
		if j.JobReference.JobId == id {
			return true
		}
	}

	return false
}

// SetScriptListing sets ListWithoutPlans and LateChildListings while the
// fake serves (smoke checks).
func (f *FakeBackend) SetScriptListing(withoutPlans bool, late int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.ListWithoutPlans, f.LateChildListings = withoutPlans, late
}

// fakeStatementEnds is the offsets of the semicolons that end statements
// in sql, at most limit of them: those outside string literals ('…',
// "…", their triple-quoted forms, with backslash escapes), quoted
// identifiers (`…`) and comments (--, # and /* */).
func fakeStatementEnds(sql string, limit int) []int {
	var out []int

	for i := 0; i < len(sql) && len(out) < limit; i++ {
		switch c := sql[i]; {
		case c == ';':
			out = append(out, i)
		case c == '-' && strings.HasPrefix(sql[i:], "--"), c == '#':
			i = lineEnd(sql, i)
		case c == '/' && strings.HasPrefix(sql[i:], "/*"):
			if j := strings.Index(sql[i+2:], "*/"); j >= 0 {
				i += j + 3
			} else {
				i = len(sql)
			}
		case c == '`':
			i = quotedEnd(sql, i, "`")
		case c == '\'' || c == '"':
			q := string(c)
			if strings.HasPrefix(sql[i:], q+q+q) {
				q += q + q
			}

			i = quotedEnd(sql, i, q)
		}
	}

	return out
}

// lineEnd is the offset of the newline ending the line at i (or the
// text's end).
func lineEnd(sql string, i int) int {
	if j := strings.IndexByte(sql[i:], '\n'); j >= 0 {
		return i + j
	}

	return len(sql)
}

// quotedEnd is the offset of the last byte of the quoted text that
// starts at i with quote q (the text's end when unclosed); a backslash
// escapes the next byte.
func quotedEnd(sql string, i int, q string) int {
	for j := i + len(q); j < len(sql); j++ {
		switch {
		case sql[j] == '\\':
			j++
		case strings.HasPrefix(sql[j:], q):
			return j + len(q) - 1
		}
	}

	return len(sql)
}

// onlyComments reports text that is comments and blanks only.
func onlyComments(text string) bool {
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		case c == '-' && strings.HasPrefix(text[i:], "--"), c == '#':
			i = lineEnd(text, i)
		case c == '/' && strings.HasPrefix(text[i:], "/*"):
			j := strings.Index(text[i+2:], "*/")
			if j < 0 {
				return true
			}

			i += j + 3
		default:
			return false
		}
	}

	return true
}
