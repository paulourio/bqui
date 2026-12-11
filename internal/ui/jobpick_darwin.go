//go:build darwin

package ui

import (
	"context"
	"log/slog"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
)

// scriptRefreshEvery is how often a running script's statements are
// listed again; after the script ended, a listing that still shows a
// statement running is made again as often, at most maxUnsettledListings
// times (variables for tests).
var (
	scriptRefreshEvery   = 2 * time.Second
	maxUnsettledListings = 15
)

// pickHost is what a window does for its job tree's picks.
type pickHost interface {
	// detachShown takes the shown run out of Results with what showing
	// it again needs (nil: none shown).
	detachShown() *parked
	// showHeld gives a run detachShown took back to Results.
	showHeld(p *parked)
	// openChild is a run of a statement's job and the window's ownership
	// of it, which showChild hands to Results.
	openChild(ref bq.JobRef) (*app.Run, func())
	showChild(r *app.Run, release func())
	// showListing shows a script's statement listing in the tabs that
	// follow the pick (the script itself is picked; state is the run's),
	// hideListing their own views again.
	showListing(parent *bigquery.Job, s app.Script, state string, d stageDetails, v listingView)
	// showGroupInfo shows a picked group's summary in Job info.
	showGroupInfo(sections []app.Section)
	hideListing()
	// openWindow opens a Results window of a run (the run's own, for the
	// root) or of a statement's job; copyJSON copies a job's jobs.get
	// answer as JSON.
	openWindow(r *app.Run, ref bq.JobRef)
	copyJSON(ref bq.JobRef)
	// focusLineage selects a statement's box in the window's lineage, by
	// where the statement is in the open query (nil: none).
	focusLineage(st *app.Statement, sql string, run int)
	// goToStatement moves the editor to a statement of the run whose SQL
	// is sql (run is its run ID) and focuses the editor.
	goToStatement(st app.Statement, sql string, run int)
	// revealStatement scrolls the editor to the beginning of statement st
	// without taking keyboard focus (nil: cancels a pending reveal).
	revealStatement(st *app.Statement, sql string, run int)
	// tintStatement tints a statement's lines in the editor (nil: clears
	// the tint).
	tintStatement(st *app.Statement, sql string, run int)
	// main runs fn on the main thread unless the window closed.
	main(fn func())
}

// jobPick is a run's job tree and the job its panes show. Picking a
// statement shows a run of its job (app.Runner.OpenJob) in Results, which
// every other tab follows; the script's own run is held meanwhile and
// shown again when the root is picked. Main thread only.
type jobPick struct {
	host  pickHost
	list  *JobList
	store *app.ScriptStore

	run    *app.Run // the run the tree describes (nil: none)
	snap   app.RunSnapshot
	parent *bigquery.Job // the run's job, as last reported
	script app.Script
	picked int // -1: the run's own job, or a group (pickedKey); pickGone: see pickedJob
	// pickedJob is the picked statement's job ID ("" none): its index
	// shifts once the listing passes MaxChildJobs and drops the oldest
	// jobs, so each listing finds it again (resolvePick).
	pickedJob string
	// pickedKey is the picked group's statement (nil: no group picked).
	pickedKey *app.StatementKey
	// formatter words a group's summary (pricing, time zone).
	formatter app.Formatter

	// userPicked is set by a pick the user made during this run: the
	// end of the run then leaves the pick alone.
	userPicked bool
	// stayOnScript is set for a run shown again when its query is
	// opened again (D10) and in a Results window (D4 A): it keeps the
	// script picked. Any other script run (run now, opened from History
	// or Runs, restored at launch) picks its last statement once its
	// listing is final.
	stayOnScript, endPicked bool
	unfolded                bool // the tree was unfolded for this run

	held         *parked  // the script's run while a statement shows
	child        *app.Run // the shown statement's run
	childRunning bool     // the child was opened before its statement finished

	// details are the statements' stage counts read with jobs.get while
	// the listing shows (at most maxStatementDetails, statementFetchers
	// at once; fetchCtx ends them with the run).
	// fetchGen is bumped only by reset: a newer listing does not stale a
	// read of a finished job, so reads in flight keep their slot.
	details  stageDetails
	fetching int
	fetchGen int
	// showQueued is set while a showSoon is posted.
	showQueued bool
	fetchCtx   context.Context
	fetchEnd   context.CancelFunc

	gen         int
	cancel      context.CancelFunc
	loading     bool
	again       bool // follow again when the load in flight ends
	loadedAt    time.Time
	finalLoaded bool
	unsettled   int // final listings that still showed a statement running
	// listFailures counts final listings that failed (jobs.list denied,
	// an outage); past maxUnsettledListings the tree stops listing and
	// says why (listFailed).
	listFailures int
	listFailed   string
	refresh      *time.Timer
}

