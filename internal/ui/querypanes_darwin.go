//go:build darwin

package ui

import (
	"context"
	"log/slog"
	"maps"
	"strconv"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// The bottom panes follow the open query. Opening another query parks the
// shown run (it keeps going) with the selected tab, under the query's
// document key; opening the query again shows them, with no request. A
// query with nothing parked starts with empty panes on the Lineage tab
// (Results with lineage off), which offer its last recorded run
// (SetPastRun) when it has one. When the user opens a query whose last
// run is the current account's and finished well within BigQuery's
// result lifetime (app.OpensPastRun), its results load at once instead.

// parked is a run shown for a query that is no longer open, with what
// showing it again needs: its chart's source (the picks it uses), its
// column-styles key and its query file. The slot holds the pane's
// ownership of the run (release, the creator's: app.Run.Release); a
// results window sharing the run keeps it alive past the slot.
type parked struct {
	run       *app.Run
	release   func()
	chart     chartSource
	styleKey  string
	fileID    string
	editorRun *editorRun
	autoPast  *autoPast
}

// runGoing reports whether r has not finished: parking never closes it.
func runGoing(r *app.Run) bool { return runGoingState(r.Snapshot().State) }

func parkedGoing(p *parked) bool { return runGoing(p.run) }

// parkedRunningQuery excludes RunKindJob (reopened past-job fetches such as
// autoPast) from MaxRunningQueries and busy() checks.
func parkedRunningQuery(p *parked) bool {
	snap := p.run.Snapshot()

	return snap.Kind != app.RunKindJob && runGoingState(snap.State)
}

// followPanes switches the bottom panes to the document now open, if it
// changed. The first call (the window's launch) only notes the document:
// restoreLayout then shows the saved results and tab. prevRun is the
// outgoing document's editorRun (captured before clearEditorRun) so it can
// be parked with its run and restored on return.
func (s *Shell) followPanes(prevRun *editorRun) {
	key := s.Workspace.DocKey()
	if s.panesFollowed && key == s.panesDoc {
		return
	}

	first, prev := !s.panesFollowed, s.panesDoc
	s.panesFollowed, s.panesDoc = true, key
	s.pastRunGen++ // a lookup for the previous document is stale
	s.querySeen(s.Workspace.DocPath())

	if first {
		s.autoPast = nil
		// The launch restores the saved results, if any (restoreLayout);
		// it never loads a past run by itself (safe mode relies on it).
		s.offerPastRun(false)
		s.loadPastRuns()

		return
	}

	s.pick.setPast(nil, false) // the previous query's runs
	s.parkPanes(prev, prevRun)
	s.autoPast = nil
	s.restorePanes(key)
	s.loadPastRuns()
}

// parkPanes stores the panes' run and tab under key, leaving the run
// going, and gives up the runs the store lets go: each closes unless a
// results window still shares it.
func (s *Shell) parkPanes(key string, prevRun *editorRun) {
	if key == "" {
		return
	}

	s.pick.backOut() // a statement's run is not parked: its script's is

	e := app.PanesEntry[*parked]{Tab: s.SelectedTab()}
	if p := s.detachShown(); p != nil {
		p.run.ParkCache()

		if prevRun != nil && prevRun.doc == key && prevRun.ownsRun(p.run.Snapshot().ID) {
			prevRun.cleared = true // leaving the document cleared Monaco's run mark
			p.editorRun = prevRun
		}

		if s.autoPast != nil && s.autoPast.run == p.run {
			p.autoPast = s.autoPast
		}

		e.Run = p
	}

	for _, p := range s.panes.Park(key, e, parkedGoing) {
		p.drop()
	}
}

// detachShown takes the shown run out of Results with what showing it
// again needs (nil when none shows); the caller holds Results' ownership
// of it.
func (s *Shell) detachShown() *parked {
	styleKey := s.Results.StyleKey()

	r, release := s.Results.Detach()
	if r == nil {
		return nil
	}

	return &parked{
		run: r, release: release, chart: s.Chart.source(r), styleKey: styleKey,
		fileID: s.resultsFileOf(r.Snapshot().ID),
	}
}

// showHeld shows a run detachShown took (parked or held by the job tree)
// again: Results takes back its ownership.
func (s *Shell) showHeld(p *parked) {
	s.showRunCore(p.run, p.chart)

	if p.fileID != "" {
		s.resultsFile = shownFile{run: p.run.Snapshot().ID, file: p.fileID}
	}

	s.Results.SetStyleKey(p.styleKey)
	s.showRunDetails(p.run.Snapshot())
}

// openChild is a run of a script statement's job (the job tree's pick).
func (s *Shell) openChild(ref bq.JobRef) (*app.Run, func()) {
	r := s.Runner.OpenJob(ref)

	return r, r.Release
}

// showPast shows a run of a past run's job (the job tree's pick) as Show
// Results does, on Results unless the selected tab follows picks.
// Results takes the creator's ownership (release is r.Release). Only a
// past run's own job (root) binds the editor run, so sorting it can
// edit the query: a statement's job may be one a loop or EXECUTE
// IMMEDIATE ran, which the query does not hold as sent. The binding of
// an earlier past pick goes first.
func (s *Shell) showPast(r *app.Run, _ func(), fileID string, root bool) {
	s.showRunCore(r, s.chartSource(r))
	s.dropPastBinding()

	switch {
	case fileID == "":
	case root && fileID == s.Workspace.FileID():
		s.adoptPastRun(r, fileID)
		s.pastBound = r.Snapshot().ID
	default:
		s.noteResultsFile(r, fileID) // the query file's column styles
	}

	switch s.SelectedTab() {
	case TabLineage, TabDiags, TabHistory:
		s.SelectTab(TabResults)
	}
}

// dropPastBinding forgets the editor run a past pick bound (or is
// waiting to bind), with its marks; another run's stays.
func (s *Shell) dropPastBinding() {
	id := s.pastBound
	if id == 0 {
		return
	}

	s.pastBound = 0

	if s.sortEdits.bindID == id {
		s.sortEdits.bindID, s.sortEdits.bindDoc = 0, ""
	}

	if er := s.editorRun; er != nil && er.id == id {
		s.clearEditorRun()
	}
}

// loadPastRuns reads the open query's past runs off the main thread and
// lists them in the job tree (a draft or an unsaved query: none). A
// failed read keeps the list shown.
func (s *Shell) loadPastRuns() {
	if s.pick == nil {
		return
	}

	s.pastListGen++
	gen := s.pastListGen
	// Read on the main thread, which alone replaces s.Workspace (a library
	// switch); the read below then needs no lock.
	ws := s.Workspace

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runsTimeout)
		defer cancel()

		runs, cut, err := ws.RecentRuns(ctx, time.Now())

		s.main(func() {
			switch {
			case gen != s.pastListGen:
			case err != nil:
				slog.Default().Warn("past runs", "err", err)
			default:
				s.pick.setPast(runs, cut)
			}
		})
	}()
}

