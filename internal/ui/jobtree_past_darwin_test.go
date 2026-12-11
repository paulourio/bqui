//go:build darwin

package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// pastRoot is the past root of job jobID in the tree (zero: not listed).
func pastRoot(s *Shell, jobID string) app.JobListRow {
	for _, r := range s.JobList().PastRows() {
		if r.Stmt < 0 && r.Group < 0 && strings.HasPrefix(r.ToolTip, jobID) {
			return r
		}
	}

	return app.JobListRow{}
}

// pastRootIDs are the past roots' store IDs in tree order.
func pastRootIDs(s *Shell) []int64 {
	var out []int64

	for _, r := range s.JobList().PastRows() {
		if r.Stmt < 0 && r.Group < 0 {
			out = append(out, r.Past)
		}
	}

	return out
}

// pickItem selects item in the tree as a click does.
func pickItem(t *testing.T, s *Shell, item uint64) {
	t.Helper()
	onMain(t, func() { s.JobList().Outline().Select(item) })
}

// shownJobID is the job of the run Results shows ("" none).
func shownJobID(s *Shell) string {
	if r := s.Results.Current(); r != nil {
		if j := r.Snapshot().Job; j != nil {
			return j.JobID
		}
	}

	return ""
}

// fakeJobs counts the fake's jobs: a query run adds one, opening a job
// adds none.
func fakeJobs(t *testing.T, f *app.FakeBackend) int {
	t.Helper()

	n := 0

	for token := ""; ; {
		page, err := f.ListJobs(context.Background(), bq.JobFilter{Limit: 1000, PageToken: token})
		if err != nil {
			t.Fatal(err)
		}

		n += len(page.Jobs)

		if token = page.NextPageToken; token == "" || len(page.Jobs) == 0 {
			return n
		}
	}
}

// runScript runs sql in the Shell and waits until it ended and the job
// tree's past runs were read again after it was recorded.
func runScript(t *testing.T, p pastRunShell, sql string) *app.Run {
	t.Helper()

	var r *app.Run

	onMain(t, func() {
		p.s.RunSQL(sql)
		r = p.s.Results.Current()
	})
	waitDone(t, r)

	return r
}

// TestJobPickPastRunsListed: opening a query lists its runs of the last
// 24 hours, newest first and labelled by their start, in place of "No
// job yet"; the tree stays folded.
func TestJobPickPastRunsListed(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1) // the launch's query
	id := p.open(t, 0)
	recent := p.record(t, id, "job_seed_001", "", 2*time.Hour)
	older := p.record(t, id, "job_seed_002", "", 20*time.Hour)
	p.record(t, id, "job_seed_003", "", 25*time.Hour) // past the window
	p.open(t, 1)
	p.open(t, 0)

	waitMain(t, "two past runs", func() bool { return len(pastRootIDs(p.s)) == 2 })

	onMain(t, func() {
		rows := p.s.JobList().PastRows()
		now := time.Now()

		if !strings.HasPrefix(rows[0].ToolTip, "job_seed_001") || !strings.HasPrefix(rows[1].ToolTip, "job_seed_002") {
			t.Errorf("past roots %q, %q; want job_seed_001 then job_seed_002", rows[0].ToolTip, rows[1].ToolTip)
		}

		for i, r := range []struct{ started time.Time }{{recent.Started}, {older.Started}} {
			if want := app.RunNodeLabel(r.started, now); rows[i].Label != want {
				t.Errorf("past root %d label %q, want %q", i, rows[i].Label, want)
			}
		}

		l := p.s.JobList()
		if !l.Folded() || !objc.Send[bool](l.empty, "isHidden") || len(l.Rows()) != 0 {
			t.Errorf("folded %v, No job yet hidden %v, %d current rows; want folded, hidden, none",
				l.Folded(), objc.Send[bool](l.empty, "isHidden"), len(l.Rows()))
		}
	})
}