func newJobPick(host pickHost, store *app.ScriptStore) *jobPick {
	p := &jobPick{host: host, store: store, picked: -1}
	p.list = newJobList(p.userPick)
	p.list.onReclick = p.userReclick
	p.list.onDoubleClick = p.userDoubleClick
	p.list.menu = p.menu

	return p
}

// update routes an update of r: the run the tree describes refreshes
// it, held or shown; a statement's run is the panes' alone.
func (p *jobPick) update(r *app.Run, shown bool) {
	switch {
	case r == p.child:
	case p.held != nil && r == p.held.run, shown:
		p.follow(r)
	}
}

// follow notes that r, the run the tree describes, changed: a new run
// starts a new tree; a script lists its statements (again every
// scriptRefreshEvery while it runs, once more when it ends).
func (p *jobPick) follow(r *app.Run) {
	if r == nil {
		p.drop(nil)

		return
	}

	if r != p.run {
		p.reset()
		p.run = r
	}

	p.snap = r.Snapshot()
	if p.snap.JobDetails != nil {
		p.parent = p.snap.JobDetails
	}

	if !app.IsScriptJob(p.parent) {
		p.showSoon() // one rebuild per turn, however many updates came

		return
	}

	if !p.unfolded {
		p.unfolded = true
		p.list.SetFolded(false)
	}

	final := p.final()

	switch {
	case p.loading:
		p.again = true
	case final && p.finalLoaded:
	case final || time.Since(p.loadedAt) >= scriptRefreshEvery:
		p.load(final)
	default:
		p.schedule()
	}

	p.showSoon() // one rebuild per turn, however many updates came
}

// followOnScript follows r and keeps the script picked when its listing
// is final: a run shown again because its query was opened again (D10),
// or a Results window's copy (D4 A).
func (p *jobPick) followOnScript(r *app.Run) {
	p.follow(r)
	p.stayOnScript = true
}

// final reports that the run's job has finished, so its statement list
// no longer changes.
func (p *jobPick) final() bool {
	if !runGoingState(p.snap.State) {
		return true
	}

	return p.parent != nil && p.parent.Status != nil && p.parent.Status.State == "DONE"
}

// load lists the script's statements off the main thread.
func (p *jobPick) load(final bool) {
	if p.snap.Job == nil {
		return
	}

	// A timer set before this load would fire for an older generation and
	// do nothing; the load sets the next one when it ends.
	if p.refresh != nil {
		p.refresh.Stop()
		p.refresh = nil
	}

	p.gen++
	gen, ref, total, prev := p.gen, *p.snap.Job, int64(0), p.script

	// An incremental listing stops at the newest child it knew finished,
	// taking every older one as finished too; the last retry of a listing
	// that stays unsettled reads them all again in case one was not.
	if p.unsettled == maxUnsettledListings-1 {
		prev = app.Script{}
	}

	if st := p.parent.Statistics; st != nil {
		total = st.NumChildJobs
	}

	ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
	p.cancel, p.loading = cancel, true

	go func() {
		sc, err := p.store.Refresh(ctx, prev, ref, final, total) // reads only what is new
		cancel()

		p.host.main(func() {
			if gen != p.gen {
				return
			}

			p.loading, p.loadedAt = false, time.Now()

			if err != nil {
				slog.Default().Warn("script statements", "job", ref.JobID, "error", err)
				p.listingFailed(err, final)
			} else {
				p.listFailed = ""
				p.loaded(sc, final)
			}

			if p.again {
				p.again = false
				p.follow(p.run)
			} else if !p.finalLoaded {
				p.schedule()
			}
		})
	}()
}

