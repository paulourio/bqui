package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

const (
	// maxPendingSnapshots bounds the snapshot writes queued or in flight;
	// past it a new snapshot is skipped.
	maxPendingSnapshots = 4
	// maxRunNotes bounds the texts kept for runs still going.
	maxRunNotes = 8
)

// ErrSnapshotBacklog is returned when a snapshot is skipped because earlier
// snapshot writes are still pending.
var ErrSnapshotBacklog = fmt.Errorf("app: snapshot skipped: %d writes pending", maxPendingSnapshots)

// SnapshotKeep reads [ui.snapshots] keep from the user file's [ui] table:
// how many snapshots each query keeps (0 to store.MaxSnapshotKeep, 0 takes
// none). A missing key gives store.DefaultSnapshotKeep; an invalid value
// keeps it and returns a warning, as does an unknown key.
func SnapshotKeep(ui map[string]any) (keep int, warnings []string) {
	table, _ := ui["snapshots"].(map[string]any)
	keep = store.DefaultSnapshotKeep

	if raw, ok := table["keep"]; ok {
		n, err := intRange(0, store.MaxSnapshotKeep)(raw)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("[ui.snapshots] keep: %v", err))
		} else {
			keep, _ = n.(int)
		}
	}

	for _, k := range slices.Sorted(maps.Keys(table)) {
		if k != "keep" {
			warnings = append(warnings, fmt.Sprintf("[ui.snapshots] %s: unknown option", k))
		}
	}

	return keep, warnings
}

// runNote is the document text an editor run started from.
type runNote struct {
	fileID, text string
}

// NoteRunText remembers the text an editor run started from (doc is
// DocKey() when it started), so a successful run can keep it as a
// snapshot. It is ignored unless doc is the open library query's file ID:
// job documents and unlinked buffers take no snapshots.
func (w *Workspace) NoteRunText(runID int, doc, text string) {
	if w.snaps == nil {
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if doc == "" || w.jobDoc != nil || doc != w.fileID {
		return
	}

	if _, ok := w.libraryQuery(w.tab.File); !ok {
		return
	}

	if w.runNotes == nil {
		w.runNotes = map[int]runNote{}
	}

	if _, ok := w.runNotes[runID]; !ok && len(w.runNotes) >= maxRunNotes {
		oldest := slices.Min(slices.Collect(maps.Keys(w.runNotes)))
		delete(w.runNotes, oldest)
		w.opts.Logger.Warn("snapshot note dropped", "run", oldest, "limit", maxRunNotes)
	}

	w.runNotes[runID] = runNote{fileID: doc, text: text}
}

// PendingRunNotes is how many run notes are kept (tests).
func (w *Workspace) PendingRunNotes() int {
	w.mu.Lock()
	defer w.mu.Unlock()

	return len(w.runNotes)
}

// SnapshotRun is called once for every finished run. It forgets the run's
// note and, when the run succeeded, queues the noted text as a "run"
// snapshot. Runs without a note (the tree's Run, reruns, previews) take
// none.
func (w *Workspace) SnapshotRun(snap RunSnapshot) {
	w.mu.Lock()
	note, ok := w.runNotes[snap.ID]
	delete(w.runNotes, snap.ID)
	w.mu.Unlock()

	if !ok || snap.Kind != RunKindQuery || snap.State != RunDone || snap.Err != nil {
		return
	}

	if err := w.snaps.enqueue(note.fileID, store.SnapshotRun, note.text); err != nil {
		w.opts.Logger.Warn("snapshot not kept", "file", note.fileID, "err", err)
	}
}

// SnapshotSaved queues the open library query's text as a "save" snapshot,
// after an explicit File ▸ Save. It returns store.ErrSnapshotTooLarge or
// ErrSnapshotBacklog so the caller can say why none was kept; an unchanged
// text is not an error (that is decided on the writer).
func (w *Workspace) SnapshotSaved() error {
	if w.snaps == nil {
		return nil
	}

	w.mu.Lock()
	fileID, text := w.fileID, w.tab.SQL
	_, lib := w.libraryQuery(w.tab.File)
	job := w.jobDoc != nil
	w.mu.Unlock()

	if !lib || job || fileID == "" {
		return nil
	}

	err := w.snaps.enqueue(fileID, store.SnapshotSave, text)
	if err != nil {
		w.opts.Logger.Warn("snapshot not kept", "file", fileID, "err", err)
	}

	return err
}

// Snapshots lists a query file's snapshots, newest first, at most the keep
// setting. It reads metadata only.
func (w *Workspace) Snapshots(ctx context.Context, fileID string) ([]store.Snapshot, error) {
	if w.snaps == nil {
		return nil, nil
	}

	return w.opts.DB.Snapshots(ctx, fileID, w.snaps.keepCount())
}

// SnapshotText loads one snapshot's text; call it off the main thread.
func (w *Workspace) SnapshotText(ctx context.Context, fileID string, id int64) (string, error) {
	if w.snaps == nil {
		return "", store.ErrSnapshotGone
	}

	return w.opts.DB.SnapshotText(ctx, fileID, id)
}

// SetSnapshotKeep applies the [ui.snapshots] keep setting. Lowering it
// shows fewer at once; a query's extra rows go at its next snapshot.
func (w *Workspace) SetSnapshotKeep(n int) {
	if w.snaps == nil {
		return
	}

	w.snaps.mu.Lock()
	w.snaps.keep = n
	w.snaps.mu.Unlock()
}

// SnapshotKeepCount is the keep setting in force (0: snapshots are off).
func (w *Workspace) SnapshotKeepCount() int {
	if w.snaps == nil {
		return 0
	}

	return w.snaps.keepCount()
}

// FinishSnapshots waits up to d for queued snapshot writes at quit and
// logs a warning naming how many were still pending (and so are dropped).
func (w *Workspace) FinishSnapshots(d time.Duration) {
	if w.snaps == nil || w.snaps.wait(d) {
		return
	}

	w.snaps.mu.Lock()
	n := w.snaps.pending
	w.snaps.mu.Unlock()

	w.opts.Logger.Warn("snapshot writes still pending at quit; they are dropped", "pending", n)
}

// WaitSnapshots waits up to d for queued snapshot writes (quit, tests). It
// reports whether they all finished.
func (w *Workspace) WaitSnapshots(d time.Duration) bool {
	if w.snaps == nil {
		return true
	}

	return w.snaps.wait(d)
}

// snapshotJob is one queued snapshot write.
type snapshotJob struct {
	fileID, source, text string
	at                   time.Time
}

// snapshotWriter writes snapshots off the caller's goroutine, at most
// maxPendingSnapshots at a time. A drain goroutine runs only while jobs
// are queued.
type snapshotWriter struct {
	db  *store.DB
	log *slog.Logger
	// write is the job's write; tests replace it to hold the writer.
	write func(snapshotJob) error

	mu      sync.Mutex
	keep    int
	queue   []snapshotJob
	pending int           // queued or being written
	done    chan struct{} // closed when the running drain exits; nil when idle
}

func newSnapshotWriter(db *store.DB, log *slog.Logger) *snapshotWriter {
	if db == nil {
		return nil
	}

	s := &snapshotWriter{db: db, log: log, keep: store.DefaultSnapshotKeep}
	s.write = s.add

	return s
}

func (s *snapshotWriter) keepCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.keep
}