// showChild shows a statement's run; the script's editor run keeps its
// marks.
// Results takes the creator's ownership (release is r.Release).
func (s *Shell) showChild(r *app.Run, _ func()) { s.showRunCore(r, s.chartSource(r)) }

// showListing lists a script's statements in the tabs that follow the
// job tree's pick, hideListing gives them back their own views.
func (s *Shell) showListing(parent *bigquery.Job, sc app.Script, state string, d stageDetails, v listingView) {
	s.Script.show(parent, sc, state, s.usage.Pricing(), d, v)
	s.syncControls()
}

func (s *Shell) hideListing() { s.Script.hide() }

// showGroupInfo shows a picked group's summary in Job info.
func (s *Shell) showGroupInfo(sections []app.Section) { s.Job.ShowSections(sections) }

// noStatementHere is the status when the open query does not hold a
// script whose statement the user wants to see.
const noStatementHere = "The open query does not contain this script"

// goToStatement moves the editor to statement st of the run with ID run,
// whose SQL is sql: where sql occurs once in the open query, else where
// the editor run of that script started (its marks still in place).
func (s *Shell) goToStatement(st app.Statement, sql string, run int) {
	s.stmtRevealGen++
	gen := s.stmtRevealGen

	s.statementInEditor(st, sql, run, func(line, col, _ int, ok bool) {
		if gen != s.stmtRevealGen {
			return
		}

		if !ok {
			s.status(noStatementHere)

			return
		}

		s.Editor.GoToNearTop(line, col)
	})
}

