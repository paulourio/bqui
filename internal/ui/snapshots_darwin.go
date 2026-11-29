//go:build darwin

package ui

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

const (
	// snapshotMenuTimeout bounds the submenu's listing on the main thread
	// (metadata only, at most the keep setting's rows), waiting for the
	// database connection included.
	snapshotMenuTimeout = 250 * time.Millisecond
	// snapshotRestoreTimeout bounds loading a snapshot's text, off the
	// main thread.
	snapshotRestoreTimeout = 5 * time.Second
)

// snapshotsItem is the query menu's "Snapshots" submenu: the query's
// earlier versions, newest first, each restoring that version.
func (p *WorkbooksPane) snapshotsItem(q store.Query) appkit.MenuItem {
	fileID := ""
	if p.s.isOpenQuery(q.Path) {
		fileID = p.s.Workspace.FileID()
	} else if id, err := store.QueryID(q.Path); err == nil {
		fileID = id
	}

	var (
		list []store.Snapshot
		err  error
	)

	if fileID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), snapshotMenuTimeout)
		list, err = p.s.Workspace.Snapshots(ctx, fileID)

		cancel()

		if err != nil {
			slog.Default().Warn("listing snapshots failed", "query", q.Path, "err", err)
		}
	}

	entries := app.SnapshotEntries(list, err, time.Now(), p.s.snapshotsEmptyNote())
	items := make([]appkit.MenuItem, 0, len(entries))

	for _, e := range entries {
		it := appkit.MenuItem{Title: e.Title}
		if e.ID != 0 {
			it.Run = func() { p.s.RestoreSnapshot(q, e) }
		}

		items = append(items, it)
	}

	return appkit.MenuItem{Title: "Snapshots", Symbol: "camera", Submenu: &appkit.Menu{Title: "Snapshots", Items: items}}
}

// RestoreSnapshot puts snapshot e of query q in the editor, opening q
// first if another document is shown. The text replaces the editor's as
// one undoable edit, which autosaves like typing; the text is loaded off
// the main thread.
func (s *Shell) RestoreSnapshot(q store.Query, e app.SnapshotEntry) {
	if !s.isOpenQuery(q.Path) {
		s.OpenLibraryQuery(q.Path)
	}

	doc := s.Workspace.DocKey()
	if !s.isOpenQuery(q.Path) || doc == "" || doc != s.Workspace.FileID() {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), snapshotRestoreTimeout)
		text, err := s.Workspace.SnapshotText(ctx, doc, e.ID)

		cancel()

		objc.Main(func() { s.restoreSnapshotText(doc, e, text, err) })
	}()
}

func (s *Shell) restoreSnapshotText(doc string, e app.SnapshotEntry, text string, err error) {
	switch {
	case s.Workspace.DocKey() != doc:
		s.status("Restore stopped: another query was opened.")
	case errors.Is(err, store.ErrSnapshotGone):
		s.status("That snapshot is no longer kept.")
	case err != nil:
		s.status("✕ Could not restore the snapshot: " + err.Error())
	case store.SameSnapshotText(text, s.Workspace.Tab().SQL):
		s.status("The query already has this text.")
	default:
		s.Editor.ReplaceText(doc, text)
		s.status("Restored the snapshot from " + app.SnapshotTime(e.Taken, time.Now()) + ". Edit ▸ Undo brings back the text it replaced.")
	}
}

// snapshotsEmptyNote is the Snapshots submenu's note for a query without
// snapshots, naming the Save command's current shortcut.
func (s *Shell) snapshotsEmptyNote() string {
	key := ""
	if sc, ok := s.keys.keymap.MenuShortcut("bqui.save"); ok {
		key = sc.Symbols()
	}

	return app.SnapshotsEmptyNote(s.Workspace.SnapshotKeepCount(), key)
}

// SnapshotsEmptyNote is the note a query without snapshots shows now
// (smoke checks).
func (s *Shell) SnapshotsEmptyNote() string { return s.snapshotsEmptyNote() }