func (s *snapshotWriter) add(j snapshotJob) error {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	lim := store.DefaultSnapshotLimits
	lim.Keep = s.keepCount()

	_, err := s.db.AddSnapshot(ctx, j.fileID, j.source, j.text, j.at, lim)

	return err
}

// enqueue queues a snapshot of text. It checks only the size and the queue
// bound here (O(1)); hashing and the database run on the drain goroutine.
func (s *snapshotWriter) enqueue(fileID, source, text string) error {
	if len(text) > store.MaxSnapshotBytes {
		return store.ErrSnapshotTooLarge
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.keep <= 0 {
		return nil
	}

	job := snapshotJob{fileID: fileID, source: source, text: text, at: time.Now()}

	// The last queued job, if it has not started and is of the same file
	// and source, is superseded: the newest text wins, and repeated saves
	// while a write is slow neither grow the queue nor report a backlog.
	// Only the last one, so snapshots keep the order they were taken in.
	if n := len(s.queue); n > 0 && s.queue[n-1].fileID == fileID && s.queue[n-1].source == source {
		s.queue[n-1] = job

		return nil
	}

	if s.pending >= maxPendingSnapshots {
		return ErrSnapshotBacklog
	}

	s.queue = append(s.queue, job)
	s.pending++

	if s.done == nil {
		s.done = make(chan struct{})
		go s.drain(s.done)
	}

	return nil
}

func (s *snapshotWriter) drain(done chan struct{}) {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.done = nil
			s.mu.Unlock()
			close(done)

			return
		}

		j := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()

		if err := s.write(j); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("snapshot not kept", "file", j.fileID, "err", err)
		}

		s.mu.Lock()
		s.pending--
		s.mu.Unlock()
	}
}

func (s *snapshotWriter) wait(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		s.mu.Lock()
		done := s.done
		s.mu.Unlock()

		if done == nil {
			return true
		}

		select {
		case <-done:
		case <-timer.C:
			return false
		}
	}
}