// revealStatement scrolls the editor to show the beginning of statement st
// near the top of the viewport without taking keyboard focus (nil: cancels
// any pending reveal). Does nothing when the open query does not hold the
// run's script.
func (s *Shell) revealStatement(st *app.Statement, sql string, run int) {
	s.stmtRevealGen++
	gen := s.stmtRevealGen

	if st == nil {
		return
	}

	s.statementInEditor(*st, sql, run, func(line, col, _ int, ok bool) {
		if ok && gen == s.stmtRevealGen {
			s.Editor.RevealNearTop(line, col)
		}
	})
}

// tintStatement tints statement st's lines in the open query, if it holds
// the run's script (nil: clears the tint).
func (s *Shell) tintStatement(st *app.Statement, sql string, run int) {
	s.tintGen++
	gen := s.tintGen

	s.Editor.ClearStatementTint()

	if st == nil {
		return
	}

	s.statementInEditor(*st, sql, run, func(line, _, endLine int, ok bool) {
		if ok && gen == s.tintGen {
			s.Editor.TintStatement(line, endLine)
		}
	})
}

// statementInEditor finds statement st of the run with ID run, whose SQL
// is sql, in the open query off the main thread: where sql occurs once,
// else where the editor run of that script started (its marks still in
// place). done gets the statement's first line and column and its last
// line on the main thread; ok is false when the query does not hold it.
func (s *Shell) statementInEditor(st app.Statement, sql string, run int, done func(line, col, endLine int, ok bool)) {
	doc := s.Workspace.Tab().SQL

	fallback, edited, steps := s.runMarks(run, sql)

	go func() {
		o, ok := app.FindRunOrigin(doc, sql)
		line, col, endLine, edit := 0, 0, 0, false

		if !ok {
			line, col, endLine, edit = statementInEdits(doc, sql, edited, steps, st)
		}

		s.main(func() {
			if edit {
				done(line, col, endLine, s.Workspace.Tab().SQL == doc)

				return
			}

			if !ok && fallback != nil {
				o, ok = *fallback, true
			}

			line, col, endLine, found := 0, 0, 0, false
			if ok {
				line, col, found = app.DocPos(sql, o, st.Pos)
				endLine = line

				if e, _, eok := app.DocPos(sql, o, st.End); eok && e >= line {
					endLine = e
				}
			}

			done(line, col, endLine, found && s.Workspace.Tab().SQL == doc)
		})
	}()
}

// runMarks is what the editor run of script run id knows of where its
// sql is: its first position while its marks stay (nil: none), and the
// texts its sort edits left, newest first, with the edits that made them.
func (s *Shell) runMarks(run int, sql string) (fallback *app.RunOrigin, edited []string, steps map[string]app.EditSteps) {
	m := s.editorRun
	if m == nil || m.id != run || !m.placed || m.doc != s.Workspace.DocKey() {
		return nil, nil, nil
	}

	if !m.cleared {
		o := m.origin
		fallback = &o
	}

	if m.sql == sql {
		edited, steps = runTexts(m), maps.Clone(m.steps)
	}

	return fallback, edited, steps
}

// statementInEdits finds statement st in doc through the texts sort
// edits made of the run's sql (each found through its steps): its first
// line and column and its last line, as statementInEditor gives them.
// Off the main thread.
func statementInEdits(doc, sql string, edited []string, steps map[string]app.EditSteps, st app.Statement) (line, col, endLine int, ok bool) {
	for _, t := range edited {
		if t == sql {
			continue
		}

		o, found := app.FindRunOrigin(doc, t)
		if !found {
			continue
		}

		if start, end, in := app.StatementSpan(sql, steps[t], t, st); in {
			l, c := app.ByteDocPos(t, o, start)
			e, _ := app.ByteDocPos(t, o, end)

			return l + 1, c + 1, e + 1, true
		}
	}

	return 0, 0, 0, false
}

