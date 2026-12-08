//go:build darwin

package ui

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// Copies run one at a time per app, newest first (main-thread state).
// There is one pasteboard, so a copy that a newer one replaced is
// cancelled, and its result, if it still arrives, is dropped.
var (
	copySeq    uint64             // numbers copies; only copySeq's lands
	copyCancel context.CancelFunc // cancels the running copy (nil: none)
	copyLimits results.CopyLimits // SetCopyLimits; zero: app.MaxCopyBytes, app.MaxCopyLines
)

// buildCopy builds a copy off the main thread (tests wrap it).
var buildCopy = app.BuildCopy

// copyingAfter is how long a copy runs before the status says so.
const copyingAfter = 250 * time.Millisecond

// SetCopyLimits lowers the copy caps of later copies (smoke checks); the
// zero value restores app.MaxCopyBytes and app.MaxCopyLines.
func SetCopyLimits(l results.CopyLimits) { copyLimits = l }

// copyJob is one copy: req, built under a hold on run (nil for a row
// already in hand). cleanup runs on the copy's goroutine once the build
// ends, landed or not (closing a selection); done runs on the main
// thread after the copy lands, with what it copied.
type copyJob struct {
	run         *app.Run
	req         app.CopyRequest
	cleanup     func()
	done        func(app.CopyResult)
	NotifyError func(string)
}

// startCopy runs job: on the main thread it cancels the previous copy and
// holds the run, then builds the text and its pasteboard data in a
// goroutine, and back through post puts it on the pasteboard and passes
// the message to notify (or job.NotifyError when a copy is refused). A
// copy that is still running after 250 ms shows "Copying…" until it
// ends. Main thread only.
func startCopy(post func(func()), notify func(string), job copyJob) {
	if notify == nil {
		notify = func(string) {}
	}

	notifyErr := job.NotifyError
	if notifyErr == nil {
		notifyErr = notify
	}

	copySeq++

	if copyCancel != nil {
		copyCancel()
		copyCancel = nil
	}

	release := func() {}

	if job.run != nil {
		rel, err := job.run.Hold()
		if err != nil {
			job.clean()
			notifyErr(holdRefusal(err))

			return
		}

		release = rel
	}

	ctx, cancel := context.WithCancel(context.Background())
	copyCancel = cancel
	c := &runningCopy{seq: copySeq, job: job, post: post, notify: notify, notifyError: notifyErr, cancel: cancel}
	c.timer = time.AfterFunc(copyingAfter, func() { post(c.showCopying) })

	req := job.req
	if req.Limits == (results.CopyLimits{}) {
		req.Limits = copyLimits
	}

	go c.build(ctx, req, release)
}

// clean runs the job's cleanup, if any.
func (j copyJob) clean() {
	if j.cleanup != nil {
		j.cleanup()
	}
}

// runningCopy is a copy that startCopy started.
type runningCopy struct {
	seq         uint64
	job         copyJob
	post        func(func())
	notify      func(string)
	notifyError func(string)
	cancel      context.CancelFunc
	timer       *time.Timer
	showing     bool // "Copying…" is shown (main thread)
}

func (c *runningCopy) reportError(msg string) {
	if c.notifyError != nil {
		c.notifyError(msg)

		return
	}

	c.notify(msg)
}

// showCopying says the copy is still running (main thread).
func (c *runningCopy) showCopying() {
	if c.seq == copySeq && copyCancel != nil {
		c.showing = true
		c.notify("Copying…")
	}
}

// build builds the copy and its pasteboard data (copy goroutine), then
// lands it through post. A window's post skips its functions once the
// window has closed, so a second step, queued behind the landing on the
// same FIFO main queue, abandons a copy that did not land.
func (c *runningCopy) build(ctx context.Context, req app.CopyRequest, release func()) {
	res := buildCopy(ctx, req)

	release()
	c.job.clean()

	var paste appkit.PasteText
	if res.Text != "" && ctx.Err() == nil {
		paste = appkit.NewPasteText(res.Text)
	}

	var landed atomic.Bool

	c.post(func() {
		landed.Store(true)
		c.land(res, paste)
	})
	objc.Main(func() { // app-wide: the copy state outlives the window
		if !landed.Load() {
			c.abandon(paste)
		}
	})
}

// abandon ends a copy whose landing was skipped because its window closed
// first: the data is released, not copied, and the app no longer counts
// the copy as running (main thread).
func (c *runningCopy) abandon(paste appkit.PasteText) {
	c.timer.Stop()
	c.cancel()
	paste.Drop()

	if c.seq == copySeq {
		copyCancel = nil
	}
}

// land puts the copy on the pasteboard unless a newer copy started
// (main thread).
func (c *runningCopy) land(res app.CopyResult, paste appkit.PasteText) {
	c.timer.Stop()
	c.cancel()

	if c.seq != copySeq {
		paste.Drop()

		return
	}

	copyCancel = nil
	paste.Copy()

	switch {
	case res.Msg != "" && res.Text == "":
		c.reportError(res.Msg)
	case res.Msg != "":
		c.notify(res.Msg)
	case c.showing:
		c.notify("Copied.")
	}

	if c.job.done != nil {
		c.job.done(res)
	}
}

// holdRefusal says why a copy could not read its results.
func holdRefusal(err error) string {
	if errors.Is(err, app.ErrResultsClosed) {
		return "Nothing copied: the results were discarded; run the query again."
	}

	return "Nothing copied: " + err.Error()
}

// copyBusy reports whether a copy is running (main thread).
func copyBusy() bool { return copyCancel != nil }

// copyRowLater copies a row already in hand in form, laid out at cols
// columns when indented: built off the main thread, then put on the
// pasteboard, or the reason it was refused passed to notifyError (nil:
// notify). Main thread only.
func copyRowLater(post func(func()), notify, notifyError func(string), form app.RowCopy, fields []results.Field, row []any, cols int) {
	startCopy(post, notify, copyJob{
		NotifyError: notifyError,
		req:         app.CopyRequest{Kind: form, Fields: fields, Row: row, Cols: cols},
	})
}

// notify shows an app message in the status bar (no-op without a window,
// as for panes built on their own in tests).
func (s *Shell) notify(msg string) {
	if s != nil {
		s.status(msg)
	}
}
