//go:build darwin

package ui

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// projectLoader is the app's one project list load: its state, read by
// the billing menus and the health popover, and the handles that end it.
type projectLoader struct {
	state  app.RetryState
	gen    int                // the running load; reports from older ones are dropped
	cancel context.CancelFunc // ends the load (quit, or a newer load)
	stop   context.CancelFunc // ends its retries but lets a running try finish
}

// retryPolicy is how the project list is retried: Options.ProjectRetry,
// its unset (zero or negative) fields taken from app.ProjectListRetry.
func (a *App) retryPolicy() app.RetryPolicy {
	return a.opts.ProjectRetry.WithDefaults(app.ProjectListRetry)
}

// LoadProjects lists the user's projects in the background for the
// billing menus, retrying network faults and transient server errors
// within retryPolicy. One load runs at a time: a new one replaces the
// last and starts again at its first try. A load that ends in failure
// is explained once in the main window's results pane; a project ID can
// always be typed in. The main thread only starts, cancels and applies
// reports; it never waits.
func (a *App) LoadProjects() {
	a.StopProjectList()

	a.projects.gen++
	gen := a.projects.gen
	policy := a.retryPolicy()

	ctx, cancel := context.WithCancel(context.Background())
	stopCtx, stop := context.WithCancel(ctx)
	a.projects.cancel, a.projects.stop = cancel, stop

	a.setProjectLoad(app.RetryState{Try: 1, Tries: max(policy.Tries, 1), Running: true})

	go func() {
		defer cancel()

		var (
			ids  []string
			last app.RetryState
		)

		list := func(ctx context.Context) error {
			var err error
			ids, err = a.projectIDs(ctx)

			return err
		}

		report := func(st app.RetryState) {
			last = st

			if st.Waiting {
				slog.Default().Warn("list projects failed; trying again", "try", st.Try, "of", st.Tries, "err", st.Err)
			}

			a.applyProjectLoad(gen, func() { a.setProjectLoad(st) })
		}

		err := app.Retry(ctx, policy, stopCtx.Done(), list, report)

		ended := ctx.Err() != nil                 // quit, or a newer load
		stopped := !ended && stopCtx.Err() != nil // a project picked by hand

		logProjectLoad(last, err, stopped)

		final := app.RetryState{Try: last.Try, Tries: last.Tries, Err: err}
		if ended {
			final.Err = last.Err
		}

		a.applyProjectLoad(gen, func() {
			if err == nil {
				a.all = ids
			} else if !ended && !stopped {
				if s := a.Main(); s != nil {
					s.Results.ShowProblem(app.Explain(err))
				}
			}

			a.setProjectLoad(final)
		})
	}()
}

// projectIDs lists the user's project IDs, sorted.
func (a *App) projectIDs(ctx context.Context) ([]string, error) {
	ps, err := a.opts.Backend.ListProjects(ctx)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(ps))
	sums := make([]catalog.ProjectSummary, 0, len(ps))

	for _, p := range ps {
		ids = append(ids, p.ID)
		sums = append(sums, catalog.ProjectSummary{ID: p.ID, FriendlyName: p.FriendlyName})
	}

	// The catalog index starts from this list; a list cut at the cap is
	// left for the index to page through itself.
	if a.opts.Live && len(ps) < bq.MaxListedObjects {
		a.stores.PutProjects(sums)
	}

	slices.Sort(ids)

	return ids, nil
}

// applyProjectLoad runs fn on the main thread if load gen is still the
// running one: a replaced load's late reports are dropped.
func (a *App) applyProjectLoad(gen int, fn func()) {
	objc.Main(func() { // app-wide
		if gen == a.projects.gen {
			fn()
		}
	})
}

// logProjectLoad logs how a failed load ended: at the cap (naming it),
// or at a final error.
func logProjectLoad(last app.RetryState, err error, stopped bool) {
	log := slog.Default()

	switch {
	case err == nil:
	case errors.As(err, new(*app.RetriesError)):
		log.Warn("list projects: "+app.GaveUpText(last.Tries), "err", err)
	default:
		log.Warn("list projects failed", "try", last.Try, "of", last.Tries, "stopped", stopped, "err", err)
	}
}

// setProjectLoad records the project list's state and shows it in every
// window's billing menu and health indicator. Main thread only.
func (a *App) setProjectLoad(st app.RetryState) {
	a.projects.state = st

	for _, s := range a.windows {
		s.rebuildBillingMenu()
	}

	a.refreshAllHealth()
}

// StopProjectRetries ends the project list's retries, letting a running
// try finish: once a billing project is picked by hand, the list is no
// longer needed to go on.
func (a *App) StopProjectRetries() {
	if a.projects.stop != nil {
		a.projects.stop()
	}
}

// StopProjectList ends the project list load at once (quit).
func (a *App) StopProjectList() {
	if a.projects.cancel != nil {
		a.projects.cancel()
	}
}

// PickBillingProject is a billing project chosen by hand: it stops the
// project list's retries and switches to the project.
func (a *App) PickBillingProject(project string) {
	a.StopProjectRetries()
	a.SetBillingProject(project)
}