// focusLineage selects statement st's box in the lineage: the box that
// starts where st is in the open query (nil: clears it). A statement the
// open query does not hold selects nothing, and the lineage says so.
func (s *Shell) focusLineage(st *app.Statement, sql string, run int) {
	if s.lineage == nil {
		return
	}

	s.lineageGen++
	gen := s.lineageGen

	if st == nil {
		s.lineage.focusLine(lineFocus{}, false)

		return
	}

	s.statementInEditor(*st, sql, run, func(line, col, _ int, ok bool) {
		if gen != s.lineageGen {
			return
		}

		at := lineFocus{line: line, col: col}
		if !ok {
			at = lineFocus{}
		}

		s.lineage.focusLine(at, true)
	})
}

// openWindow opens a Results window of run, or, without one, of a run of
// job ref once it has loaded (the job tree's Open in New Window).
func (s *Shell) openWindow(run *app.Run, ref bq.JobRef) {
	if run != nil {
		s.openResultsWindowFor(run, TabResults)

		return
	}

	s.openJobWindow(s.Runner, ref, s)
}

// openJobWindow opens a Results window of job ref once a run of it (the
// one it returns, for tests),
// made by runner, has loaded: through from when it is still open, else
// through the App's other editor window. The run is released on every
// path (the window keeps its own share), also when every window closed
// meanwhile.
func (a *App) openJobWindow(runner *app.Runner, ref bq.JobRef, from *Shell) *app.Run {
	r := runner.OpenJob(ref)

	go func() {
		<-r.Done()

		objc.Main(func() { // app-wide: the opener may have closed (liveShell)
			defer r.Release()

			if s := a.liveShell(from); s != nil {
				s.openResultsWindowFor(r, TabResults)
			}
		})
	}()

	return r
}

// liveShell is s while it is open, else the App's last open editor
// window (nil: none).
func (a *App) liveShell(s *Shell) *Shell {
	if s != nil && !s.closed {
		return s
	}

	if a == nil {
		return nil
	}

	if a.last != nil && !a.last.closed {
		return a.last
	}

	for _, w := range a.windows {
		if !w.closed {
			return w
		}
	}

	return nil
}

// copyJSON copies job ref's whole jobs.get answer as indented JSON and
// says so in the status bar.
func (s *Shell) copyJSON(ref bq.JobRef) {
	copyJobJSON(s.scripts, ref, func(msg string) {
		if !s.closed {
			s.status(msg)
		}
	}, func(err error) {
		if !s.closed {
			s.fail(copyJobJSONTitle, err)
		}
	})
}

// copyJobJSON reads job ref through store (its job cache) off the main
// thread and copies its JSON; say and fail report the outcome on the main
// thread (they check that their window is still open).
func copyJobJSON(store *app.ScriptStore, ref bq.JobRef, say func(string), fail func(error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), metadataTimeout)
		defer cancel()

		j, err := store.Job(ctx, ref)

		var b []byte
		if err == nil {
			b, err = app.JobJSON(j)
		}

		objc.Main(func() { // app-wide: say and fail check their window
			if err != nil {
				fail(err)

				return
			}

			appkit.CopyToPasteboard(string(b))
			say("Copied " + ref.JobID + " as JSON (" + app.Bytes(int64(len(b))) + ").")
		})
	}()
}

// drop gives up the slot's ownership of its run (never blocks).
func (p *parked) drop() {
	if p.release != nil {
		p.release()
		p.release = nil
	}
}

// restorePanes shows what key's panes showed when it was left, or empty
// panes (with its last recorded run offered). A parked run's ownership is
// the creator's, so showing it (ResultsPane.Show) hands it back to the
// pane.
func (s *Shell) restorePanes(key string) {
	e, ok := s.panes.Take(key)

	if p := e.Run; p != nil {
		if s.restoreFailedAutoPast(p, e.Tab, ok) {
			return
		}

		s.pick.drop(p.run)
		if p.editorRun != nil && p.editorRun.doc == key && p.editorRun.ownsRun(p.run.Snapshot().ID) {
			s.editorRun = p.editorRun
		}
		if p.autoPast != nil && p.autoPast.run == p.run {
			s.autoPast = p.autoPast
		}
		s.dropOtherRun(p.run)
		s.showHeld(p)
		s.pick.followOnScript(p.run)
	} else {
		s.clearPanes()
		s.offerPastRun(true)
	}

	tab := s.defaultTab()
	if ok {
		tab = e.Tab
	}

	s.SelectTab(tab) // falls back to Results when the tab needs a job
}