// TestJobPickPastRunShowsJob: a pick of a past run shows its job in the
// panes, as Show Results does, and never runs the query again. From
// History it selects Results; from JSON it stays on JSON.
func TestJobPickPastRunShowsJob(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1)
	id := p.open(t, 0)
	p.record(t, id, "job_seed_001", "", 2*time.Hour)
	p.record(t, id, "job_seed_002", "", 3*time.Hour)
	p.open(t, 1)
	p.open(t, 0)

	waitMain(t, "two past runs", func() bool { return len(pastRootIDs(p.s)) == 2 })

	jobs := fakeJobs(t, p.fake)
	ids := []int64{}

	onMain(t, func() {
		ids = pastRootIDs(p.s)
		p.s.SelectTab(TabHistory)
	})

	pickItem(t, p.s, p.s.JobList().PastItem(ids[0], -1))
	waitMain(t, "job_seed_001 shown", func() bool { return shownJobID(p.s) == "job_seed_001" })
	waitMain(t, "job_seed_001 in Job info", func() bool {
		v, _ := p.s.Job.Value("Job ID")

		return strings.HasSuffix(v, "job_seed_001")
	})

	onMain(t, func() {
		if kind := p.s.Results.Current().Snapshot().Kind; kind != app.RunKindJob {
			t.Errorf("past pick shows a %s run, want a job's", kind)
		}

		if tab := p.s.SelectedTab(); tab != TabResults {
			t.Errorf("tab %d after a pick from History, want Results", tab)
		}

		p.s.SelectTab(TabJSON)
	})

	pickItem(t, p.s, p.s.JobList().PastItem(ids[1], -1))
	waitMain(t, "job_seed_002 shown", func() bool { return shownJobID(p.s) == "job_seed_002" })

	onMain(t, func() {
		if tab := p.s.SelectedTab(); tab != TabJSON {
			t.Errorf("tab %d after a pick from JSON, want JSON", tab)
		}
	})

	if got := fakeJobs(t, p.fake); got != jobs {
		t.Errorf("the fake has %d jobs after the picks, %d before: the query ran again", got, jobs)
	}

	time.Sleep(runsRefreshDelay + 100*time.Millisecond) // a recorded run would land by now

	if runs, err := p.db.FileRuns(context.Background(), id, "", 10); err != nil || len(runs) != 2 {
		t.Errorf("%d runs recorded after the picks (%v), want the 2 recorded before", len(runs), err)
	}
}

// TestJobPickPastAndBack: with a current script run, a past pick holds
// it, and picking its root gives back the same run; so does the root
// after a past pick and a statement pick.
func TestJobPickPastAndBack(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1)
	id := p.open(t, 0)
	p.record(t, id, "job_seed_001", "", 2*time.Hour)

	script := runScript(t, p, pickTestScript)
	waitMain(t, "the end pick", func() bool { return p.s.JobList().Picked() == 3 && p.s.HeldRun() == script })
	waitMain(t, "the past run", func() bool { return pastRoot(p.s, "job_seed_001").Past != 0 })

	past := pastRoot(p.s, "job_seed_001").Past
	l := p.s.JobList()

	pickItem(t, p.s, l.PastItem(past, -1))
	waitMain(t, "the past job", func() bool { return shownJobID(p.s) == "job_seed_001" })

	onMain(t, func() {
		if p.s.HeldRun() != script {
			t.Error("the script run is not held while a past run shows")
		}

		if pastRoot(p.s, script.Snapshot().Job.JobID).Past != 0 {
			t.Error("the current run is listed as a past run too")
		}
	})

	pickItem(t, p.s, l.Item(-1))
	waitMain(t, "the script back", func() bool { return p.s.Results.Current() == script })

	pickItem(t, p.s, l.PastItem(past, -1))
	waitMain(t, "the past job again", func() bool { return shownJobID(p.s) == "job_seed_001" })
	pickItem(t, p.s, l.Item(1))
	waitMain(t, "statement 2", func() bool { return shownJobID(p.s) == p.s.StatementJob(1) && p.s.HeldRun() == script })
	pickItem(t, p.s, l.Item(-1))
	waitMain(t, "the script back after both", func() bool { return p.s.Results.Current() == script && p.s.HeldRun() == nil })
}