// listingFailed counts a failed final listing: past the bound on
// listings after a script ends, the tree stops listing and says why. A
// failing listing while the script runs is retried with the run.
func (p *jobPick) listingFailed(err error, final bool) {
	if !final {
		return
	}

	if p.listFailures++; p.listFailures >= maxUnsettledListings {
		p.finalLoaded = true
		p.listFailed = listingFailedNote + err.Error()
		p.show()
	}
}

// listingFailedNote leads the tree's note when its script's statements
// could not be listed.
const listingFailedNote = "Statements could not be listed: "

// loaded shows a listing; the final one picks the script's last
// statement unless the user picked a node meanwhile or the run is shown
// again for its query (stayOnScript).
func (p *jobPick) loaded(sc app.Script, final bool) {
	sc = app.MarkHandled(sc, final && runNodeState(p.snap, p.parent) == app.StatementDone)

	if final && !sc.Settled() {
		// BigQuery may list a statement running for a while after its
		// script ended: list again, and past the bound say so.
		if p.unsettled++; p.unsettled < maxUnsettledListings {
			final = false
		} else {
			sc = sc.MarkUnsettled()
		}
	}

	p.script = sc
	p.resolvePick()
	p.finalLoaded = p.finalLoaded || final
	p.show()
	p.reopenChild()

	if final && !p.stayOnScript && !p.userPicked && !p.endPicked {
		p.endPicked = true

		if i := sc.ResultStatement(); i >= 0 {
			p.pick(i)
		}
	}
}

// schedule lists a running script again after scriptRefreshEvery, also
// when no run update comes meanwhile.
func (p *jobPick) schedule() {
	if p.refresh != nil {
		return
	}

	gen := p.gen
	p.refresh = time.AfterFunc(scriptRefreshEvery, func() {
		p.host.main(func() {
			p.refresh = nil

			if gen == p.gen && p.run != nil && !p.loading {
				p.follow(p.run)
			}
		})
	})
}

// show lists the run's job and its statements in the tree.
func (p *jobPick) show() {
	if p.run == nil || p.snap.Job == nil {
		p.list.Show(nil, "")
		p.host.hideListing()

		return
	}

	rows := app.JobListRows(p.parent, p.script, time.Now())
	if !strings.Contains(rows[0].Label, " · ") && !p.snap.Started.IsZero() {
		rows[0].Label += " · " + p.snap.Started.Local().Format("15:04") // the job's creation time is not known yet
	}
	if rows[0].State = runNodeState(p.snap, p.parent); rows[0].ToolTip == "" {
		rows[0].ToolTip = p.snap.Job.JobID
	}

	groups := app.GroupStatements(p.script)
	view, g := p.view(groups)
	if p.list.picked.group = g; g >= 0 {
		p.list.picked.stmt = -1
	}
	note := p.script.Note()
	if p.listFailed != "" {
		note = p.listFailed
	}

	p.list.Show(rows, note)

	if p.held == nil && p.picked < 0 && app.IsScriptJob(p.parent) {
		p.prefetch()
		p.host.showListing(p.parent, p.script, rows[0].State, p.details, view)

		if g >= 0 {
			p.host.showGroupInfo(app.GroupSummary(p.script, groups[g], p.formatter))
		}
	} else {
		p.host.hideListing()
	}
}

