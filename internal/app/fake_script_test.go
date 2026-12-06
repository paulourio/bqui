package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// fakeTestScript has three CREATE TEMP TABLE statements and a final
// query, each three lines, after two blank lines the run trims away.
const fakeTestScript = "CREATE TEMP TABLE a AS\nSELECT 1 AS x\nFROM t;\n" +
	"CREATE TEMP TABLE b AS\nSELECT 2 AS x\nFROM t;\n" +
	"CREATE TEMP TABLE c AS\nSELECT 3 AS x\nFROM t;\n" +
	"WITH w AS (SELECT 1 AS x)\nSELECT x FROM w\nLIMIT 7;\n"

func TestFakeScriptStatements(t *testing.T) {
	stmts := fakeScriptStatements(fakeTestScript)
	if len(stmts) != 4 {
		t.Fatalf("%d statements", len(stmts))
	}

	for i, st := range stmts {
		if want := (SQLPos{Line: 3*i + 1, Column: 1}); st.pos != want {
			t.Errorf("statement %d at %v, want %v", i, st.pos, want)
		}

		if st.end.Line != 3*i+3 {
			t.Errorf("statement %d ends on line %d, want %d", i, st.end.Line, 3*i+3)
		}

		if off := strings.Index(fakeTestScript, st.sql); googleSQLPos(fakeTestScript, off) != st.pos {
			t.Errorf("statement %d: pos %v, offset %d", i, st.pos, off)
		}
	}

	if fakeScriptStatements("SELECT 1;\n") != nil {
		t.Error("one statement is a script")
	}
}

// A script's parent is SCRIPT without a plan; its children list in
// execution order with their positions and their plans, as BigQuery
// lists them (live check 2026-12-06): statement i has 2+i stages, the
// same as jobs.get gives. Without listed plans (ListWithoutPlans) the
// listing leaves the counts unknown.
func TestLoadScriptFake(t *testing.T) {
	for _, without := range []bool{false, true} {
		loadScriptFake(t, without)
	}
}

func loadScriptFake(t *testing.T, without bool) {
	t.Helper()

	f := &FakeBackend{ListWithoutPlans: without}
	ctx := context.Background()

	res, err := f.Query(ctx, bq.QueryRequest{SQL: fakeTestScript})
	if err != nil {
		t.Fatal(err)
	}

	if !IsScriptJob(res.JobDetails) || len(res.JobDetails.Statistics.Query.QueryPlan) != 0 {
		t.Fatalf("result job %+v", res.JobDetails.Statistics)
	}

	parent, err := f.GetJob(ctx, *res.Job)
	if err != nil {
		t.Fatal(err)
	}

	if parent.Statistics.Query.StatementType != "SCRIPT" || parent.Statistics.NumChildJobs != 4 || len(parent.Statistics.Query.QueryPlan) != 0 {
		t.Errorf("recorded parent: %s, %d children, %d stages", parent.Statistics.Query.StatementType,
			parent.Statistics.NumChildJobs, len(parent.Statistics.Query.QueryPlan))
	}

	store := NewScriptStore(f, NewJobCache(MaxCachedJobs, MaxJobCacheBytes))

	s, err := store.Script(ctx, *res.Job, true, parent.Statistics.NumChildJobs)
	if err != nil {
		t.Fatal(err)
	}

	if len(s.Statements) != 4 {
		t.Fatalf("%d statements", len(s.Statements))
	}

	for i, st := range s.Statements {
		listed := StageCount{Done: 2 + i, Total: 2 + i, Known: true}
		if without {
			listed = StageCount{}
		}

		if st.Number != i+1 || st.Pos != (SQLPos{3*i + 1, 1}) || st.State != StatementDone || st.Stages != listed {
			t.Errorf("without plans %v: statement %d: number %d pos %v state %s stages %+v",
				without, i, st.Number, st.Pos, st.State, st.Stages)
		}

		if st.Processed != int64(i+1)<<20 {
			t.Errorf("statement %d processed %d", i, st.Processed)
		}

		j, jerr := store.Job(ctx, st.Ref)
		if jerr != nil {
			t.Fatal(jerr)
		}

		if got := StagesOf(j); got != (StageCount{Done: 2 + i, Total: 2 + i, Known: true}) {
			t.Errorf("statement %d stages %+v", i, got)
		}
	}

	// The last statement's rows: its own LIMIT.
	page, err := f.ResultPage(ctx, s.Statements[3].Ref, "", 100)
	if err != nil || len(page.Rows) != 7 {
		t.Errorf("statement 4 rows: %d, %v", len(page.Rows), err)
	}
}

