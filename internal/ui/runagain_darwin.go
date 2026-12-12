//go:build darwin

package ui

import (
	"context"
	"errors"
	"fmt"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// Run Again runs a job's SQL from the query it belongs to (see
// app.SameRunSQL): the open query when its text matches, else the first
// library query that matches (opened), else a new workbook named after
// the job. The run then goes through the editor's Run, with its guard, run
// mark and attribution to the open query file.

const (
	runAgainTitle = "Run Again"
	// runAgainSearchTimeout bounds the library search.
	runAgainSearchTimeout = 10 * time.Second
	// runAgainFlushWait is how long Run Again waits for the editor to send
	// its pending text before comparing with the text it has (seconds).
	runAgainFlushWait = 0.5
)

var (
	errJobLoading = errors.New("the job is still loading")
	errJobFailed  = errors.New("the job did not load")
)

// runAgainState keeps one Run Again active: a new one supersedes the
// previous (gen) and cancels its library search.
type runAgainState struct {
	gen    int
	cancel context.CancelFunc
}

// RunJobAgain runs a job's SQL again (see above). Like Run it is ignored
// while a query runs.
func (s *Shell) RunJobAgain(ref bq.JobRef, sql string) {
	if s.runBlocked() {
		return
	}

	sql, err := app.CheckRunSQL(sql)
	if err != nil {
		s.fail(runAgainTitle, err)

		return
	}

	s.stopRunAgain()
	gen, doc := s.runAgain.gen, s.Workspace.DocKey()

	// Compare with the editor's latest text: flush its pending edits, or
	// go on with what the workspace has if the page does not answer.
	done := false
	proceed := func() {
		if done || gen != s.runAgain.gen {
			return
		}

		done = true
		s.placeRunAgain(gen, doc, ref, sql)
	}

	s.Editor.Flush(proceed)
	appkit.After(runAgainFlushWait, proceed) // the guard: Close bumps runAgain.gen
}

// stopRunAgain supersedes the active Run Again: its flush wait and
// library search see a new gen and do nothing (main thread).
func (s *Shell) stopRunAgain() {
	s.runAgain.gen++

	if s.runAgain.cancel != nil {
		s.runAgain.cancel()
		s.runAgain.cancel = nil
	}
}

// placeRunAgain runs sql in the open query if it matches, else searches the
// library off the main thread. doc is the document open when Run Again
// was pressed: if the user opens another one before the search returns,
// Run Again stops rather than switch away from it.
func (s *Shell) placeRunAgain(gen int, doc string, ref bq.JobRef, sql string) {
	if s.runAgainMoved(doc) || s.runBlocked() {
		return
	}

	if s.Workspace.OpenMatches(sql) {
		s.runOpenQuery()

		return
	}

	if s.Workspace.Library() == nil {
		s.SelectTab(TabResults)
		s.RunSQL(sql)

		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), runAgainSearchTimeout)
	s.runAgain.cancel = cancel
	s.status("Looking for the query of job " + ref.JobID + "…")

	ws := s.workspace()

	go func() {
		res, err := ws.FindQueryWithSQL(ctx, sql, store.DefaultFindLimits)

		s.main(func() {
			cancel()

			if gen != s.runAgain.gen {
				return
			}

			s.runAgain.cancel = nil

			if !s.runAgainMoved(doc) {
				s.runFoundAgain(ref, sql, res, err)
			}
		})
	}()
}

// runFoundAgain opens the query the search found, or creates one, and runs
// it.
func (s *Shell) runFoundAgain(ref bq.JobRef, sql string, res store.FindResult, err error) {
	if err != nil {
		s.fail(runAgainTitle, err)

		return
	}

	if s.runBlocked() {
		return
	}

	s.leaveFile(func() { s.runFound(ref, sql, res) })
}

// runFound is runFoundAgain once the open document may go.
func (s *Shell) runFound(ref bq.JobRef, sql string, res store.FindResult) {
	cut := ""
	if res.Truncated {
		cut = " (searched the first " + res.Limit + " of the library)"
	}

	// The search skips the open query; should it still name it, its text
	// (which may be edited) is not the job's SQL: make a new query.
	if res.Found && s.isOpenQuery(res.Query.Path) && !s.Workspace.OpenMatches(sql) {
		res.Found = false
	}

	if res.Found {
		s.OpenLibraryQuery(res.Query.Path)

		if !s.isOpenQuery(res.Query.Path) {
			return // the switch failed and said why
		}

		s.status(fmt.Sprintf("Opened %s / %s to run job %s again.%s", res.Query.Workbook, res.Query.Name, ref.JobID, cut))
		s.runOpenQuery()

		return
	}

	q, err := s.Workspace.NewRunQuery(ref.JobID, sql, time.Now())
	if err != nil {
		s.Workbooks.rebuild()
		s.fail(runAgainTitle, err)

		return
	}

	s.showDocument()
	s.updateTitle()
	s.SelectSidebar(SidebarWorkbooks)
	s.Workbooks.rebuild()
	s.libraryEdited(nil)
	s.Runs.Reload()
	s.status(fmt.Sprintf("Created %s / %s for job %s.%s", q.Workbook, q.Name, ref.JobID, cut))
	s.runOpenQuery()
}