// TestJobPickPastPickGuards: a past script's statement index never
// applies to the current script. With past statement 0 picked (the
// current script has a statement 0 of its own), a sort, a reopen, a new
// listing and the end-of-run pick leave the past pick alone.
func TestJobPickPastPickGuards(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1)
	p.open(t, 0)

	first := runScript(t, p, pickTestScript)
	firstJob := first.Snapshot().Job.JobID
	current := runScript(t, p, pickTestScript)

	waitMain(t, "the current end pick", func() bool { return p.s.JobList().Picked() == 3 && p.s.HeldRun() == current })
	waitMain(t, "the first script listed as past", func() bool { return pastRoot(p.s, firstJob).Past != 0 })

	past := pastRoot(p.s, firstJob).Past
	l := p.s.JobList()

	onMain(t, func() { l.Outline().Expand(l.PastItem(past, -1), false) })
	waitMain(t, "the past script's statements", func() bool {
		n, ok := p.s.pick.pastEntry(past)

		return ok && n.Script != nil && len(n.Script.Statements) == 4
	})

	var pastStmt string

	onMain(t, func() { n, _ := p.s.pick.pastEntry(past); pastStmt = n.Script.Statements[0].Ref.JobID })

	pickItem(t, p.s, l.PastItem(past, 0))
	waitMain(t, "past statement 1", func() bool { return shownJobID(p.s) == pastStmt })

	onMain(t, func() {
		pk := p.s.pick
		child := pk.child

		if pk.pickedPast != past || pk.picked != 0 {
			t.Fatalf("pick past %d stmt %d, want past %d stmt 0", pk.pickedPast, pk.picked, past)
		}

		// sortTarget: no statement of the current script to edit, even
		// with its statement 0's job named as picked.
		pk.pickedJob = p.s.StatementJob(0)
		if st, _, ok := pk.sortTarget(pk.snap.ID, p.s.Results.Current()); ok {
			t.Errorf("sortTarget gave the current script's statement %d for a past pick", st.Number)
		}

		pk.pickedJob = ""

		// reopenChild: the past statement is not reopened as current
		// statement 0.
		pk.childRunning = true
		pk.reopenChild()

		if pk.child != child || p.s.Results.Current() != child {
			t.Error("reopenChild replaced the past statement's run")
		}

		pk.childRunning = false

		// resolvePick: a stale job ID does not move the pick to a
		// current statement.
		pk.pickedJob = p.s.StatementJob(2)
		pk.resolvePick()

		if pk.picked != 0 {
			t.Errorf("resolvePick moved the past pick to statement %d", pk.picked)
		}

		pk.pickedJob = ""

		// The end-of-run pick: a final listing of the current script
		// does not pick its last statement over the past pick.
		pk.userPicked, pk.endPicked = false, false
		pk.loaded(pk.script, true)

		if pk.pickedPast != past || pk.picked != 0 || p.s.Results.Current() != child {
			t.Errorf("the end pick moved the pick to past %d stmt %d", pk.pickedPast, pk.picked)
		}

		if p.s.HeldRun() != current {
			t.Error("the current script run is no longer held")
		}

		if n := l.picked; n != (treeNode{past: past, stmt: 0, group: -1}) {
			t.Errorf("the tree marks %+v", n)
		}

		// The picked run leaves the list (it aged out): the panes keep its
		// statement, the current script stays held, and no current
		// statement takes the pick.
		pk.setPast(nil, false)

		if pk.pickedPast != 0 || pk.picked != pickGone || p.s.Results.Current() != child || p.s.HeldRun() != current {
			t.Errorf("after the past run left: past %d, picked %d, shown kept %v, held kept %v",
				pk.pickedPast, pk.picked, p.s.Results.Current() == child, p.s.HeldRun() == current)
		}

		if _, _, ok := pk.sortTarget(pk.snap.ID, child); ok {
			t.Error("sortTarget applies the gone past pick to the current script")
		}
	})
}