// A statement cancelled with its script may still list RUNNING, without
// its error, for LateChildListings listings after the script ended; the
// listing is not settled meanwhile, and the store keeps it only once it
// is. LateChildListings 0 is the control.
func TestFakeLateChildListings(t *testing.T) {
	for _, late := range []int{0, 2} {
		f := &FakeBackend{ProgressHold: make(chan struct{}), LateChildListings: late}
		ctx, cancel := context.WithCancel(context.Background())
		job := make(chan bq.JobRef, 1)

		_, err := f.Query(ctx, bq.QueryRequest{
			SQL: fakeTestScript, OnJob: func(r bq.JobRef) { job <- r },
			OnProgress: func(*bigquery.Job) { cancel() },
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("late %d: %v", late, err)
		}

		ref := <-job
		store := NewScriptStore(f, nil)

		for i := range late {
			s, lerr := store.Script(context.Background(), ref, true, 1)
			if lerr != nil || s.Settled() || s.Statements[0].State != StatementRunning {
				t.Errorf("late %d, listing %d: %+v, %v", late, i, s.Statements, lerr)
			}

			if _, ok := store.Cached(ref); ok {
				t.Errorf("late %d, listing %d: an unsettled listing was kept", late, i)
			}
		}

		s, err := store.Script(context.Background(), ref, true, 1)
		if err != nil || !s.Settled() || s.Statements[0].State != StatementCancelled {
			t.Errorf("late %d, settled: %+v, %v", late, s.Statements, err)
		}

		if _, ok := store.Cached(ref); !ok {
			t.Errorf("late %d: the settled listing was not kept", late)
		}

		if u := (Script{Statements: []Statement{{State: StatementRunning}}}).MarkUnsettled(); u.Statements[0].State != StatementUnknown ||
			u.Statements[0].Error != UnsettledNote {
			t.Errorf("MarkUnsettled: %+v", u.Statements[0])
		}
	}
}

// A statement that fails at run time fails its script with its message
// and where it is in the script, as BigQuery reports it.
func TestFakeScriptRuntimeError(t *testing.T) {
	f := &FakeBackend{}
	sql := strings.Replace(fakeTestScript, "FROM t;\nCREATE TEMP TABLE c", "FROM secret.forbidden;\nCREATE TEMP TABLE c", 1)

	var ref bq.JobRef

	_, err := f.Query(context.Background(), bq.QueryRequest{SQL: sql, OnJob: func(r bq.JobRef) { ref = r }})
	if err == nil || !strings.HasSuffix(err.Error(), "or perhaps it does not exist. at [4:1]") {
		t.Fatalf("script error: %v", err)
	}

	s, _ := LoadScript(context.Background(), f, ref, true, 0)
	if len(s.Statements) != 2 || s.Statements[1].State != StatementFailed || strings.Contains(s.Statements[1].Error, " at [") {
		t.Errorf("failing statement: %+v", s.Statements)
	}
}

// While a script runs its children list as they start, the newest one
// RUNNING; ProgressHold keeps it there until released.
func TestFakeScriptProgress(t *testing.T) {
	hold := make(chan struct{})
	f := &FakeBackend{ProgressHold: hold}
	ctx := context.Background()

	var (
		job      = make(chan bq.JobRef, 1)
		progress = make(chan *bigquery.Job, 8)
		done     = make(chan error, 1)
	)

	go func() {
		_, err := f.Query(ctx, bq.QueryRequest{
			SQL: fakeTestScript, OnJob: func(r bq.JobRef) { job <- r },
			OnProgress: func(j *bigquery.Job) { progress <- j },
		})
		done <- err
	}()

	ref := <-job
	first := <-progress

	if !IsScriptJob(first) || first.Statistics.NumChildJobs != 1 || first.Status.State != "RUNNING" {
		t.Fatalf("first progress %+v", first.Statistics)
	}

	s, err := LoadScript(ctx, f, ref, false, 1)
	if err != nil || len(s.Statements) != 1 || s.Statements[0].State != StatementRunning {
		t.Fatalf("held: %+v, %v", s.Statements, err)
	}

	close(hold)

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if s, _ = LoadScript(ctx, f, ref, true, 4); len(s.Statements) != 4 || s.Statements[0].State != StatementDone {
		t.Errorf("after release: %+v", s.Statements)
	}
}

// Stop during the hold cancels the running child and the script.
func TestFakeScriptCancelled(t *testing.T) {
	f := &FakeBackend{ProgressHold: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())

	job := make(chan bq.JobRef, 1)
	done := make(chan error, 1)

	go func() {
		_, err := f.Query(ctx, bq.QueryRequest{
			SQL: fakeTestScript, OnJob: func(r bq.JobRef) { job <- r },
			OnProgress: func(*bigquery.Job) { cancel() },
		})
		done <- err
	}()

	ref := <-job

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("query: %v", err)
	}

	s, err := LoadScript(context.Background(), f, ref, true, 0)
	if err != nil || len(s.Statements) != 1 || s.Statements[0].State != StatementCancelled {
		t.Errorf("cancelled: %+v, %v", s.Statements, err)
	}

	parent, err := f.GetJob(context.Background(), ref)
	if err != nil || JobState(parent) != StatementCancelled {
		t.Errorf("parent %v, %v", JobState(parent), err)
	}
}

