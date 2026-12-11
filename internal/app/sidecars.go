package app

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

const (
	// maxSidecarsInMemory bounds the sidecars kept in memory, least
	// recently used evicted first; one with a write pending stays.
	maxSidecarsInMemory = 64
	// maxSidecarBindings bounds the query file IDs whose paths are known,
	// least recently bound forgotten first.
	maxSidecarBindings = 4096
	// maxPendingSidecars bounds the sidecars whose writes are queued or in
	// flight; past it a change to another query is kept for the session
	// only.
	maxPendingSidecars = 16
)

// Errors of Sidecars.Set; the change still applies for the session.
var (
	ErrSidecarBacklog = fmt.Errorf("%d query sidecar writes pending", maxPendingSidecars)
	ErrNoQueryFile    = errors.New("the query's file is not known")
)

// SidecarSection names a section of a query's sidecar.
type SidecarSection uint8

// Sidecar sections.
const (
	SectionStyles SidecarSection = iota // result column styles (colstyle)
	SectionChart                        // chart picks (chartdata)
)

func (s SidecarSection) get(sc store.Sidecar) []byte {
	if s == SectionStyles {
		return sc.Styles
	}

	return sc.Chart
}

func (s SidecarSection) put(sc *store.Sidecar, data []byte) {
	if s == SectionStyles {
		sc.Styles = data
	} else {
		sc.Chart = data
	}
}

// sidecarEntry is one query's sidecar in memory.
type sidecarEntry struct {
	path string
	sc   store.Sidecar
	// loaded: sc holds the file's sections. Before, it holds only the
	// sections set, which win over the file's when it is read.
	loaded bool
	set    [2]bool
	// broken is why the file could not be read: it is never written.
	broken error
	dirty  bool
	gen    int // counts the changes; a write clears dirty only if none came since
	// legacyID is the file ID whose database records this sidecar takes
	// over: they are deleted once it is written.
	legacyID string
}

// Sidecars keeps each query's sidecar (store.Sidecar): the result column
// styles and chart picks saved with the query file, so they travel with
// it. Callers name a query by its file ID; Bind tells where its file is.
//
// File access is what costs on a Mac with endpoint scanners, which check
// every file opened: a sidecar is read once per session, when its query
// is first shown (Load, off the main thread), and kept in memory. A
// change applies in memory at once and is written by a goroutine that
// runs only while writes are queued, coalesced per query. A query
// without a sidecar costs one failed open. Records the database holds
// from earlier versions move into the sidecar the first time it is read.
//
// Moves, copies and removals of query files go through Move, Copy and
// Remove, which hold the writer, so no write lands on a path a file just
// left. A nil *Sidecars keeps nothing.
type Sidecars struct {
	db  *store.DB // records of earlier versions; nil: none
	log *slog.Logger

	// io is held for every sidecar read or write and around Move, Copy
	// and Remove.
	io sync.Mutex

	mu       sync.Mutex
	ids      map[string]*list.Element // file ID → *sidecarBinding
	idOrder  *list.List               // front: the most recently bound
	entries  map[string]*list.Element // path → *sidecarEntry
	order    *list.List               // front: the most recently used
	queue    []string                 // paths with a write pending, in order
	inFlight string                   // the path being written ("" none)
	done     chan struct{}            // closed when the running drain exits; nil when idle

	writersMu sync.Mutex
	snaps     map[*snapshotWriter]struct{}
	runs      map[*runWriter]struct{}
}

type sidecarBinding struct{ id, path string }

func bindingOf(el *list.Element) *sidecarBinding {
	b, _ := el.Value.(*sidecarBinding)

	return b
}

func entryOf(el *list.Element) *sidecarEntry {
	e, _ := el.Value.(*sidecarEntry)

	return e
}

// NewSidecars returns the sidecar keeper; db (records of earlier
// versions) may be nil.
func NewSidecars(db *store.DB, log *slog.Logger) *Sidecars {
	if log == nil {
		log = slog.Default()
	}

	return &Sidecars{
		db: db, log: log,
		ids: map[string]*list.Element{}, idOrder: list.New(),
		entries: map[string]*list.Element{}, order: list.New(),
	}
}