// TestJobPickPastScriptLazy: a past script lists its statements only
// when it is unfolded or picked; its statement shows that job, its root
// its listing.
func TestJobPickPastScriptLazy(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1)
	p.open(t, 0)

	script := runScript(t, p, pickTestScript)
	scriptJob := script.Snapshot().Job.JobID
	runScript(t, p, "SELECT 1")

	waitMain(t, "the script as a lazy past root", func() bool { return pastRoot(p.s, scriptJob).Lazy })

	past := pastRoot(p.s, scriptJob).Past
	before := p.fake.ChildListings()
	l := p.s.JobList()

	time.Sleep(300 * time.Millisecond) // a listing started by the reload would show by now

	if got := p.fake.ChildListings(); got != before {
		t.Errorf("listing the past runs listed %d scripts' statements", got-before)
	}

	onMain(t, func() { l.Outline().Expand(l.PastItem(past, -1), false) })
	waitMain(t, "the past script's 4 statements", func() bool {
		n := 0

		for _, r := range l.PastRows() {
			if r.Past == past && r.Stmt >= 0 {
				n++
			}
		}

		return n == 4 && l.Outline().IsExpanded(l.PastItem(past, -1))
	})

	if got := p.fake.ChildListings(); got > before+1 {
		t.Errorf("unfolding a past script listed its statements %d times", got-before)
	}

	var stmt3 string

	onMain(t, func() { n, _ := p.s.pick.pastEntry(past); stmt3 = n.Script.Statements[3].Ref.JobID })

	pickItem(t, p.s, l.PastItem(past, 3))
	waitMain(t, "past statement 4's job", func() bool {
		r := p.s.Results.Current()

		return shownJobID(p.s) == stmt3 && r.Snapshot().State == app.RunDone
	})

	pickItem(t, p.s, l.PastItem(past, -1))
	waitMain(t, "the past script's listing", func() bool {
		v, _ := p.s.Job.Value("Job ID")

		return p.s.Listing().Shown() && shownJobID(p.s) == scriptJob && strings.HasSuffix(v, scriptJob)
	})
}

// TestJobPickPastListingsBounded: at most app.PastListers past listings
// run at once, and the tree holds at most app.MaxPastListings; the least
// recently used one folds.
func TestJobPickPastListingsBounded(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1)
	p.open(t, 0)

	var jobs []string

	for range app.MaxPastListings + 1 {
		jobs = append(jobs, runScript(t, p, pickTestScript).Snapshot().Job.JobID)
	}

	runScript(t, p, "SELECT 1")
	waitMain(t, "five past scripts", func() bool {
		for _, j := range jobs {
			if !pastRoot(p.s, j).Lazy {
				return false
			}
		}

		return true
	})

	l := p.s.JobList()

	var ids []int64

	onMain(t, func() {
		for _, j := range jobs {
			ids = append(ids, pastRoot(p.s, j).Past)
		}

		for _, id := range ids {
			l.Outline().Expand(l.PastItem(id, -1), false)
		}

		if a, q := p.s.pick.past.InFlight(); a != app.PastListers || q != len(ids)-app.PastListers {
			t.Errorf("%d listings in flight, %d queued; want %d and %d", a, q, app.PastListers, len(ids)-app.PastListers)
		}
	})

	waitMain(t, "every listing done", func() bool { a, q := p.s.pick.past.InFlight(); return a == 0 && q == 0 })

	onMain(t, func() {
		listed, folded := 0, 0

		for _, id := range ids {
			if n, ok := p.s.pick.pastEntry(id); ok && n.Script != nil {
				listed++
			} else if !l.Outline().IsExpanded(l.PastItem(id, -1)) {
				folded++
			}
		}

		if listed != app.MaxPastListings || folded != len(ids)-app.MaxPastListings {
			t.Errorf("%d listed, %d folded; want %d and %d", listed, folded, app.MaxPastListings, len(ids)-app.MaxPastListings)
		}
	})
}

