//go:build darwin

package smoke

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// Snapshot fixtures: A is saved, B runs, C fails to run.
const (
	snapshotTextA = "-- snapshot A\nSELECT order_id FROM orders LIMIT 3"
	snapshotTextB = "-- snapshot B\nSELECT order_id FROM orders LIMIT 5"
	snapshotTextC = "SELEC broken -- snapshot C"
)

type snapshotsResult struct {
	// Before is how many snapshots the query had from earlier phases'
	// runs; Taken and AfterFail count new ones after the save and run, then
	// after the failed run.
	Before, Taken, AfterFail int
	Sources                  []string // the new ones' sources, newest first
	Entries                  []string // the Snapshots submenu's enabled titles
	Notes                    int      // its disabled items
	Restored, Undone         bool     // the Saved entry restored A; undo brought back C
	Other                    bool     // the Run entry, picked while another query is open, opened q with B
	Empty                    []string // a new query's submenu titles
	EmptyRunnable            bool     // ...any of them runnable
	EmptyWant                string   // the note it should show (Save's current key)
	Err                      string
}

// snapshotsFlow saves and runs the open query to take snapshots, checks
// that a failed run takes none, restores them from the query menu (with
// the query open and with another open), and checks a new query's empty
// submenu. It puts the open query's text back at the end.
func snapshotsFlow(s *ui.Shell) snapshotsResult {
	var (
		r    snapshotsResult
		q    store.Query
		ok   bool
		doc  string
		orig string
	)

	onMain(func() {
		q, ok = s.Workspace.CurrentQuery()
		doc, orig = s.Workspace.DocKey(), s.Workspace.Tab().SQL
	})

	if !ok || doc == "" {
		r.Err = "no open library query"

		return r
	}

	defer func() {
		onMain(func() {
			s.OpenLibraryQuery(q.Path)
			s.Editor.ReplaceText(s.Workspace.DocKey(), orig)
		})
		waitMain(loadTimeout, func() bool { return store.SameSnapshotText(s.Workspace.Tab().SQL, orig) })
	}()

	r.Before, _ = snapshotSources(s, doc)

	if !replaceAndWait(s, doc, snapshotTextA) {
		r.Err = "editor text did not become A"

		return r
	}

	onMain(func() { s.SaveQuery() })
	s.Workspace.WaitSnapshots(loadTimeout)

	if !replaceAndWait(s, doc, snapshotTextB) || !editorRun(s) {
		r.Err = "B did not run"

		return r
	}

	n, sources := snapshotSources(s, doc)
	r.Taken = n - r.Before
	r.Sources = sources[:max(0, min(r.Taken, len(sources)))]

	if !replaceAndWait(s, doc, snapshotTextC) || !editorRun(s) {
		r.Err = "C did not run"

		return r
	}

	n, _ = snapshotSources(s, doc)
	r.AfterFail = n - r.Before

	if snapshotsRestoreHere(s, q, &r) {
		snapshotsRestoreOther(s, q, &r)
	}

	return r
}

// snapshotsRestoreHere reads q's Snapshots submenu and restores its Saved
// entry with q open, then undoes that. It reports whether the submenu had
// the entries expected: the two new ones first, then the earlier ones.
func snapshotsRestoreHere(s *ui.Shell, q store.Query, r *snapshotsResult) bool {
	var entries []appkit.MenuItem

	onMain(func() { entries = snapshotsSubmenu(s, q.Path) })

	for _, e := range entries {
		if e.Run != nil {
			r.Entries = append(r.Entries, e.Title)
		} else {
			r.Notes++
		}
	}

	if len(entries) != r.Before+2 || r.Notes != 0 {
		r.Err = "unexpected Snapshots submenu"

		return false
	}

	// The Saved entry (second) restores A in place, as one undoable edit.
	onMain(entries[1].Run)
	r.Restored = waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == snapshotTextA })

	onMain(func() { s.Editor.Edit("undo") })
	r.Undone = waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == snapshotTextC })

	return true
}