// A failing statement fails its child, stops the script there and fails
// the parent with its message.
func TestFakeScriptFailure(t *testing.T) {
	f := &FakeBackend{}
	sql := strings.Replace(fakeTestScript, "SELECT 3", "SELEC 3", 1)

	var ref bq.JobRef

	_, err := f.Query(context.Background(), bq.QueryRequest{SQL: sql, OnJob: func(r bq.JobRef) { ref = r }})
	if err == nil || !strings.Contains(err.Error(), "SELEC") {
		t.Fatalf("query: %v", err)
	}

	s, lerr := LoadScript(context.Background(), f, ref, true, 0)
	if lerr != nil || len(s.Statements) != 3 {
		t.Fatalf("%d statements, %v", len(s.Statements), lerr)
	}

	if st := s.Statements[2]; st.State != StatementFailed || !strings.Contains(st.Error, "SELEC") {
		t.Errorf("failing statement %+v", st)
	}

	parent, _ := f.GetJob(context.Background(), ref)
	if JobState(parent) != StatementFailed || parent.Statistics.NumChildJobs != 3 {
		t.Errorf("parent %s, %d children", JobState(parent), parent.Statistics.NumChildJobs)
	}
}

// With ListWithoutPlans, jobs.list leaves out plans and timelines;
// jobs.get keeps them.
func TestFakeListWithoutPlan(t *testing.T) {
	f := &FakeBackend{ListWithoutPlans: true}
	ctx := context.Background()

	res, err := f.Query(ctx, bq.QueryRequest{SQL: "SELECT 1 FROM t LIMIT 3"})
	if err != nil {
		t.Fatal(err)
	}

	page, err := f.ListJobs(ctx, bq.JobFilter{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}

	for _, j := range page.Jobs {
		if q := j.Statistics.Query; q != nil && (q.QueryPlan != nil || q.Timeline != nil) {
			t.Errorf("%s listed with a plan", j.JobReference.JobId)
		}
	}

	j, _ := f.GetJob(ctx, *res.Job)
	if len(j.Statistics.Query.QueryPlan) == 0 {
		t.Error("jobs.get lost the plan")
	}
}
