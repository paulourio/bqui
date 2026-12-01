package ui

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
)

// refreshTimeout bounds a metadata refresh request. bqpls answers without
// waiting for BigQuery, so only a stuck server reaches it.
const refreshTimeout = 10 * time.Second

// RefreshMetadata makes the editor's language server refetch one table's
// metadata, so hover, completion and diagnostics see a changed schema
// before its cache expires. It reports the outcome in the status bar
// (a failure in the results banner).
func (s *Shell) RefreshMetadata(info app.ObjectInfo) {
	ref := info.ObjectRef().String()
	s.forgetMetadata(info.FullID())

	call := func(w *Shell) func(context.Context) (catalog.RefreshStats, error) {
		return func(ctx context.Context) (catalog.RefreshStats, error) { return w.Editor.Bridge.RefreshTable(ctx, ref) }
	}

	s.refreshMetadata("Refreshing metadata of "+ref+"…", call(s))
	s.refreshOthers(call)
}

// RefreshAllMetadata marks every table the language server has cached for a
// refetch on its next lookup.
func (s *Shell) RefreshAllMetadata() {
	s.forgetMetadata("")
	s.refreshMetadata("Refreshing all table metadata…", s.Editor.Bridge.RefreshCatalog)
	s.refreshOthers(func(w *Shell) func(context.Context) (catalog.RefreshStats, error) {
		return w.Editor.Bridge.RefreshCatalog
	})
}

// refreshOthers runs the same refresh in every other window's bqls, so no
// window keeps the stale metadata in memory. s reports the outcome; the
// others only log a failure. One goroutine per window, each bounded by
// refreshTimeout.
func (s *Shell) refreshOthers(call func(w *Shell) func(context.Context) (catalog.RefreshStats, error)) {
	for _, w := range s.windows {
		if w == s {
			continue
		}

		fn := call(w)

		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
			defer cancel()

			if _, err := fn(ctx); err != nil {
				slog.Default().Warn("metadata refresh in another window", "err", err)
			}

			w.main(func() { w.refresh.done++ })
		}()
	}
}

// refreshState records the outcome of the last metadata refresh. Main
// thread only.
type refreshState struct {
	done uint64 // refreshes finished
	last string // the last one's status message
}

// LastRefresh reports how many metadata refreshes finished and the status
// message of the last one (smoke checks: the status bar itself may be
// overwritten by later updates).
func (s *Shell) LastRefresh() (done uint64, msg string) { return s.refresh.done, s.refresh.last }

// refreshMetadata runs call on a worker goroutine, so the main thread never
// waits on the language server, and reports back on the main thread.
func (s *Shell) refreshMetadata(start string, call func(context.Context) (catalog.RefreshStats, error)) {
	s.progress(start)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
		defer cancel()

		st, err := call(ctx)

		s.main(func() {
			s.refresh.done++
			s.refresh.last = refreshMessage(st, err)

			if err != nil {
				pr := app.Explain(err)
				s.problem(app.Problem{Title: "Could not refresh metadata", Detail: pr.Detail, Hint: pr.Hint})
			} else {
				s.status(s.refresh.last)
			}
		})
	}()
}

// refreshMessage describes a refresh outcome for the status bar.
func refreshMessage(st catalog.RefreshStats, err error) string {
	if err != nil {
		return "Could not refresh metadata: " + app.Explain(err).Detail
	}

	if st.Queued == 0 && st.Stale == 0 && st.Evicted == 0 {
		return "Metadata refreshed: nothing was cached yet."
	}

	return fmt.Sprintf("Metadata refreshed: %d fetched again, %d marked stale, %d reloaded from disk.", st.Queued, st.Stale, st.Evicted)
}