// pastLoopDoc runs as the fake's loop fixture: a statement a FOR loop runs
// 150 times, then a last one.
const pastLoopDoc = "-- fake-fixture: loop-150\n" +
	"FOR r IN (SELECT n FROM UNNEST(GENERATE_ARRAY(1, 150)) AS n) DO\n  SELECT r.n AS i;\n" +
	"  IF (SELECT COUNT(*) FROM UNNEST([r.n])) > 0 THEN SELECT 1; END IF;\nEND FOR;\n\n\nSELECT 'done' AS d;\n"

// pastDynamicDoc runs as the fake's dynamic-sql fixture: two EXECUTE
// IMMEDIATE statements, and one a WHILE loop runs twice.
const pastDynamicDoc = "-- fake-fixture: dynamic-sql\n" +
	"EXECUTE IMMEDIATE 'SELECT 1 AS a';\nEXECUTE IMMEDIATE 'SELECT 2 AS b';\nDECLARE i INT64 DEFAULT 0;\n" +
	"WHILE i < 2 DO\n  EXECUTE IMMEDIATE FORMAT('SELECT %d AS loop_%d', i, i);\n  SET i = i + 1;\nEND WHILE;\n"

// A statement the query does not hold as sent (one a loop runs, dynamic
// SQL): picked in the current script, a sort does not edit the query.
// Picked as a past run's statement with no current run, it must not bind
// the editor run either; the past run's own job still does.
func TestJobPickPastStatementSortEdit(t *testing.T) {
	for _, c := range []struct {
		name, doc, text, col, reason string
	}{
		{"loop", pastLoopDoc, "r.n AS i", "i", app.ReasonStatementInLoop},
		{"dynamic", pastDynamicDoc, "SELECT 1 AS a", "a", app.ReasonStatementDynamic},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPastRunShell(t, 2)

			p.open(t, 1)
			id := p.open(t, 0)
			doc := c.doc

			onMain(t, func() { p.s.Workspace.EditedDoc(p.s.Workspace.DocKey(), &doc, 0, 0) })

			script := runScript(t, p, c.doc)
			job := script.Snapshot().Job.JobID
			col := results.Column{Name: c.col, Path: []int{0}}
			find := func(sc app.Script) int {
				for i, st := range sc.Statements {
					if strings.Contains(st.Text, c.text) {
						return i
					}
				}

				return -1
			}

			waitMain(t, "the script recorded", func() bool {
				runs, err := p.db.FileRuns(context.Background(), id, "", 10)

				return err == nil && len(runs) == 1 && runs[0].Script
			})

			// Control: the current script's statement refuses the edit.
			waitMain(t, "the current listing", func() bool { return find(p.s.pick.script) >= 0 && p.s.pick.finalLoaded })

			var cur int

			onMain(t, func() {
				cur = find(p.s.pick.script)
				p.s.pick.pickStatement(cur)
			})
			waitMain(t, "the current statement shown", func() bool {
				r := p.s.Results.Current()

				return r != nil && r.Snapshot().State == app.RunDone && shownJobID(p.s) == p.s.StatementJob(cur)
			})
			onMain(t, func() {
				p.s.editQueryForSort(col, true, false)

				if p.s.sortEdits.busy {
					t.Error("control: a sort of the current statement plans an edit")
				}
			})

			// As after a launch: no current run, no editor run.
			onMain(t, func() {
				if h := p.s.detachShown(); h != nil {
					h.drop()
				}

				p.s.clearPanes()
				p.s.clearEditorRun()
				p.s.loadPastRuns()
			})

			waitMain(t, "the script as a lazy past root", func() bool { return pastRoot(p.s, job).Lazy })

			past := pastRoot(p.s, job).Past
			l := p.s.JobList()

			// The past run's own job binds the editor run.
			pickItem(t, p.s, l.PastItem(past, -1))
			waitMain(t, "the past root bound", func() bool { return shownJobID(p.s) == job && p.s.editorRun != nil })

			var (
				stmt   int
				stJob  string
				reason string
			)

			waitMain(t, "the past listing", func() bool {
				n, ok := p.s.pick.pastEntry(past)

				return ok && n.Script != nil && find(*n.Script) >= 0
			})
			onMain(t, func() {
				n, _ := p.s.pick.pastEntry(past)
				stmt = find(*n.Script)
				stJob = n.Script.Statements[stmt].Ref.JobID
				reason = app.StatementEditRefusal(*n.Script, stmt)
				p.s.pick.userPick(treeNode{past: past, stmt: stmt, group: -1})
			})

			if reason != c.reason {
				t.Fatalf("the past statement's refusal is %q, want %q", reason, c.reason)
			}

			waitMain(t, "the past statement shown", func() bool {
				r := p.s.Results.Current()

				return r != nil && r.Snapshot().State == app.RunDone && shownJobID(p.s) == stJob
			})
			time.Sleep(300 * time.Millisecond) // a late binding would land by now

			onMain(t, func() {
				if er := p.s.editorRun; er != nil {
					t.Errorf("a past statement's pick left the editor run bound (run %d, sql %q)", er.id, er.sql)
				}

				p.s.editQueryForSort(col, true, false)

				if p.s.sortEdits.busy {
					t.Errorf("a sort of a past statement plans an edit of the query (the current one refuses: %q)", reason)
				}
			})
		})
	}
}

