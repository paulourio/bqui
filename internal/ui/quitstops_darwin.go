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
type quitStops struct {
	// asked: the last window's close asked the question and the answer
	// was Stop and Quit, so the quit it starts does not ask again.
	asked bool
	// reply is the pending quit's answer while it waits for the stops
	// (nil otherwise); a second quit request answers it at once.
	reply func(quit bool)
}

// askStopQuit asks whether to stop the running work and quit. A
// deterministic run without a test's answer stops, as it keeps nothing.
func (s *Shell) askStopQuit() bool {
	if s.confirm == nil && s.opts.Deterministic {
		return true
	}

	return s.ask(stopQuitTitle, stopQuitInfo, stopQuitButton, "Cancel") == appkit.AlertFirst
}

// confirmStopQuit asks, when a window still runs a query or an export
// and the last window's close has not asked already, whether to stop
// them and quit; the busy window comes to the front first. It reports
// false for Cancel.
func (a *App) confirmStopQuit() bool {
	if a.quitStops.asked {
		a.quitStops.asked = false

		return true
	}

	for _, s := range a.Windows() {
		if s.closed || !s.busy() {
			continue
		}

		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)

		return s.askStopQuit()
	}

	return true
}

// stopAll stops every window's runs and export, so their jobs' cancels
// reach the stop tracker before the quit waits for it.
func (a *App) stopAll() {
	for _, s := range a.Windows() {
		if s.closed {
			continue
		}

		if s.exportCancel != nil {
			s.exportSeq++
			s.exportCancel()
			s.exportCancel = nil
		}

		s.Runner.StopAll()
	}
}

// finishStopsThen stops every window's work, then answers reply true once
// BigQuery has every stop, or quitStopsWait has passed. The wait runs off
// the main thread; meanwhile the windows say what they wait for, and a
// second quit request quits at once (PrepareQuit).
func (a *App) finishStopsThen(reply func(quit bool)) {
	a.stopAll()

	stops := app.ProcessStops()
	if stops.Pending() == 0 {
		reply(true)

		return
	}

	a.quitStops.reply = reply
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

// quitNow answers the pending quit true, once.
func (a *App) quitNow() {
	if reply := a.quitStops.reply; reply != nil {
		a.quitStops.reply = nil
		reply(true)
	}
}

// showStopsPending says in every window's status bar how many queries
// the quit waits on.
func (a *App) showStopsPending(n int) {
	if a.quitStops.reply == nil || n == 0 {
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