// view is what the listing shows: the picked group's runs, or every
// statement; each grouped run carries its "#k of N". g is the picked
// group's index (-1: none).
func (p *jobPick) view(groups []app.StatementGroup) (listingView, int) {
	v, g := listingView{runOf: map[int]string{}}, -1

	for i, grp := range groups {
		if len(grp.Runs) > 1 {
			for k, run := range grp.Runs {
				v.runOf[run] = app.RunLabel(k, len(grp.Runs))
			}
		}

		if p.pickedKey != nil && grp.Key == *p.pickedKey && len(grp.Runs) > 1 {
			g, v.index = i, grp.Runs
		}
	}

	return v, g
}

// userPickGroup picks group g of the tree: the listing narrows to its
// runs, Job info sums them up, and the lineage and the editor show the
// statement they all run.
func (p *jobPick) userPickGroup(g int) {
	groups := app.GroupStatements(p.script)
	if p.run == nil || g < 0 || g >= len(groups) {
		p.list.SelectNode(p.list.picked)

		return
	}

	p.userPicked = true
	p.backToScript() // shown once, below, with the group's listing

	key := groups[g].Key
	p.pickedKey = &key
	st := p.script.Statements[groups[g].Runs[0]]
	p.host.focusLineage(&st, p.runSQL(), p.snap.ID)
	p.host.tintStatement(&st, p.runSQL(), p.snap.ID)
	p.host.revealStatement(&st, p.runSQL(), p.snap.ID)
	p.show()
}

// userReclick reveals an already-picked node's statement in the editor
// again without reloading its run (the root: nothing).
func (p *jobPick) userReclick(n treeNode) {
	switch {
	case n.group >= 0:
		p.reclickGroup(n.group)
	case n.stmt >= 0:
		p.reclickStatement(n.stmt)
	}
}

// reclickStatement reveals statement stmt's beginning in the editor.
func (p *jobPick) reclickStatement(stmt int) {
	if p.run == nil || stmt < 0 || stmt >= len(p.script.Statements) {
		return
	}

	st := p.script.Statements[stmt]
	p.host.revealStatement(&st, p.runSQL(), p.snap.ID)
}

// reclickGroup reveals group g's statement in the editor.
func (p *jobPick) reclickGroup(g int) {
	groups := app.GroupStatements(p.script)
	if p.run == nil || g < 0 || g >= len(groups) || len(groups[g].Runs) == 0 {
		return
	}

	st := p.script.Statements[groups[g].Runs[0]]
	p.host.revealStatement(&st, p.runSQL(), p.snap.ID)
}

// userDoubleClick moves the editor cursor and keyboard focus to node
// n's statement (the root: nothing).
func (p *jobPick) userDoubleClick(n treeNode) {
	switch {
	case n.group >= 0:
		p.doubleClickGroup(n.group)
	case n.stmt >= 0:
		p.doubleClickStatement(n.stmt)
	}
}

// doubleClickStatement moves the editor cursor and keyboard focus to
// statement stmt.
func (p *jobPick) doubleClickStatement(stmt int) {
	if p.run == nil || stmt < 0 || stmt >= len(p.script.Statements) {
		return
	}

	if st := p.script.Statements[stmt]; st.Pos.Line > 0 {
		p.goTo(st)
	}
}

// doubleClickGroup moves the editor cursor and keyboard focus to group
// g's statement.
func (p *jobPick) doubleClickGroup(g int) {
	groups := app.GroupStatements(p.script)
	if p.run == nil || g < 0 || g >= len(groups) || len(groups[g].Runs) == 0 {
		return
	}

	if st := p.script.Statements[groups[g].Runs[0]]; st.Pos.Line > 0 {
		p.goTo(st)
	}
}