// Bind records that the query file with ID id is at path (opened,
// restored, found by History). An empty id or path is ignored.
func (k *Sidecars) Bind(id, path string) {
	if k == nil || id == "" || path == "" {
		return
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	k.bindLocked(id, filepath.Clean(path))
}

func (k *Sidecars) bindLocked(id, path string) {
	if el, ok := k.ids[id]; ok {
		bindingOf(el).path = path
		k.idOrder.MoveToFront(el)

		return
	}

	k.ids[id] = k.idOrder.PushFront(&sidecarBinding{id: id, path: path})

	for k.idOrder.Len() > maxSidecarBindings {
		old := k.idOrder.Back()
		delete(k.ids, bindingOf(old).id)
		k.idOrder.Remove(old)
	}
}

// PathOf is where the query file with ID id is ("" unknown).
func (k *Sidecars) PathOf(id string) string {
	if k == nil {
		return ""
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	return k.pathLocked(id)
}

// IDOf returns the bound file ID of path when known in memory ("" unknown).
func (k *Sidecars) IDOf(path string) string {
	if k == nil || path == "" {
		return ""
	}

	clean := filepath.Clean(path)

	k.mu.Lock()
	defer k.mu.Unlock()

	for el := k.idOrder.Front(); el != nil; el = el.Next() {
		if b := bindingOf(el); b.path == clean {
			return b.id
		}
	}

	return ""
}

func (k *Sidecars) pathLocked(id string) string {
	if el, ok := k.ids[id]; ok {
		return bindingOf(el).path
	}

	return ""
}

// Load returns the sidecar of the query with file ID id: from memory, or
// read from its file (it may wait for one file read or write: call it
// off the main thread). An unbound ID gives the records an earlier
// version kept in the database, if any. An unreadable sidecar is an
// error; its changes then apply for the session only.
func (k *Sidecars) Load(ctx context.Context, id string) (store.Sidecar, error) {
	if k == nil || id == "" {
		return store.Sidecar{}, nil
	}

	k.mu.Lock()
	path := k.pathLocked(id)

	if path == "" {
		k.mu.Unlock()

		sc, _, err := k.legacy(ctx, id)

		return sc, err
	}

	if e := k.entryLocked(path); e != nil && (e.loaded || e.broken != nil) {
		k.order.MoveToFront(k.entries[path])
		sc, err := e.sc, e.broken
		k.mu.Unlock()

		return sc, err
	}
	k.mu.Unlock()

	k.io.Lock()
	defer k.io.Unlock()

	// The path may have moved while the writer was held.
	if path = k.PathOf(id); path == "" {
		return store.Sidecar{}, nil
	}

	k.mu.Lock()
	e := k.entryLocked(path)
	k.mu.Unlock()

	if e != nil && (e.loaded || e.broken != nil) {
		return e.sc, e.broken // read by the writer meanwhile
	}

	file, exists, err := store.ReadSidecar(path)
	legacyID := ""

	if err == nil && !exists {
		var found bool
		if file, found, err = k.legacy(ctx, id); err != nil {
			k.log.WarnContext(ctx, "query sidecar: earlier records not read", "file", id, "err", err)
			file, err = store.Sidecar{}, nil
		} else if found {
			legacyID = id
		}
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	e = k.getLocked(path)
	if err != nil {
		e.broken = err
		k.log.WarnContext(ctx, "query sidecar not read; its changes will not be saved", "path", store.SidecarPath(path), "err", err)

		return e.sc, err
	}

	k.mergeLocked(e, file)

	if legacyID != "" {
		e.legacyID = legacyID
		k.markLocked(e) // move the records into the sidecar
	}

	k.trimLocked()

	return e.sc, nil
}

// legacy reads the records an earlier version kept for file ID id.
func (k *Sidecars) legacy(ctx context.Context, id string) (store.Sidecar, bool, error) {
	if k.db == nil {
		return store.Sidecar{}, false, nil
	}

	var sc store.Sidecar

	styles, err := k.db.ColumnStyles(ctx, id)
	if err != nil {
		return sc, false, err
	}

	picks, ok, err := k.db.LoadChartPicks(ctx, id)
	if err != nil {
		return sc, false, err
	}

	sc.Styles = styles
	if ok && len(picks) > 0 {
		sc.Chart = picks
	}

	return sc, !sc.IsEmpty(), nil
}

// mergeLocked fills e from the file's sections; those set meanwhile win.
func (k *Sidecars) mergeLocked(e *sidecarEntry, file store.Sidecar) {
	if e.loaded {
		return
	}

	for _, s := range []SidecarSection{SectionStyles, SectionChart} {
		if e.set[s] {
			s.put(&file, s.get(e.sc))
		}
	}

	e.sc, e.loaded, e.set = file, true, [2]bool{}
}

// Set changes one section of the sidecar of the query with file ID id;
// nil data removes the section. It applies in memory at once (O(1)) and
// queues the write. ErrNoQueryFile: the query's file is not known;
// ErrSidecarBacklog: too many writes pending; an unreadable sidecar's
// error: it is not overwritten. In each case the change applies for the
// session only.
func (k *Sidecars) Set(id string, s SidecarSection, data []byte) error {
	if k == nil || id == "" {
		return nil
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	path := k.pathLocked(id)
	if path == "" {
		return ErrNoQueryFile
	}

	e := k.getLocked(path)
	if len(data) == 0 {
		data = nil
	}

	s.put(&e.sc, slices.Clone(data))

	if !e.loaded {
		e.set[s] = true
	}

	if e.broken != nil {
		return e.broken
	}

	if !e.dirty && k.pendingLocked() >= maxPendingSidecars {
		return ErrSidecarBacklog
	}

	k.markLocked(e)

	return nil
}

func (k *Sidecars) pendingLocked() int {
	n := len(k.queue)
	if k.inFlight != "" {
		n++
	}

	return n
}

// markLocked queues e's write (once while it is pending).
func (k *Sidecars) markLocked(e *sidecarEntry) {
	e.gen++

	if e.dirty && slices.Contains(k.queue, e.path) {
		return
	}

	e.dirty = true
	k.queue = append(k.queue, e.path)

	if k.done == nil {
		k.done = make(chan struct{})
		go k.drain(k.done)
	}
}

func (k *Sidecars) entryLocked(path string) *sidecarEntry {
	if el, ok := k.entries[path]; ok {
		return entryOf(el)
	}

	return nil
}

// getLocked returns path's entry, made empty and not loaded when absent.
func (k *Sidecars) getLocked(path string) *sidecarEntry {
	if el, ok := k.entries[path]; ok {
		k.order.MoveToFront(el)

		return entryOf(el)
	}

	e := &sidecarEntry{path: path}
	k.entries[path] = k.order.PushFront(e)

	return e
}

// trimLocked evicts the least recently used entries without a pending
// write past maxSidecarsInMemory.
func (k *Sidecars) trimLocked() {
	for el := k.order.Back(); el != nil && k.order.Len() > maxSidecarsInMemory; {
		prev := el.Prev()

		if e := entryOf(el); !e.dirty && e.path != k.inFlight {
			delete(k.entries, e.path)
			k.order.Remove(el)
		}

		el = prev
	}
}

// drain writes the queued sidecars. It takes each path off the queue
// while it holds k.io, so a Move that re-keys the queue never runs
// between the two.
func (k *Sidecars) drain(done chan struct{}) {
	for {
		k.io.Lock()
		k.mu.Lock()

		if len(k.queue) == 0 {
			k.done = nil
			k.trimLocked()
			k.mu.Unlock()
			k.io.Unlock()
			close(done)

			return
		}

		path := k.queue[0]
		k.queue = k.queue[1:]
		k.inFlight = path
		k.mu.Unlock()

		k.writeIO(path)

		k.mu.Lock()
		k.inFlight = ""
		k.mu.Unlock()
		k.io.Unlock()
	}
}

// writeIO writes path's pending sidecar; the caller holds k.io. A
// sidecar not yet read is read first, so the sections not set are kept.
func (k *Sidecars) writeIO(path string) {
	k.mu.Lock()
	e := k.entryLocked(path)

	if e == nil || !e.dirty || e.broken != nil {
		k.mu.Unlock()

		return // removed, or written by a Copy meanwhile
	}

	loaded, gen, legacyID := e.loaded, e.gen, e.legacyID
	sc := e.sc
	k.mu.Unlock()

	if !loaded {
		file, _, err := store.ReadSidecar(path)

		k.mu.Lock()
		if err != nil {
			e.broken, e.dirty = err, false
			k.mu.Unlock()
			k.log.Warn("query sidecar not read; its changes will not be saved", "path", store.SidecarPath(path), "err", err)

			return
		}

		k.mergeLocked(e, file)
		sc, gen = e.sc, e.gen
		k.mu.Unlock()
	}

	err := store.WriteSidecar(path, sc)

	k.mu.Lock()
	if e.gen == gen {
		e.dirty = false
	} else if !slices.Contains(k.queue, path) {
		k.queue = append(k.queue, path) // changed while written
	}
	k.mu.Unlock()

	if err != nil {
		k.log.Warn("query sidecar not saved", "path", store.SidecarPath(path), "err", err)

		return
	}

	if legacyID != "" {
		k.dropLegacy(legacyID)

		k.mu.Lock()
		if e.legacyID == legacyID {
			e.legacyID = ""
		}
		k.mu.Unlock()
	}
}

// dropLegacy deletes the database records a written sidecar took over.
func (k *Sidecars) dropLegacy(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if err := errors.Join(k.db.ForgetColumnStyles(ctx, id), k.db.DeleteChartPicks(ctx, id)); err != nil {
		k.log.Warn("query sidecar: earlier records not deleted", "file", id, "err", err)
	}
}

// Move runs move, which moves the query file at from (and its sidecar,
// store.Library.MoveQuery) and returns its new path, while no sidecar is
// read or written; then what is kept for from follows the file, a
// pending write included. It may wait for one sidecar write.
func (k *Sidecars) Move(from string, move func() (string, error)) error {
	if k == nil {
		_, err := move()

		return err
	}

	k.io.Lock()
	defer k.io.Unlock()

	fromCanon := store.CanonicalPath(from)

	to, err := move()
	if err != nil {
		return err
	}

	toCanon := store.CanonicalPath(to)
	from, to = filepath.Clean(from), filepath.Clean(to)

	if k.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		if merr := k.db.MoveFileIdentity(ctx, fromCanon, toCanon, false); merr != nil {
			k.log.Warn("file identity not moved", "from", from, "to", to, "err", merr)
		}
		cancel()
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	if el, ok := k.entries[from]; ok {
		delete(k.entries, from)

		if old, taken := k.entries[to]; taken && old != el { // a stale entry of a file gone from there
			k.order.Remove(old)
		}

		entryOf(el).path = to
		k.entries[to] = el
	}

	for i, p := range k.queue {
		if p == from {
			k.queue[i] = to
		}
	}

	for id, el := range k.ids {
		if b := bindingOf(el); b.path == from {
			b.path = to
		} else if b.path == to {
			delete(k.ids, id)
			k.idOrder.Remove(el)
		}
	}

	return nil
}

// MoveDir runs move, which renames or moves the directory fromDir on disk and
// returns its new directory path, while no sidecar is read or written; then
// every in-memory sidecar, pending write, ID binding, and SQLite
// file_identities row under fromDir follows the new directory path.
func (k *Sidecars) MoveDir(fromDir string, move func() (string, error)) error {
	if k == nil {
		_, err := move()

		return err
	}

	k.io.Lock()
	defer k.io.Unlock()

	fromCanon := store.CanonicalPath(fromDir)

	toDir, err := move()
	if err != nil {
		return err
	}

	toCanon := store.CanonicalPath(toDir)
	fromDir, toDir = filepath.Clean(fromDir), filepath.Clean(toDir)

	if k.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		if merr := k.db.MoveFileIdentity(ctx, fromCanon, toCanon, true); merr != nil {
			k.log.Warn("folder file identities not moved", "from", fromDir, "to", toDir, "err", merr)
		}
		cancel()
	}

	prefix := fromDir + string(filepath.Separator)

	k.mu.Lock()
	defer k.mu.Unlock()

	moved := map[string]*list.Element{}
	for p, el := range k.entries {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			delete(k.entries, p)
			np := filepath.Join(toDir, rest)
			if old, taken := k.entries[np]; taken && old != el {
				k.order.Remove(old)
			}

			entryOf(el).path = np
			moved[np] = el
		}
	}

	maps.Copy(k.entries, moved)

	for i, p := range k.queue {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			k.queue[i] = filepath.Join(toDir, rest)
		}
	}

	toPrefix := toDir + string(filepath.Separator)
	for id, el := range k.ids {
		if b := bindingOf(el); strings.HasPrefix(b.path, prefix) {
			b.path = filepath.Join(toDir, strings.TrimPrefix(b.path, prefix))
		} else if strings.HasPrefix(b.path, toPrefix) {
			delete(k.ids, id)
			k.idOrder.Remove(el)
		}
	}

	return nil
}

// Copy runs dup, which copies the query file at from with its sidecar
// (store.Library.DuplicateQuery), after writing from's pending changes,
// so the copy has them.
func (k *Sidecars) Copy(from string, dup func() error) error {
	if k == nil {
		return dup()
	}

	k.io.Lock()
	defer k.io.Unlock()

	k.writeIO(filepath.Clean(from))

	return dup()
}

// Remove runs remove, which moves the query file or workbook folder at
// path to the Trash, its sidecars with it; then what is kept for files
// at or under path is dropped, pending writes included (a write would
// put a sidecar back without its query).
func (k *Sidecars) Remove(path string, remove func() error) error {
	if k == nil {
		return remove()
	}

	k.io.Lock()
	defer k.io.Unlock()

	canon := store.CanonicalPath(path)
	isDir := false
	if st, err := os.Stat(path); err == nil {
		isDir = st.IsDir()
	}

	if err := remove(); err != nil {
		return err
	}

	if k.db != nil && canon != "" {
		tomb := filepath.Join(string(filepath.Separator), ".bqui-removed", store.NewID())
		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		if merr := k.db.MoveFileIdentity(ctx, canon, tomb, isDir); merr != nil {
			k.log.Warn("file identities not cleared on remove", "path", path, "err", merr)
		}
		cancel()
	}

	path = filepath.Clean(path)
	under := func(p string) bool { return p == path || strings.HasPrefix(p, path+string(filepath.Separator)) }

	k.mu.Lock()
	defer k.mu.Unlock()

	for p, el := range k.entries {
		if under(p) {
			delete(k.entries, p)
			k.order.Remove(el)
		}
	}

	k.queue = slices.DeleteFunc(k.queue, under)

	for id, el := range k.ids {
		if under(bindingOf(el).path) {
			delete(k.ids, id)
			k.idOrder.Remove(el)
		}
	}

	return nil
}

func (k *Sidecars) registerSnapshotWriter(s *snapshotWriter) {
	if k == nil || s == nil {
		return
	}

	k.writersMu.Lock()
	if k.snaps == nil {
		k.snaps = make(map[*snapshotWriter]struct{})
	}
	k.snaps[s] = struct{}{}
	k.writersMu.Unlock()
}

func (k *Sidecars) unregisterSnapshotWriter(s *snapshotWriter) {
	if k == nil || s == nil {
		return
	}

	k.writersMu.Lock()
	delete(k.snaps, s)
	k.writersMu.Unlock()
}

func (k *Sidecars) snapshotWriters() []*snapshotWriter {
	if k == nil {
		return nil
	}

	k.writersMu.Lock()
	defer k.writersMu.Unlock()

	out := make([]*snapshotWriter, 0, len(k.snaps))
	for s := range k.snaps {
		out = append(out, s)
	}

	return out
}

func (k *Sidecars) registerRunWriter(r *runWriter) {
	if k == nil || r == nil {
		return
	}

	k.writersMu.Lock()
	if k.runs == nil {
		k.runs = make(map[*runWriter]struct{})
	}
	k.runs[r] = struct{}{}
	k.writersMu.Unlock()
}

func (k *Sidecars) unregisterRunWriter(r *runWriter) {
	if k == nil || r == nil {
		return
	}

	k.writersMu.Lock()
	delete(k.runs, r)
	k.writersMu.Unlock()
}

func (k *Sidecars) allRunWriters() []*runWriter {
	if k == nil {
		return nil
	}

	k.writersMu.Lock()
	defer k.writersMu.Unlock()

	out := make([]*runWriter, 0, len(k.runs))
	for r := range k.runs {
		out = append(out, r)
	}

	return out
}

// Forget drops the sidecars kept in memory without a pending write
// (Reset Interface to Defaults): the next Load reads each file again. The
// files are the queries' and stay as they are.
func (k *Sidecars) Forget() {
	if k == nil {
		return
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	for p, el := range k.entries {
		if e := entryOf(el); !e.dirty && p != k.inFlight {
			delete(k.entries, p)
			k.order.Remove(el)
		}
	}
}

// Wait waits up to d for the pending writes (quit, tests); it reports
// whether none are left.
func (k *Sidecars) Wait(d time.Duration) bool {
	if k == nil {
		return true
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		k.mu.Lock()
		done := k.done
		k.mu.Unlock()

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