// runAgainMoved reports, and says, that another document was opened since
// Run Again was pressed with doc open.
func (s *Shell) runAgainMoved(doc string) bool {
	if s.Workspace.DocKey() == doc {
		return false
	}

	s.status(runAgainTitle + " stopped: another query was opened.")

	return true
}

// runOpenQuery runs the open query's whole text as Run does.
func (s *Shell) runOpenQuery() {
	s.SelectTab(TabResults)
	s.Editor.RunWhole(s.Workspace.DocKey())
}

// jobAgain is the job the inspector shows, for Run Again and Open Job.
type jobAgain struct {
	ref  bq.JobRef
	sql  string
	data *bigquery.Job // the loaded job, reused when opening a copy window
	err  error         // why it cannot run again (nil: it can)
	gen  uint64        // the inspector's gen when it showed the job (ShowsJob)
}

// showJobActions shows Run Again for a job still loading.
func (p *InspectorPane) showJobActions(ref bq.JobRef) {
	p.job = &jobAgain{ref: ref, err: errJobLoading, gen: p.gen}
	p.layoutActions(false, false)
	p.syncRunAgain()
}

// jobLoaded records the loaded job's SQL (or why there is none).
func (p *InspectorPane) jobLoaded(j *bigquery.Job, err error) {
	if p.job == nil {
		return
	}

	if err != nil {
		p.job.err = errJobFailed
	} else {
		p.job.data = j
		p.job.sql, p.job.err = app.JobRunSQL(j)
	}

	p.syncRunAgain()
}

// loadedJob returns the shown job's BigQuery record when already loaded.
func (p *InspectorPane) loadedJob() *bigquery.Job {
	if p.job == nil || p.job.gen != p.gen {
		return nil
	}

	return p.job.data
}

// jobActionStatus reports whether Run Again and Open Job are enabled for
// the shown job (targeting sh) and their tooltips.
func (p *InspectorPane) jobActionStatus(sh *Shell) (runOK bool, runTip string, openOK bool, openTip string) {
	if p.job == nil {
		return false, runAgainTitle, false, openJobTitle
	}

	openTip = openJobTitle
	if p.job.err != nil {
		openTip += ": " + p.job.err.Error()
	} else if sh == nil {
		openTip += ": no editor window"
	}

	openOK = p.job.err == nil && sh != nil

	why := p.job.err
	if why == nil && sh == nil {
		why = errors.New("no editor window")
	}

	if why == nil && !sh.controls.Run {
		why = errors.New("a query is running")
	}

	runTip = runAgainTitle
	if why != nil {
		runTip += ": " + why.Error()
	}

	return why == nil, runTip, openOK, openTip
}

// syncRunAgain enables Run Again when the job has SQL to run and no query
// is running, and Open Job when it has SQL; the tooltips say why they are
// disabled.
func (p *InspectorPane) syncRunAgain() {
	if p.job == nil || p.s == nil || p.host.detached {
		return
	}

	runOK, runTip, openOK, openTip := p.jobActionStatus(p.s)
	objc.Msg(p.openJobBtn, "setToolTip:", objc.String(openTip))
	appkit.SetIconEnabled(p.openJobBtn, openOK)
	objc.Msg(p.runAgainBtn, "setToolTip:", objc.String(runTip))
	appkit.SetIconEnabled(p.runAgainBtn, runOK)
}

// RunAgain runs the shown job's SQL again (the Run Again button or menu).
func (p *InspectorPane) RunAgain() {
	sh := p.editorShell()
	if sh == nil || p.job == nil || p.job.err != nil {
		return
	}

	sh.RunJobAgain(p.job.ref, p.job.sql)
}

// RunAgainButton returns the Run Again button (smoke checks).
func (p *InspectorPane) RunAgainButton() objc.ID { return p.runAgainBtn }

// OpenJob opens the shown job as a draft (the Open Job button or menu).
func (p *InspectorPane) OpenJob() {
	sh := p.editorShell()
	if sh == nil || p.job == nil || p.job.err != nil {
		return
	}

	sh.OpenJob(p.job.ref, p.job.sql)
}

// OpenJobButton returns the Open Job button (smoke checks).
func (p *InspectorPane) OpenJobButton() objc.ID { return p.openJobBtn }