// runNodeState is the root's state: the run's outcome once it ended (its
// last job snapshot may predate it), else the state of its job, parent.
// A going run whose job BigQuery has not described yet is running: the
// first description comes with the first progress poll, 10 s or more
// after the start, and until then JobState reads pending.
func runNodeState(snap app.RunSnapshot, parent *bigquery.Job) string {
	switch snap.State {
	case app.RunFailed:
		return app.StatementFailed
	case app.RunCancelled:
		return app.StatementCancelled
	case app.RunDone:
		return app.StatementDone
	case app.RunRunning, app.RunFetching:
	}

	if parent == nil || parent.Status == nil {
		return app.StatementRunning
	}

	if job := app.JobState(parent); job != app.StatementDone {
		return job
	}

	return app.StatementRunning // rows still loading
}

// statementFetchers is how many statement jobs the listing reads at once.
const statementFetchers = 4

// stageDetails are the stage counts the listing read from statements'
// jobs, by job ID, and the reads in flight.
type stageDetails struct {
	Stages  map[string]app.StageCount
	Pending map[string]bool
	Limit   bool // the script has more statements than are read
}

// prefetch reads the stage counts the listing lacks: each finished
// statement among the first maxStatementDetails without a listed plan,
// statementFetchers at a time, through the window's job cache.
func (p *jobPick) prefetch() {
	sts := p.script.Statements
	p.details.Limit = len(sts) > maxStatementDetails

	if p.fetchCtx == nil {
		p.fetchCtx, p.fetchEnd = context.WithCancel(context.Background())
	}

	for _, st := range sts[:min(len(sts), maxStatementDetails)] {
		if p.fetching >= statementFetchers {
			return
		}

		id := st.Ref.JobID
		_, known := p.details.Stages[id]

		if st.State != app.StatementDone || st.Stages.Known || known || p.details.Pending[id] {
			continue
		}

		if p.details.Pending == nil {
			p.details.Pending, p.details.Stages = map[string]bool{}, map[string]app.StageCount{}
		}

		if c, ok := p.store.StageCount(st.Ref); ok { // read before: no request
			p.details.Stages[id] = c

			continue
		}

		p.details.Pending[id] = true
		p.fetching++
		p.fetch(st.Ref)
	}
}

// fetch reads one statement's job off the main thread.
func (p *jobPick) fetch(ref bq.JobRef) {
	parent, gen := p.fetchCtx, p.fetchGen

	go func() {
		ctx, cancel := context.WithTimeout(parent, metadataTimeout)
		j, err := p.store.Job(ctx, ref)
		cancel()

		p.host.main(func() {
			if gen != p.fetchGen {
				return
			}

			p.fetching--
			delete(p.details.Pending, ref.JobID)

			c := app.StagesOf(j)
			if err != nil {
				c = app.StageCount{} // unknown: shown as —, not read again
			}

			p.details.Stages[ref.JobID] = c
			p.showSoon()
		})
	}()
}

// showSoon shows the tree and listing once on the next turn of the main
// loop, however many stage reads end in this one.
func (p *jobPick) showSoon() {
	if p.showQueued {
		return
	}

	p.showQueued = true
	gen := p.fetchGen

	p.host.main(func() {
		p.showQueued = false

		if gen == p.fetchGen {
			p.show()
		}
	})
}

// pickGone is picked for a statement whose job left the listing (past
// MaxChildJobs): the panes keep showing it, the tree marks nothing.
const pickGone = -2

// resolvePick finds the picked statement in a new listing by its job.
func (p *jobPick) resolvePick() {
	if p.pickedJob == "" {
		return
	}

	p.picked = pickGone

	for i, st := range p.script.Statements {
		if st.Ref.JobID == p.pickedJob {
			p.picked = i

			break
		}
	}
}

// userPick is a pick the user made in the tree.
func (p *jobPick) userPick(n treeNode) {
	if n.group >= 0 {
		p.userPickGroup(n.group)

		return
	}

	p.pickStatement(n.stmt)
}