func (s *Shell) restoreFailedAutoPast(p *parked, savedTab int, hasSaved bool) bool {
	if p.autoPast == nil || p.autoPast.run != p.run {
		return false
	}

	snap := p.run.Snapshot()
	if runGoingState(snap.State) || snap.State == app.RunDone {
		return false
	}

	ap := p.autoPast
	p.drop()
	s.clearPanes()
	s.Results.SetPastRun(ap.note, ap.open)

	if snap.State == app.RunFailed && snap.Err != nil {
		s.notifyError("The last run's results did not load: " + snap.Err.Error())
	}

	tab := s.defaultTab()
	if hasSaved {
		tab = savedTab
	}

	s.SelectTab(tab)

	return true
}

// defaultTab is the bottom tab of panes with no tab of their own (a new
// or reopened query, a first launch, Reset Interface): Lineage while
// nothing is shown in Results and lineage is on, Results otherwise.
func (s *Shell) defaultTab() int {
	if s.lineageOn && s.Results.Current() == nil {
		return TabLineage
	}

	return TabResults
}

// clearPanes empties the result panes (the run is already detached) and
// forgets the saved results, so a relaunch does not show another query's.
func (s *Shell) clearPanes() {
	s.pick.drop(nil)
	s.Results.SetStyleKey("")
	s.resultsFile = shownFile{}
	s.JSON.Update(app.RunSnapshot{})
	s.Chart.Clear()
	s.showJob(nil)
	s.Job.Clear(jobPaneEmpty)
	s.syncControls()
	s.updateUI(func(u *store.UIState) { u.Results = nil })
}

// showRunDetails fills the Plan, Graph and Job tabs for a run shown again
// (the runner sends no further update for a finished run). The job comes
// from the run's last snapshot when it has one, without a request.
func (s *Shell) showRunDetails(snap app.RunSnapshot) {
	s.showJob(snap.JobDetails)

	if runGoingState(snap.State) {
		s.Job.Clear(jobPaneEmpty)

		return
	}

	s.recordResults(snap)

	switch {
	case snap.Job == nil:
		s.Job.Clear(jobPaneNoJob)
	case snap.JobDetails != nil:
		s.Job.ShowJobDetails(snap.JobDetails)
	default:
		s.Job.ShowJob(*snap.Job)
	}
}

func runGoingState(st app.RunState) bool {
	return st == app.RunRunning || st == app.RunFetching
}

// offerPastRun looks up the open document's last recorded run off the main
// thread and offers it in the empty results pane. A draft opened from a
// job (Open Job) offers that job. Nothing is asked of BigQuery until the user clicks, except when
// auto is set (the user opened the query) and the run qualifies
// (app.OpensPastRun): then its results load as the click would load them,
// on the Results tab, and the keyboard focus stays where it is.
func (s *Shell) offerPastRun(auto bool) {
	s.Results.SetPastRun("", nil)

	if d, ok := s.Workspace.Draft(); ok {
		s.Results.SetPastRun("Job "+d.Job.JobID, func() { s.openPastJob(d.Job, "") })

		return
	}

	ws := s.workspace()
	if ws.FileID() == "" {
		return
	}

	gen := s.pastRunGen

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), runsTimeout)
		defer cancel()

		runs, _, err := ws.FileRuns(ctx, "")

		var user string
		if auto && err == nil && len(runs) > 0 {
			user, _ = ws.RunUser(ctx) // unknown: no run opens by itself
		}

		s.main(func() {
			if gen != s.pastRunGen || err != nil || len(runs) == 0 || s.Results.Current() != nil {
				return
			}

			last, ok := app.LatestQueryRun(runs)
			if !ok {
				return
			}

			note, ok := app.PastRunNote(last)
			if !ok {
				return
			}

			ref := bq.JobRef{Project: last.Project, JobID: last.JobID, Location: last.Location}
			open := func() { s.openPastJob(ref, last.FileID) }

			if auto && app.OpensPastRun(last, user, time.Now()) {
				s.autoPast = &autoPast{run: s.openPastJob(ref, last.FileID), note: note, open: open}

				return
			}

			s.Results.SetPastRun(note, open)
		})
	}()
}