// snapshotsRestoreOther opens a new query, which has no snapshots, and
// picks q's Run entry from there: q reopens with B.
func snapshotsRestoreOther(s *ui.Shell, q store.Query, r *snapshotsResult) {
	fresh, err := s.Workspace.Library().CreateQuery(q.Workbook, "SELECT 'fresh'")
	if err != nil {
		r.Err = err.Error()

		return
	}

	defer func() {
		_ = os.Remove(fresh.Path)

		onMain(s.Workbooks.Reload)
	}()

	onMain(func() {
		s.OpenLibraryQuery(fresh.Path)
		r.EmptyWant = s.SnapshotsEmptyNote()

		for _, e := range snapshotsSubmenu(s, fresh.Path) {
			r.Empty = append(r.Empty, e.Title)
			r.EmptyRunnable = r.EmptyRunnable || e.Run != nil
		}

		for _, e := range snapshotsSubmenu(s, q.Path) {
			if strings.Contains(e.Title, " · Run · ") && e.Run != nil {
				e.Run()

				break
			}
		}
	})

	r.Other = waitMain(loadTimeout, func() bool {
		cur, open := s.Workspace.CurrentQuery()

		return open && cur.Path == q.Path && s.Workspace.Tab().SQL == snapshotTextB
	})
}

// replaceAndWait replaces document doc's text and waits until the
// workspace has it.
func replaceAndWait(s *ui.Shell, doc, text string) bool {
	onMain(func() { s.Editor.ReplaceText(doc, text) })

	return waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == text })
}

// editorRun runs the editor's text as Run does and waits until the run
// ended and its snapshot, if any, was written.
func editorRun(s *ui.Shell) bool {
	var before *app.Run

	onMain(func() {
		before = s.Results.Current()
		s.Editor.RequestRun(false)
	})

	var run *app.Run
	if !waitMain(loadTimeout, func() bool { run = s.Results.Current(); return run != nil && run != before }) {
		return false
	}

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
		return false
	}

	// The run's end reaches recordFinished on the main thread.
	if !waitMain(loadTimeout, func() bool { return s.Workspace.PendingRunNotes() == 0 }) {
		return false
	}

	return s.Workspace.WaitSnapshots(loadTimeout)
}

func snapshotSources(s *ui.Shell, doc string) (int, []string) {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()

	list, err := s.Workspace.Snapshots(ctx, doc)
	if err != nil {
		return -1, nil
	}

	out := make([]string, 0, len(list))
	for _, sn := range list {
		out = append(out, sn.Source)
	}

	return len(list), out
}

// snapshotsSubmenu is the items of path's "Snapshots" submenu (main thread).
func snapshotsSubmenu(s *ui.Shell, path string) []appkit.MenuItem {
	for _, it := range s.Workbooks.QueryMenu(path) {
		if it.Title == "Snapshots" && it.Submenu != nil {
			return it.Submenu.Items
		}
	}

	return nil
}

func snapshotsChecks(rep *Report, r snapshotsResult) {
	rep.check("snapshots-taken", r.Taken == 2 && strings.Join(r.Sources, ",") == "run,save" && r.AfterFail == 2,
		"%d new snapshots after a save and a run (%v), %d after a failed run, want 2, 2 (%d before) %s",
		r.Taken, r.Sources, r.AfterFail, r.Before, r.Err)
	rep.check("snapshots-menu", len(r.Entries) == r.Before+2 && r.Notes == 0 &&
		strings.Contains(r.Entries[0], " · Run · -- snapshot B (2 lines)") && strings.Contains(r.Entries[1], " · Saved · -- snapshot A"),
		"enabled entries %q, %d notes %s", r.Entries, r.Notes, r.Err)
	rep.check("snapshots-restore-undo", r.Restored && r.Undone,
		"restored A %v, undo brought back C %v %s", r.Restored, r.Undone, r.Err)
	rep.check("snapshots-restore-other", r.Other, "the Run entry opened the query with B: %v %s", r.Other, r.Err)
	rep.check("snapshots-empty", len(r.Empty) == 1 && r.Empty[0] == r.EmptyWant && !r.EmptyRunnable,
		"new query's submenu %q (runnable %v), want %q %s", r.Empty, r.EmptyRunnable, r.EmptyWant, r.Err)
}