// pickStatement is a pick of the script's statement stmt (-1: the
// script) the user made in the tree, the listing or View Results.
func (p *jobPick) pickStatement(stmt int) {
	if p.run == nil {
		p.list.Select(p.picked)

		return
	}

	p.userPicked = true
	p.pick(stmt)

	if stmt >= 0 && stmt < len(p.script.Statements) && p.picked == stmt {
		st := p.script.Statements[stmt]
		p.host.revealStatement(&st, p.runSQL(), p.snap.ID)
	}
}

// pick shows node stmt in the panes: the script's run for -1, a run of
// that statement's job otherwise.
func (p *jobPick) pick(stmt int) {
	if stmt >= len(p.script.Statements) || stmt < -1 {
		p.list.Select(p.picked)

		return
	}

	p.pickedKey = nil

	if stmt < 0 {
		p.backToScript()
		p.show()

		return
	}

	if p.held == nil {
		if p.held = p.host.detachShown(); p.held == nil {
			p.list.Select(p.picked) // nothing to show it in

			return
		}
	}

	st := p.script.Statements[stmt]
	p.picked, p.pickedJob = stmt, st.Ref.JobID
	p.list.Select(stmt)
	child, release := p.host.openChild(st.Ref)
	p.child = child
	p.childRunning = st.State == app.StatementRunning || st.State == app.StatementPending
	p.host.hideListing()
	p.host.showChild(child, release)
	p.host.focusLineage(&st, p.runSQL(), p.snap.ID)
	p.host.tintStatement(&st, p.runSQL(), p.snap.ID)
}

// backToScript picks the script's own run in the tree and the panes,
// without showing the listing yet.
func (p *jobPick) backToScript() {
	p.picked, p.pickedJob = -1, ""
	p.list.Select(-1)

	if h := p.held; h != nil {
		p.held, p.child = nil, nil
		p.host.showHeld(h)
	}

	p.host.focusLineage(nil, "", 0)
	p.host.tintStatement(nil, "", 0)
	p.host.revealStatement(nil, "", 0)
}

// reopenChild opens the shown statement again once the listing reports
// it finished: it was opened running, with a partial plan and rows.
func (p *jobPick) reopenChild() {
	if p.child == nil || !p.childRunning || p.picked < 0 || p.picked >= len(p.script.Statements) {
		return
	}

	switch p.script.Statements[p.picked].State {
	case app.StatementRunning, app.StatementPending:
		return
	}

	p.pick(p.picked)
}

// heldGoing reports a held script run that still runs.
func (p *jobPick) heldGoing() bool { return p.held != nil && runGoing(p.held.run) }

// cancelHeld stops and gives up a held script run (its query goes to
// the Trash), forgetting the tree.
func (p *jobPick) cancelHeld() {
	if p.held != nil {
		p.held.run.Cancel()
	}

	p.drop(nil)
}

// Menu titles of a job tree node and a listing row.
const (
	openJobWindowTitle = "Open in New Window"
	copyJobJSONTitle   = "Copy as JSON"
	goToStatementTitle = "Go to Statement in Editor"
	stillRunningTip    = "The statement is still running"
)

// menu is node n's context menu: a statement's or the root's (a
// group's: none).
func (p *jobPick) menu(n treeNode) []appkit.MenuItem {
	if n.group >= 0 {
		return nil
	}

	return p.statementMenu(n.stmt)
}

// statementMenu is statement stmt's context menu (-1: the run's job):
// Open in New Window, Copy as JSON, and Go to Statement for a statement.
func (p *jobPick) statementMenu(stmt int) []appkit.MenuItem {
	if p.run == nil || p.snap.Job == nil || stmt >= len(p.script.Statements) {
		return nil
	}

	run, ref, running := p.nodeRun(stmt)
	open := appkit.MenuItem{
		Title: openJobWindowTitle, Symbol: "macwindow.badge.plus",
		Run:     func() { p.host.openWindow(run, ref) },
		Enabled: func() bool { return !running },
	}

	if running {
		open.ToolTip = stillRunningTip
	}

	items := []appkit.MenuItem{
		open,
		{Title: copyJobJSONTitle, Symbol: "curlybraces", Run: func() { p.host.copyJSON(ref) }},
	}

	if stmt >= 0 && p.script.Statements[stmt].Pos.Line > 0 {
		st := p.script.Statements[stmt]
		items = append(items, appkit.MenuItem{Title: goToStatementTitle, Symbol: "text.cursor", Run: func() { p.goTo(st) }})
	}

	return items
}