// autoPast is a past run whose results a query opened by itself
// (offerPastRun), with the offer they replaced: if they do not load, the
// offer comes back (pastRunEnded).
type autoPast struct {
	run  *app.Run
	note string
	open func()
}

// openPastJob shows a recorded job's results in the panes (Show Results)
// and returns the run reading them.
func (s *Shell) openPastJob(ref bq.JobRef, fileID string) *app.Run {
	run := s.Runner.OpenJob(ref)
	s.showRun(run)
	s.adoptPastRun(run, fileID)
	s.SelectTab(TabResults)

	return run
}

// adoptPastRun ties run, which reads a recorded job of query file fileID
// ("" none), to that file: its column styles and, when it is the open
// query, the editor's marks.
func (s *Shell) adoptPastRun(run *app.Run, fileID string) {
	if fileID == "" {
		return
	}

	s.noteResultsFile(run, fileID) // the query file's column styles
	if fileID == s.Workspace.FileID() {
		s.bindRestoredRun(run)
	}
}

// pastRunEnded follows the run of a past job the open query loaded by
// itself (autoPast) until it ends. When it ends without its results while
// shown (the result table expired, access was denied, the user stopped
// it), the panes empty again with the offer back, a failure says why in
// the status bar, and it reports true: the caller shows nothing of the run.
func (s *Shell) pastRunEnded(r *app.Run, snap app.RunSnapshot, shown bool) bool {
	a := s.autoPast
	if a == nil || a.run != r || runGoingState(snap.State) {
		return false
	}

	s.autoPast = nil

	if snap.State == app.RunDone || !shown {
		return false
	}

	if _, release := s.Results.Detach(); release != nil {
		release()
	}

	s.clearPanes()
	s.Results.SetPastRun(a.note, a.open)

	if snap.State == app.RunFailed && snap.Err != nil {
		s.notifyError("The last run's results did not load: " + snap.Err.Error())
	}

	return true
}

// runningQueries counts the window's runs still going: the shown one and
// the parked ones.
func (s *Shell) runningQueries() int {
	n := app.RunningCount(s.panes.Runs(), parkedRunningQuery)
	if s.Results != nil {
		if r := s.Results.Current(); r != nil && runGoing(r) {
			n++
		}
	}

	if s.pick != nil && s.pick.heldGoing() {
		n++ // a script whose statement shows
	}

	return n
}

// tooManyRunning refuses a run at app.MaxRunningQueries, saying why.
func (s *Shell) tooManyRunning() bool {
	if s.runningQueries() < app.MaxRunningQueries {
		return false
	}

	s.status(strconv.Itoa(app.MaxRunningQueries) + " queries are running in this window, the most it runs at once: stop one first.")

	return true
}

// forgetQueryPanes cancels and drops any active or parked run tracked for the
// given document keys (used when queries or workbooks are moved to the Trash
// so running jobs are never parked and stranded).
func (s *Shell) forgetQueryPanes(keys ...string) {
	for _, key := range keys {
		if key == "" {
			continue
		}

		if s.panesFollowed && s.panesDoc == key {
			s.pick.cancelHeld()

			if r, release := s.Results.Detach(); r != nil {
				r.Cancel()

				if release != nil {
					release()
				}
			}

			s.clearPanes()
			s.panesDoc = ""
		}

		if p, ok := s.panes.Forget(key); ok && p != nil {
			if p.run != nil {
				p.run.Cancel()
			}

			p.drop()
		}
	}
}

// closeParked gives up every parked run (the window closes): each closes
// unless a results window still shares it.
func (s *Shell) closeParked() {
	for _, p := range s.panes.Clear() {
		p.drop()
	}
}

// ParkedRuns returns the runs parked for other queries (smoke checks).
func (s *Shell) ParkedRuns() []*app.Run {
	var out []*app.Run
	for _, p := range s.panes.Runs() {
		out = append(out, p.run)
	}

	return out
}

// DropParkedRuns gives up the parked runs and forgets the tabs, as a
// relaunch would (smoke checks).
func (s *Shell) DropParkedRuns() { s.closeParked() }
