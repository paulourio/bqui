//go:build darwin

package ui

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// The quit question for windows still running queries or exports, asked
// once for ⌘Q and for closing the last window (which quits).
const (
	stopQuitTitle  = "Stop the running queries and quit?"
	stopQuitInfo   = "The running queries and exports stop, and BigQuery is asked to cancel their jobs. Query texts are saved."
	stopQuitButton = "Stop and Quit"
)

// quitStopsWait bounds how long a quit waits for BigQuery to have every
// stop (app.StopTracker): a request left running to learn its job
// (bq's abandonedQueryWait, 15 s) and the job's cancel after it. A
// variable for tests.
var quitStopsWait = 20 * time.Second

// quitStops is the App's state for a quit that stops running work.
// Main thread.
type quitStops struct {
	// asked: the last window's close asked the question and the answer
	// was Stop and Quit, so the quit it starts does not ask again. A
	// vetoed quit (CanTerminate) forgets it.
	asked bool
	// replies are the answers owed to the quit under way: the request
	// that started it and any request that came while it ran (an
	// applicationShouldTerminate: re-entered during its questions). None
	// when no quit is under way.
	replies []func(quit bool)
	// waiting: the quit waits for BigQuery to have every cancel; another
	// request then quits at once.
	waiting bool
}

// enter records reply for the quit under way and reports whether it
// starts one (false: a quit was already under way).
func (q *quitStops) enter(reply func(quit bool)) bool {
	q.replies = append(q.replies, reply)

	return len(q.replies) == 1
}

// answer gives every pending request the quit's outcome, once.
func (q *quitStops) answer(quit bool) {
	replies := q.replies
	q.replies, q.waiting, q.asked = nil, false, false

	for _, reply := range replies {
		reply(quit)
	}
}

// stops is the tracker every runner of the app shares (Options.Stops).
func (a *App) stops() *app.StopTracker {
	if a.opts.Stops != nil {
		return a.opts.Stops
	}

	return app.ProcessStops()
}

// CanTerminate answers the quit request before PrepareQuit (CanQuit);
// a veto forgets the last window's Stop and Quit, so a later quit asks
// again.
func (a *App) CanTerminate() bool {
	if a.canQuit() {
		return true
	}

	a.quitStops.asked = false

	return false
}

// canQuit is CanQuit, replaced by tests.
func (a *App) canQuit() bool {
	if a.quitVeto != nil {
		return !a.quitVeto()
	}

	return a.CanQuit()
}

// askStopQuit asks whether to stop the running work and quit. A
// deterministic run without a test's answer stops, as it keeps nothing.
func (s *Shell) askStopQuit() bool {
	if s.confirm == nil && s.opts.Deterministic {
		return true
	}

	return s.ask(stopQuitTitle, stopQuitInfo, stopQuitButton, "Cancel") == appkit.AlertFirst
}

// busyElsewhere reports a run going in an inspector window, which has its
// own runner (a preview or a partitions listing).
func (a *App) busyElsewhere() bool {
	for _, w := range a.inspectors {
		if !w.closed && w.runner != nil && w.runner.Busy() {
			return true
		}
	}

	return false
}

// confirmStopQuit asks, when a window still runs a query or an export
// and the last window's close has not asked already, whether to stop
// them and quit; the busy window comes to the front first. It reports
// false for Cancel.
func (a *App) confirmStopQuit() bool {
	if a.quitStops.asked {
		return true
	}

	var ask *Shell

	for _, s := range a.Windows() {
		if s.closed {
			continue
		}

		if ask == nil {
			ask = s
		}

		if s.busy() {
			ask = s

			break
		}
	}

	if ask == nil || !ask.busy() && !a.busyElsewhere() {
		return true
	}

	objc.Msg(ask.Window, "makeKeyAndOrderFront:", objc.Nil)

	return ask.askStopQuit()
}

// stopAll refuses new runs on every runner sharing the app's tracker and
// stops the runs and exports still going, so their jobs' cancels reach
// the tracker before the quit waits for it.
func (a *App) stopAll() {
	for _, s := range a.Windows() {
		if !s.closed && s.exportCancel != nil {
			s.exportSeq++
			s.exportCancel()
			s.exportCancel = nil
		}
	}

	a.stops().BeginQuit()
}

// finishStopsThen stops every window's work, then answers the quit true
// once BigQuery has every stop, or quitStopsWait has passed. The wait
// runs off the main thread; meanwhile the windows say what they wait for,
// a run started then fails at once (app.ErrQuitting), and a second quit
// request quits at once (PrepareQuit).
func (a *App) finishStopsThen() {
	a.stopAll()

	stops := a.stops()
	if stops.Pending() == 0 {
		a.quitNow()

		return
	}

	a.quitStops.waiting = true
	a.showStopsPending(stops.Pending())

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), quitStopsWait)
		defer cancel()

		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()

		waited := make(chan error, 1)
		go func() { waited <- stops.Wait(ctx) }()

		for {
			select {
			case err := <-waited:
				objc.Main(func() { // app-wide: the quit
					if err != nil {
						slog.Default().Warn("quitting before BigQuery had every cancel; these jobs may still run",
							"jobs", stops.Jobs(), "pending", stops.Pending())
					}

					a.quitNow()
				})

				return
			case <-tick.C:
				n := stops.Pending()
				objc.Main(func() { a.showStopsPending(n) }) // app-wide: every window
			}
		}
	}()
}

// quitNow stops whatever still runs (a run the quit refused ends at once)
// and answers the quit under way true.
func (a *App) quitNow() {
	if len(a.quitStops.replies) == 0 {
		return
	}

	a.stopAll()
	a.quitStops.answer(true)
}

// showStopsPending says in every window's status bar how many queries
// the quit waits on.
func (a *App) showStopsPending(n int) {
	if !a.quitStops.waiting || n == 0 {
		return
	}

	msg := fmt.Sprintf("Cancelling %d queries in BigQuery…", n)
	if n == 1 {
		msg = "Cancelling 1 query in BigQuery…"
	}

	for _, s := range a.Windows() {
		if !s.closed {
			s.status(msg)
		}
	}
}