// A script run ending while a past run shows: the past run stays shown,
// the script stays held and is not listed twice once recorded.
func TestJobPickRunEndsWhilePastPicked(t *testing.T) {
	p := newPastRunShell(t, 2)

	p.open(t, 1)
	id := p.open(t, 0)
	p.record(t, id, "job_seed_001", "", 2*time.Hour)

	onMain(t, func() { p.s.loadPastRuns() })
	waitMain(t, "the seeded past run", func() bool { return pastRoot(p.s, "job_seed_001").Past != 0 })

	p.fake.Latency = 150 * time.Millisecond

	var script *app.Run

	onMain(t, func() {
		p.s.RunSQL(pickTestScript)
		script = p.s.Results.Current()
	})

	waitMain(t, "the script's job", func() bool { return script.Snapshot().Job != nil && len(p.s.JobList().Rows()) > 0 })

	past := pastRoot(p.s, "job_seed_001").Past
	pickItem(t, p.s, p.s.JobList().PastItem(past, -1))
	waitMain(t, "the past job", func() bool { return shownJobID(p.s) == "job_seed_001" })

	onMain(t, func() {
		if p.s.HeldRun() != script {
			t.Error("the running script is not held")
		}
	})

	waitDone(t, script)
	p.fake.Latency = 0

	job := script.Snapshot().Job.JobID

	waitMain(t, "the script recorded and the past runs read again", func() bool {
		runs, err := p.db.FileRuns(context.Background(), id, "", 10)

		return err == nil && len(runs) == 2 && p.s.pick.past.Has(runs[0].ID)
	})

	onMain(t, func() {
		if shownJobID(p.s) != "job_seed_001" {
			t.Errorf("after the script ended Results shows %q, want the past job", shownJobID(p.s))
		}

		if p.s.HeldRun() != script {
			t.Error("the script is no longer held")
		}

		if pastRoot(p.s, job).Past != 0 {
			t.Error("the finished current script is listed as a past run too")
		}

		roots := 0

		for _, r := range p.s.JobList().all {
			if r.Stmt < 0 && r.Group < 0 {
				roots++
			}
		}

		if roots != 2 {
			t.Errorf("%d run roots, want 2 (current and one past)", roots)
		}
	})

	pickItem(t, p.s, p.s.JobList().Item(-1))
	waitMain(t, "the script back", func() bool { return p.s.Results.Current() == script })
}