// goTo moves the editor to statement st of the run.
func (p *jobPick) goTo(st app.Statement) { p.host.goToStatement(st, p.runSQL(), p.snap.ID) }

// runSQL is the SQL the run sent: its own, or its job's query (a job
// opened from History).
func (p *jobPick) runSQL() string {
	if p.snap.SQL != "" {
		return p.snap.SQL
	}

	if j := p.parent; j != nil && j.Configuration != nil && j.Configuration.Query != nil {
		return j.Configuration.Query.Query
	}

	return ""
}

// nodeRun is node stmt's job, and the run that shows it when it is the
// root (nil for a statement); running says it has not finished.
func (p *jobPick) nodeRun(stmt int) (*app.Run, bq.JobRef, bool) {
	if stmt < 0 {
		run := p.run

		return run, *p.snap.Job, runGoingState(p.snap.State)
	}

	st := p.script.Statements[stmt]

	return nil, st.Ref, st.State == app.StatementRunning || st.State == app.StatementPending
}

// backOut picks the script again (its query's panes are being parked:
// they keep the script's run).
func (p *jobPick) backOut() {
	if p.held != nil {
		p.pick(-1)
	}
}

// drop forgets the tree's run (another run shows, the window closes):
// the held script run is given up, unless it is keep, which Results
// takes back. The shown statement's run is Results', which releases it
// with whatever it shows next.
func (p *jobPick) drop(keep *app.Run) {
	if h := p.held; h != nil && h.run != keep {
		h.drop()
	}

	p.held, p.child = nil, nil
	p.reset()
	p.list.Show(nil, "")
	p.host.hideListing()
	p.host.focusLineage(nil, "", 0)
	p.host.tintStatement(nil, "", 0)
	p.host.revealStatement(nil, "", 0)
}

// reset forgets the run: its tree, pick and loads.
func (p *jobPick) reset() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}

	if p.refresh != nil {
		p.refresh.Stop()
		p.refresh = nil
	}

	if p.fetchEnd != nil {
		p.fetchEnd()
		p.fetchCtx, p.fetchEnd = nil, nil
	}

	p.details, p.fetching = stageDetails{}, 0
	p.fetchGen++

	p.gen++
	p.run, p.snap, p.parent, p.script = nil, app.RunSnapshot{}, nil, app.Script{}
	p.picked, p.userPicked, p.stayOnScript, p.endPicked, p.unfolded = -1, false, false, false, false
	p.pickedKey, p.pickedJob = nil, ""
	p.loading, p.again, p.finalLoaded, p.loadedAt, p.unsettled = false, false, false, time.Time{}, 0
	p.listFailures, p.listFailed = 0, ""
}

// sortTarget is the statement a sort of cur edits when cur is the shown
// statement of script run id: ok is false for any other result, and
// reason says why the statement cannot be edited ("": it can).
func (p *jobPick) sortTarget(id int, cur *app.Run) (st app.Statement, reason string, ok bool) {
	if p.run == nil || p.snap.ID != id || p.child == nil || cur != p.child ||
		p.picked < 0 || p.picked >= len(p.script.Statements) || p.script.Statements[p.picked].Ref.JobID != p.pickedJob {
		return app.Statement{}, "", false
	}

	return p.script.Statements[p.picked], app.StatementEditRefusal(p.script, p.picked), true
}
