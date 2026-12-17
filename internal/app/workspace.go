package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/maphash"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

// DefaultTabID is the workspace's single editor tab (the schema already
// supports several).
const DefaultTabID = "main"

const (
	activeTabKey   = "active_tab"
	autosaveDelay  = 2 * time.Second
	searchRunLimit = 200
	dbTimeout      = 5 * time.Second
)

// ErrNoFile is returned by Save when the tab is not linked to a file yet.
var ErrNoFile = errors.New("app: query has no file yet; use Save As")

// resolveIdentity assigns or looks up a stable local file ID for a headerless
// .sql file in SQLite without touching the file on disk; tests replace it to
// reach error paths.
var resolveIdentity = func(db *store.DB, path string) (string, error) {
	if db == nil {
		return store.NewID(), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	return db.FileIdentity(ctx, path)
}

// WorkspaceOptions configures a Workspace.
type WorkspaceOptions struct {
	DB         *store.DB // nil: nothing persists (fake/smoke runs)
	QueriesDir string
	// Library holds workbooks and queries (M15). With a library every
	// editor tab is a query file; its own queries autosave (Autosaves).
	Library *store.Library
	// InitialSQL fills a brand-new workspace.
	InitialSQL string
	// TabID is the window's row in the tabs table. Empty means the single
	// window of earlier versions: the row last marked active, or the first.
	TabID string
	// NewQueryIn is the workbook a brand-new tab's query is created in
	// ("": the library's first workbook).
	NewQueryIn string
	// SkipOutsideFile keeps a restored tab from reading its file when the
	// file saves only with Save (outside the library, a link, read-only):
	// the window opens on the row's cached text, unlinked (RestoreSafe).
	SkipOutsideFile bool
	// ForgetSession starts the restored tab outside any BigQuery session
	// (session mode off, no session ID), for a launch that restores only
	// part of its state (State.RestoresSession).
	ForgetSession bool
	// Delay is the autosave debounce (0 = 2s).
	Delay  time.Duration
	Logger *slog.Logger
	// Sidecars keeps the queries' sidecars, shared by Sibling workspaces;
	// nil: OpenWorkspace makes one.
	Sidecars *Sidecars
	// ChartPicks keeps chart picks (in Sidecars), shared by Sibling
	// workspaces; nil: OpenWorkspace makes one.
	ChartPicks *ChartPicks
}

// Workspace is the persisted editor state: the tab text and cursor, its
// linked saved-query file, BigQuery session mode, and local run history.
// Methods are safe for concurrent use; disk writes happen off the caller's
// goroutine after a debounce.
type Workspace struct {
	opts WorkspaceOptions

	mu       sync.Mutex
	tab      store.Tab
	fileText string   // text as last read from/written to tab.File
	fileID   string   // tab.File's stable ID (run history)
	prev     shownDoc // the document shown before this one
	// draft is the job's SQL shown as a query not created yet (M20, Open
	// Job), and draftText the SQL it opened with.
	draft     *Draft
	draftText string
	// dropped names a draft another document replaced, until
	// TakeDroppedDraft.
	dropped string
	// shown counts the documents shown, so each unlinked buffer has its
	// own document key: the editor's late reports for one must not land
	// on the next.
	shown   int
	timer   *time.Timer
	pending bool
	// cursorOnly means every pending change is a cursor move, so the
	// autosave updates the cursor without rewriting the text.
	cursorOnly bool
	saveErr    error
	saveCount  int

	snaps     *snapshotWriter // nil without a DB
	runs      *runWriter      // nil without a DB
	sessionAt time.Time       // when session mode was last reset/started
	runNotes  map[int]runNote // editor runs still going, by run ID
	onWrite   func()          // after each write of the open file (SetOnWrite)
	// afterWrite runs between a write's file write and its relink (tests
	// switch documents there, as the main thread can).
	afterWrite func()
	// restoreErr kept the window from reopening its query at launch
	// (RestoreErr); set once by OpenWorkspace.
	restoreErr error
	// restoreKeepsText keeps the row's text in the unlinked buffer that
	// replaces a file not reopened (SkipOutsideFile).
	restoreKeepsText bool
	// changedOnDisk: the open file changed on disk since its unsaved
	// edits began (ChangedOnDisk); baseHash is the hash of the text those
	// edits started from, which the tab row keeps until a save.
	changedOnDisk bool
	baseHash      string
	// Recovered edits wait for an explicit save, including in a library.
	recovered bool
	// writeFailed is set when an automatic write failed with ErrTooLarge;
	// autosaving pauses until the buffer changes, is saved, or is reverted.
	writeFailed bool
	// stopped disables background autosave timers (Stop, Forget); booting
	// defers background timers while OpenWorkspace initializes.
	stopped, booting bool
	// safeRow is the tab row a safe launch did not reopen, and safeKey
	// the unlinked document showing its text: while that document is
	// shown, Flush keeps the row linked to safeRow.File.
	safeRow store.Tab
	safeKey string
	// access is the open file's write access as last checked (Access).
	access Access
	// trimTrailing controls whether explicit Save and Save As strip trailing
	// spaces and tabs from each line ([ui.editor] trim_trailing_whitespace,
	// default true). Background autosaves do not trim.
	trimTrailing bool
}

// SetTrimTrailingWhitespace configures whether explicit Save and Save As
// strip trailing spaces and tabs from each line.
func (w *Workspace) SetTrimTrailingWhitespace(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.trimTrailing = on
}

// TrimTrailingWhitespace reports whether explicit Save and Save As strip
// trailing spaces and tabs from each line.
func (w *Workspace) TrimTrailingWhitespace() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.trimTrailing
}

// SetOnWrite makes fn run after every successful write of the open
// query's file (an autosave, Save or Save As), from the goroutine that
// wrote it and outside the workspace's lock, so the window can clear its
// edited dot. A failed write does not call it. It is per workspace (a
// Sibling has its own). nil removes it.
func (w *Workspace) SetOnWrite(fn func()) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.onWrite = fn
}

// shownDoc is a document the editor showed: its key and file.
type shownDoc struct {
	key, path string
	base      string
	manual    bool
}

// OpenWorkspace restores the last workspace (or starts a new one).
func OpenWorkspace(opts WorkspaceOptions) (*Workspace, error) {
	if opts.Delay <= 0 {
		opts.Delay = autosaveDelay
	}

	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	if opts.Sidecars == nil {
		opts.Sidecars = NewSidecars(opts.DB, opts.Logger)
	}

	if opts.ChartPicks == nil {
		opts.ChartPicks = NewChartPicks(opts.DB, opts.Sidecars, opts.Logger)
	}

	id := opts.TabID
	if id == "" {
		id = DefaultTabID
	}

	w := &Workspace{
		opts: opts, tab: store.Tab{ID: id, Title: "Untitled", SQL: opts.InitialSQL},
		trimTrailing: true, booting: true,
	}
	w.snaps = newSnapshotWriter(opts.DB, opts.Logger)
	w.runs = newRunWriter(opts.DB, opts.Logger)
	opts.Sidecars.registerSnapshotWriter(w.snaps)
	opts.Sidecars.registerRunWriter(w.runs)

	if opts.DB == nil {
		err := w.adopt()
		w.finishBoot(err == nil)

		return w, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if t, ok, err := restoredTab(ctx, opts.DB, opts.TabID); err != nil {
		return nil, err
	} else if ok {
		w.tab = t
		if t.File == "" && t.SQL != "" && opts.Library != nil && !opts.Library.Managed {
			// A restored scratch buffer takes precedence over the folder's first query.
			w.opts.InitialSQL = ""
		}
	}

	if opts.ForgetSession {
		w.tab.SessionMode, w.tab.SessionID = false, ""
	}

	if w.tab.SQLDropped {
		opts.Logger.Warn("restore: the saved editor text is over the query limit and was left out",
			"tab", w.tab.ID, "limit_mib", store.MaxQueryBytes>>20)
	}

	if w.tab.File != "" && opts.SkipOutsideFile && opts.Library != nil && !w.savesItself(w.tab.File) {
		// A safe launch reads no file outside the library: the row's text
		// stays, unlinked, and no query is made from it.
		w.restoreErr = &RestoreSkippedError{File: w.tab.File}
		w.restoreKeepsText = true
		w.safeRow = w.tab
		w.tab.File = ""
	}

	w.checkRestoredFile()
	err := w.adopt()
	w.finishBoot(err == nil)

	return w, err
}

func (w *Workspace) finishBoot(ok bool) {
	w.mu.Lock()
	w.booting = false
	persist := ok && w.pending && w.opts.DB != nil && w.draft == nil && w.restoreErr == nil && !w.recovered
	w.pending, w.cursorOnly = false, false
	tab, onDisk, baseHash := w.tab, w.fileText, w.baseHash
	w.mu.Unlock()

	if !persist {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	if err := w.opts.DB.SaveTab(ctx, w.rowFileState(tab, onDisk, baseHash, false)); err == nil && w.opts.TabID == "" {
		_ = w.opts.DB.SetMeta(ctx, activeTabKey, tab.ID)
	}
}

// checkRestoredFile preserves unsaved recovery text when the file is
// missing or unreadable, without treating a clean cached copy as an edit.
func (w *Workspace) checkRestoredFile() {
	if w.tab.File != "" {
		_, body, err := w.readQuery(w.tab.File)

		switch {
		case err == nil:
			w.fileText = body
		case errors.Is(err, fs.ErrNotExist):
			// The file went away: keep the text, drop the link.
			w.tab.File = ""
		default:
			// Leave unreadable files alone. Show only a dirty recovery
			// copy, unlinked so it cannot overwrite the file.
			w.restoreErr = err // names the file
			w.opts.Logger.Warn("restore: cannot reopen the query", "file", w.tab.File, "err", err)
			if w.tab.FileDirty {
				w.restoreKeepsText = true
				w.safeRow = w.tab
				w.tab.File = ""
				w.safeKey = w.docKeyLocked()
			} else {
				w.tab.SQL = ""
				w.tab.File = ""
			}
		}
	}
}

// restoredTab is the tab row a window reopens: the row tabID, or with
// no tabID the row last marked active, else the first (false: none, a
// new tab).
func restoredTab(ctx context.Context, db *store.DB, tabID string) (store.Tab, bool, error) {
	if tabID != "" {
		return db.Tab(ctx, tabID)
	}

	active, _ := db.Meta(ctx, activeTabKey)

	t, ok, err := db.Tab(ctx, active)
	if ok || err != nil {
		return t, ok, err
	}

	first, err := db.FirstTabID(ctx)
	if err != nil {
		return store.Tab{}, false, err
	}

	return db.Tab(ctx, first)
}

// RestoreErr is the error that kept the window from reopening its query
// at launch (the file is over the size limit or cannot be read), nil
// otherwise.
func (w *Workspace) RestoreErr() error { return w.restoreErr }

// RestoreSkippedError is RestoreErr after a safe launch
// (SkipOutsideFile) left a file that saves only with Save unread: the
// window shows the tab's last text, unlinked.
type RestoreSkippedError struct {
	File string
}

func (e *RestoreSkippedError) Error() string {
	return filepath.Base(e.File) + " was not reopened, since bqui did not finish starting last time; its last text is shown unsaved"
}

// adopt makes the restored tab a library query: an existing library file is
// reopened; otherwise its text becomes a new query (the first launch
// creates workbook-YYYY-MM-DD/Untitled-1).
func (w *Workspace) adopt() error {
	l := w.opts.Library
	if l == nil {
		return nil
	}

	if w.restoreErr != nil {
		text := w.tab.SQL
		w.New() // an unlinked buffer; no query is created

		if w.restoreKeepsText {
			w.mu.Lock()
			w.tab.SQL = text
			w.safeKey = w.docKeyLocked()
			w.mu.Unlock()
		}

		return nil // RestoreErr reports it; the window still opens
	}

	if w.tab.File != "" {
		return w.reopenRestoredTab()
	}
	if !l.Managed && w.dirtyLocked() {
		return nil
	}

	q, err := l.EnsureStarted(w.tab.SQL, time.Now())
	if err != nil {
		return err
	}

	if !l.Managed {
		return w.adoptUnmanaged(l, q)
	}

	return w.adoptManaged(l, q)
}

// reopenRestoredTab reopens the linked document. A clean row reopens the file
// as it is now (it may have changed elsewhere). A row with unsaved edits
// shows them; when the file changed on disk since those edits began
// (its hash differs from the row's), the window also says so
// (FileChangedError) and Save asks before replacing the newer file.
// Those edits stay editable when the file is read-only now (Access), until
// Save As or a discard.
func (w *Workspace) reopenRestoredTab() error {
	row := w.tab
	path := row.File

	body, err := w.Open(path)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.tab.CursorLine, w.tab.CursorCol, w.tab.LastJob = row.CursorLine, row.CursorCol, row.LastJob

	if row.SQLDropped || !row.FileDirty || strings.TrimRight(row.SQL, "\n") == strings.TrimRight(body, "\n") {
		return nil
	}

	w.tab.SQL = row.SQL
	w.recovered = true
	w.access.Locked = false
	w.scheduleLocked()

	if row.FileHash != textHash(body) {
		w.changedOnDisk, w.baseHash = true, row.FileHash
		w.restoreErr = &FileChangedError{File: path}
	}

	return nil
}

// textHash is the hex SHA-256 of a file's text, as tab rows record it.
// Trailing newlines are left out, as Dirty ignores them: the text bqui
// keeps after a save lacks the newline the file gets on disk.
func textHash(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(text, "\n")))

	return hex.EncodeToString(sum[:])
}

// rowFileState fills in tab's FileDirty and FileHash for the row Flush
// writes: whether its text held unsaved edits, and which file text they
// started from (baseHash, else the hash of onDisk), for the next
// launch's restore. The unlinked buffer of a safe launch (safe) keeps
// its file's link in the row, so the next launch reopens the file with
// these edits. Only a row actually written is hashed.
func (w *Workspace) rowFileState(tab store.Tab, onDisk, baseHash string, safe bool) store.Tab {
	switch {
	case safe:
		tab.File, tab.FileHash = w.safeRow.File, w.safeRow.FileHash
		tab.FileDirty = w.safeRow.FileDirty || tab.SQL != w.safeRow.SQL
	case tab.File != "":
		tab.FileDirty = strings.TrimRight(tab.SQL, "\n") != strings.TrimRight(onDisk, "\n")
		tab.FileHash = baseHash

		if tab.FileHash == "" {
			tab.FileHash = textHash(onDisk)
		}
	}

	return tab
}

// FileChangedError is RestoreErr when a file reopened with unsaved edits
// changed on disk since those edits began: the editor shows the edits,
// made on the older text.
type FileChangedError struct {
	File string
}

func (e *FileChangedError) Error() string {
	return filepath.Base(e.File) + " changed on disk since your unsaved edits to it began; Save asks before replacing it"
}

// ChangedOnDisk reports whether the open file changed on disk since its
// unsaved edits began (a restore found it so): Save would replace newer
// text, so the window asks first. A save or another document clears it.
func (w *Workspace) ChangedOnDisk() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.changedOnDisk
}

// adoptUnmanaged opens an existing query when EnsureStarted found one; when an
// opened arbitrary folder has no queries yet, the window starts with an
// unlinked buffer unless Sibling explicitly requested a new query in NewQueryIn.
func (w *Workspace) adoptUnmanaged(l *store.Library, q store.Query) error {
	if q.Path != "" {
		_, err := w.Open(q.Path)

		return err
	}

	if w.opts.NewQueryIn != "" {
		created, err := l.CreateQuery(w.opts.NewQueryIn, w.tab.SQL)
		if err != nil {
			return err
		}

		_, err = w.Open(created.Path)

		return err
	}

	w.New()

	return nil
}

func (w *Workspace) adoptManaged(l *store.Library, q store.Query) error {
	var err error

	if q.Path == "" && w.opts.NewQueryIn != "" {
		if q, err = l.CreateQuery(w.opts.NewQueryIn, w.tab.SQL); err != nil {
			return err
		}
	}

	if q.Path == "" {
		wbs, _, werr := l.Workbooks()
		if werr != nil {
			return werr
		}

		targetWb := ""
		if len(wbs) > 0 {
			targetWb = wbs[0].Name
		}

		if q, err = l.CreateQuery(targetWb, w.tab.SQL); err != nil {
			return err
		}
	}

	_, err = w.Open(q.Path)

	return err
}

// Library returns the workbook library (nil without one).
func (w *Workspace) Library() *store.Library { return w.opts.Library }

// readQuery and writeQuery read and write a query file; the library names
// the default title of a query it holds by its query extensions, as the
// tree does, and any other file keeps store's filepath.Ext rule.
func (w *Workspace) readQuery(path string) (store.SavedQuery, string, error) {
	if lib := w.Library(); lib != nil {
		return lib.ReadQuery(path)
	}

	return store.ReadQuery(path)
}

func (w *Workspace) writeQuery(q store.SavedQuery, sql string) error {
	if lib := w.Library(); lib != nil {
		return lib.WriteQuery(q, sql)
	}

	return store.WriteQuery(q, sql)
}

// DB returns the local history and identity database (nil without one).
func (w *Workspace) DB() *store.DB { return w.opts.DB }

// FileIDForPath returns the stable file ID of path without mutating disk: the
// open document's ID if path is open, else any in-memory sidecar binding, else
// the file's TOML header ID, else its recorded SQLite file_identities entry.
func (w *Workspace) FileIDForPath(ctx context.Context, path string) string {
	if path == "" {
		return ""
	}

	w.mu.Lock()
	if w.draft == nil && w.tab.File == path && w.fileID != "" {
		id := w.fileID
		w.mu.Unlock()

		return id
	}
	w.mu.Unlock()

	if id := w.opts.Sidecars.IDOf(path); id != "" {
		return id
	}

	if id, err := store.QueryID(path); err == nil && id != "" {
		return id
	}

	if w.opts.DB != nil {
		if id, err := w.opts.DB.LookupFileIdentity(ctx, path); err == nil {
			return id
		}
	}

	return ""
}

// Sidecars returns the queries' sidecar keeper, shared by Sibling
// workspaces.
func (w *Workspace) Sidecars() *Sidecars { return w.opts.Sidecars }

// ChartPicks returns the chart picks writer, shared by Sibling
// workspaces.
func (w *Workspace) ChartPicks() *ChartPicks { return w.opts.ChartPicks }

// CurrentQuery returns the open library query, if any.
func (w *Workspace) CurrentQuery() (store.Query, bool) {
	if w.opts.Library == nil {
		return store.Query{}, false
	}

	return w.opts.Library.Find(w.Tab().File)
}

// FileID is the open query file's stable ID ("" if none).
func (w *Workspace) FileID() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.fileID
}

// Switch saves the open query if edited and it saves itself, and opens
// another. The caller asks about any other file's edits first.
func (w *Workspace) Switch(path string) (string, error) {
	if err := w.AutosaveNow(); err != nil {
		return "", err
	}

	return w.Open(path)
}

// NewQuery creates Untitled-N holding text in a workbook and switches
// to it.
func (w *Workspace) NewQuery(workbook, text string) (store.Query, error) {
	q, err := w.opts.Library.CreateQuery(workbook, text)
	if err != nil {
		return q, err
	}

	_, err = w.Switch(q.Path)

	return q, err
}

// Relink follows a rename or move of the open query.
func (w *Workspace) Relink(from, to store.Query) {
	if from.Path != "" && to.Path != "" && from.Path != to.Path && w.opts.DB != nil {
		fromCanon, toCanon := store.CanonicalPath(from.Path), store.CanonicalPath(to.Path)
		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		_ = w.opts.DB.MoveFileIdentity(ctx, fromCanon, toCanon, false)
		cancel()
	}

	w.mu.Lock()
	var movedID string
	if w.tab.File == from.Path {
		w.tab.File, w.tab.Title = to.Path, to.DisplayTitle()
		movedID = w.fileID
		w.scheduleLocked()
	}

	if w.prev.path == from.Path {
		w.prev.path = to.Path
	}
	w.mu.Unlock()

	if movedID != "" && to.Path != "" {
		w.opts.Sidecars.Bind(movedID, to.Path)
	}
}

// FileRuns returns the open query's runs, newest first, at most
// searchRunLimit of them; more reports that the list was cut there. A
// non-empty query filters them (each word matches as a prefix of a word of
// the SQL or job ID).
func (w *Workspace) FileRuns(ctx context.Context, query string) (runs []store.Run, more bool, err error) {
	id := w.FileID()
	if w.opts.DB == nil || id == "" {
		return nil, false, nil
	}

	runs, err = w.opts.DB.FileRuns(ctx, id, query, searchRunLimit+1)
	if len(runs) > searchRunLimit {
		runs, more = runs[:searchRunLimit], true
	}

	return runs, more, err
}

// RecentRuns returns the open query's past runs for the job tree
// (PastRuns of its runs since now - PastRunWindow); none for a draft or
// without a database.
func (w *Workspace) RecentRuns(ctx context.Context, now time.Time) (runs []store.Run, cut bool, err error) {
	id := w.FileID() // "" for a draft
	if w.opts.DB == nil || id == "" {
		return nil, false, nil
	}

	runs, err = w.opts.DB.RecentFileRuns(ctx, id, now.Add(-PastRunWindow), PastRunScan)
	if err != nil {
		return nil, false, err
	}

	runs, cut = PastRuns(runs, now)

	return runs, cut, nil
}

// Tab returns a copy of the current tab state.
func (w *Workspace) Tab() store.Tab {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.tab
}

// PickerTab captures the editor text and its file ID under the same lock.
func (w *Workspace) PickerTab() (store.Tab, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tab, w.fileID
}

// QueryText returns a query file's SQL without its header: the editor's
// text for the open query (it may be newer than the file), else the file's
// body, read up to store.MaxQueryBytes.
func (w *Workspace) QueryText(path string) (string, error) {
	w.mu.Lock()
	open := w.draft == nil && path != "" && path == w.tab.File
	sql := w.tab.SQL
	w.mu.Unlock()

	if open {
		return sql, nil
	}

	_, body, err := w.readQuery(path)

	return body, err
}

// QueriesDir is the saved-queries folder.
func (w *Workspace) QueriesDir() string { return w.opts.QueriesDir }

// Edited records new editor text and cursor and schedules an autosave.
func (w *Workspace) Edited(text string, line, col int) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if text != w.tab.SQL {
		w.writeFailed = false
	}

	w.tab.SQL, w.tab.CursorLine, w.tab.CursorCol = text, line, col

	// The page refuses edits while the file is locked; text that still
	// arrives (keystrokes in its debounce when the lock was decided)
	// unlocks, so unsaved text is never locked.
	if w.access.Locked && w.dirtyLocked() {
		w.access.Locked = false
	}

	w.scheduleLocked() // nothing for a draft: it is never autosaved
}

// Moved records a cursor move without a text change. Its autosave updates
// only the cursor.
func (w *Workspace) Moved(line, col int) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.tab.CursorLine == line && w.tab.CursorCol == col {
		return
	}

	w.tab.CursorLine, w.tab.CursorCol = line, col

	if w.draft != nil {
		return
	}

	if !w.pending {
		w.cursorOnly = true
	}

	w.scheduleTimerLocked()
}

// DocKey identifies the document in the editor: the query file's stable
// ID (for a draft, the ID its file will have), or "untitled:<n>" for an
// unlinked buffer. The
// editor tags its reports with it, so a report that arrives after a switch
// is not applied to the next document.
func (w *Workspace) DocKey() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.docKeyLocked()
}

func (w *Workspace) docKeyLocked() string {
	if w.draft != nil {
		return w.draft.ID
	}

	if w.fileID == "" {
		return untitledKeyPrefix + strconv.Itoa(w.shown)
	}

	return w.fileID
}

// untitledKeyPrefix starts the document key of a buffer with no file ID.
const untitledKeyPrefix = "untitled:"

// DocPath is the path the editor's document resolves as, for its editor
// URI and its .bqlang/config.toml configuration: the query file (for a
// draft, the file it will be), or a virtual file at the library root for
// an unlinked buffer
// (docs/config.md: text without a path resolves at the library root). It is
// "" when there is neither a file nor a library.
func (w *Workspace) DocPath() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.draft != nil {
		return w.draft.Path
	}

	if w.tab.File != "" {
		return w.tab.File
	}

	if w.opts.Library == nil || w.opts.Library.Root == "" {
		return ""
	}

	return filepath.Join(w.opts.Library.Root, "untitled.sql")
}

// EditedDoc applies an editor report tagged with the document it came
// from; text is nil when only the cursor moved. A report from the current
// document is an edit or a move. A late edit of the previous document (the
// last keystrokes before a switch, flushed by the page as it switches) is
// written to that library query. Anything else is stale and dropped.
// lost names the previous document's file when its late edit was not
// written because only Save writes that file ("" otherwise).
func (w *Workspace) EditedDoc(doc string, text *string, line, col int) (lost string) {
	w.mu.Lock()
	current, prev := w.docKeyLocked(), w.prev
	w.mu.Unlock()

	switch {
	case doc == current && text != nil:
		w.Edited(*text, line, col)
	case doc == current:
		w.Moved(line, col)
	case doc != "" && doc == prev.key && text != nil:
		return w.lateEdit(prev, *text)
	}

	return ""
}

// lateEdit writes only if the previous document still matches its base.
func (w *Workspace) lateEdit(prev shownDoc, text string) (lost string) {
	path := prev.path
	if path == "" {
		return ""
	}

	unlock := lockQueryWrite(path)
	defer unlock()
	meta, body, err := w.readQuery(path)
	if err != nil {
		return path
	}
	if strings.TrimRight(body, "\n") == strings.TrimRight(text, "\n") {
		return ""
	}

	if prev.manual || !w.savesItself(path) || textHash(body) != prev.base {
		return path
	}

	meta.Path = path
	if err := w.writeQuery(meta, text); err != nil {
		w.opts.Logger.Warn("saving the last edits failed", "path", path, "err", err)
		return path
	}

	return ""
}

// leaveLocked remembers the shown document before another replaces it. A
// draft is not remembered: it has no file for late edits, and the query
// before it stays the one DiscardDraft goes back to.
func (w *Workspace) leaveLocked() {
	if w.draft == nil {
		w.prev = shownDoc{
			key:    w.docKeyLocked(),
			path:   w.tab.File,
			base:   textHash(w.fileText),
			manual: w.recovered || w.changedOnDisk || w.writeFailed,
		}
	}

	w.shown++
	w.recovered, w.writeFailed = false, false
	w.access = Access{}
}

func (w *Workspace) scheduleLocked() {
	w.cursorOnly = false
	w.scheduleTimerLocked()
}

func (w *Workspace) scheduleTimerLocked() {
	if w.stopped || (w.opts.DB == nil && w.opts.Library == nil) || w.draft != nil {
		return
	}

	w.pending = true
	if w.booting {
		return
	}

	if w.timer == nil {
		w.timer = time.AfterFunc(w.opts.Delay, w.timerFlush)
	} else {
		w.timer.Reset(w.opts.Delay)
	}
}

func (w *Workspace) timerFlush() {
	w.mu.Lock()
	stopped := w.stopped
	w.mu.Unlock()
	if stopped {
		return
	}

	_ = w.Flush()
}

// Stop cancels any pending background autosave timer without deleting the
// workspace's persisted tab row, so closing the database after a final
// synchronous Flush cannot race a late timer tick.
func (w *Workspace) Stop() {
	w.mu.Lock()
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
}

// Sibling opens the workspace of another window, on the same database and
// library, in the tab row tabID: restored if the row exists, otherwise a
// new query in workbook ("": the library's first).
func (w *Workspace) Sibling(tabID, workbook string) (*Workspace, error) {
	opts := w.opts
	opts.TabID, opts.NewQueryIn, opts.InitialSQL = tabID, workbook, ""
	opts.ForgetSession = false // only a launch's restore forgets sessions

	return OpenWorkspace(opts)
}

// Forget deletes the workspace's tab row, for a window closed for good. The
// query file stays in the library.
func (w *Workspace) Forget() error {
	w.mu.Lock()
	w.stopped = true
	w.pending = false
	if w.timer != nil {
		w.timer.Stop()
	}
	id := w.tab.ID
	w.mu.Unlock()

	if w.snaps != nil {
		w.snaps.wait(time.Second)
		w.opts.Sidecars.unregisterSnapshotWriter(w.snaps)
	}

	if w.runs != nil {
		w.runs.wait(time.Second)
		w.opts.Sidecars.unregisterRunWriter(w.runs)
	}

	if w.opts.DB == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	return w.opts.DB.DeleteTab(ctx, id)
}

// Flush writes pending state now (also called on quit). It returns the
// query file's save error and the tab row's, joined; the timer ignores
// them (both are logged).
func (w *Workspace) Flush() error {
	// Library queries autosave to their files.
	saveErr := w.AutosaveNow()
	if saveErr != nil {
		w.opts.Logger.Warn("query autosave failed", "err", saveErr)
	}

	w.mu.Lock()
	if !w.pending || w.opts.DB == nil || w.draft != nil {
		w.pending = false
		w.mu.Unlock()

		return saveErr
	}

	w.pending = false
	tab, cursorOnly := w.tab, w.cursorOnly
	onDisk, baseHash := w.fileText, w.baseHash
	safe := tab.File == "" && w.safeKey != "" && w.docKeyLocked() == w.safeKey // until Save As links it
	w.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
	defer cancel()

	var err error
	if cursorOnly {
		var found bool
		if found, err = w.opts.DB.SaveCursor(ctx, tab.ID, tab.CursorLine, tab.CursorCol); err == nil && !found {
			cursorOnly = false // first save of this tab: write it whole
		}
	}

	if !cursorOnly && err == nil {
		err = w.opts.DB.SaveTab(ctx, w.rowFileState(tab, onDisk, baseHash, safe))
		if err == nil && w.opts.TabID == "" {
			err = w.opts.DB.SetMeta(ctx, activeTabKey, tab.ID)
		}
	}

	w.mu.Lock()
	w.saveErr = err
	w.saveCount++
	w.mu.Unlock()

	if err != nil {
		w.opts.Logger.Warn("workspace autosave failed", "err", err)
	}

	return errors.Join(saveErr, err)
}

// Saves reports how many autosaves ran and the last error (tests, smoke).
func (w *Workspace) Saves() (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.saveCount, w.saveErr
}

// Dirty reports whether the text differs from the linked file (or, for an
// unlinked tab, whether it has any text worth keeping).
func (w *Workspace) Dirty() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.dirtyLocked()
}

func (w *Workspace) dirtyLocked() bool {
	if w.draft != nil {
		return false // never saved; Materialize creates its file
	}

	if w.tab.File == "" {
		return strings.TrimSpace(w.tab.SQL) != "" && w.tab.SQL != w.opts.InitialSQL
	}

	return strings.TrimRight(w.tab.SQL, "\n") != strings.TrimRight(w.fileText, "\n")
}

// Title is the tab title: "workbook / query" plus an edited marker.
func (w *Workspace) Title() string {
	group, name := w.Heading()
	if w.Unsaved() {
		name += editedMarker
	}

	if group == "" {
		return name
	}

	return group + " / " + name
}

// editedMarker follows the name of a document with unsaved edits, as
// NSDocument titles do.
const editedMarker = " — Edited"

// Unsaved reports whether the open query file has edits not written to
// it yet (the window's edited dot). Unlinked text has no file to save.
func (w *Workspace) Unsaved() bool { return w.Dirty() && w.Tab().File != "" }

// Autosaves reports whether the open file saves itself after edits
// (Flush, Switch, a late edit). Only Save writes any other file.
func (w *Workspace) Autosaves() bool {
	w.mu.Lock()
	path := w.tab.File
	manual := w.recovered || w.changedOnDisk || w.writeFailed
	w.mu.Unlock()
	return !manual && w.savesItself(path)
}

// savesItself is the one rule for which files bqui writes on its own: a
// query of the open library, reached without a symbolic link, that is
// not read-only. A file opened from elsewhere (the command line, Finder,
// Open…), through a link, or read-only saves only with Save; so does
// every file without a library. It checks the file at each decision; the
// editor's lock (Access) is a snapshot of the same rule.
func (w *Workspace) savesItself(path string) bool {
	if w.opts.Library == nil || path == "" {
		return false
	}

	if _, ok := w.opts.Library.Holds(path); !ok {
		return false
	}

	return !store.ReadOnly(path)
}

// RevertToFile sets the open file's text back to what the file holds:
// the user chose Don't Save and the window goes away (the last window's
// close, the quit), or Discard Edits on a read-only file, which locks it
// again. The tab row then stores the file's text, so the declined edits
// do not come back at the next launch.
func (w *Workspace) RevertToFile() {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.tab.File == "" || w.draft != nil {
		return
	}

	w.tab.SQL = w.fileText
	w.changedOnDisk, w.baseHash, w.recovered, w.writeFailed = false, "", false, false
	w.access.Locked = w.access.ReadOnly
	w.scheduleLocked()
}

// Access is whether the editor may change the open file.
type Access struct {
	ReadOnly bool // bqui may not write the file (store.WriteDenied)
	Folder   bool // ReadOnly because of the file's folder
	// Locked: ReadOnly and the text is the file's, so the editor takes
	// no edits; Save As makes an editable copy. A read-only file with
	// unsaved edits (restored, or made before it turned read-only)
	// stays unlocked until Save As or a discard.
	Locked bool
}

// Access is the open file's access as last checked: when it opened,
// saved, or by RecordAccess. It is zero while a draft or unlinked text
// shows.
func (w *Workspace) Access() Access {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.draft != nil || w.tab.File == "" {
		return Access{}
	}

	return w.access
}

// RecordAccess applies a write-access check of path (store.WriteDenied,
// run off the main thread) made while doc showed. It is ignored when
// another document or file shows by now. It may lock a clean file and
// unlocks a writable one; changed reports whether Access changed.
func (w *Workspace) RecordAccess(doc, path string, denied *store.ReadOnlyError) (changed bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.docKeyLocked() != doc || w.tab.File != path || w.draft != nil {
		return false
	}

	old := w.access
	w.setAccessLocked(denied)

	return w.access != old
}

// setAccessLocked records a check's answer; the file locks when it is
// read-only and holds no unsaved edits.
func (w *Workspace) setAccessLocked(denied *store.ReadOnlyError) {
	w.access = Access{ReadOnly: denied != nil, Folder: denied != nil && denied.Folder}
	w.access.Locked = w.access.ReadOnly && !w.dirtyLocked()
}

// DocTitle is how a window names its document.
type DocTitle struct {
	// Title is the query's name: the library query's or the draft's,
	// the file's title for a linked file, else "Untitled".
	// A file that only ⌘S saves (no autosave) carries the edited marker
	// while it has unsaved edits.
	Title string
	// Subtitle is the query's or the draft's workbook, and "" otherwise. The Window menu shows it after the title, which
	// tells apart the Untitled-1 of two workbooks.
	Subtitle string
	// Edited is Unsaved (the close button's dot).
	Edited bool
	// Draft is true while the document is a draft (Open Job): the window
	// shows its title in italics.
	Draft bool
}

// DocTitle returns the window title of the open document. A file that
// autosaves shows its edits by the dot alone: the save comes within
// seconds, and a text marker would flicker.
func (w *Workspace) DocTitle() DocTitle {
	group, name := w.Heading()
	_, draft := w.Draft()
	d := DocTitle{Title: name, Subtitle: group, Edited: w.Unsaved(), Draft: draft}

	if d.Edited && !w.Autosaves() {
		d.Title += editedMarker
	}

	return d
}

// Heading names the open document: name is the query (the window title)
// and group its workbook (the subtitle), a draft's included. group is "" for a
// file outside the library. Neither carries the edited marker.
func (w *Workspace) Heading() (group, name string) {
	t := w.Tab()

	name = t.Title
	if t.File == "" {
		name = "Untitled"
	}

	if q, ok := w.libraryQuery(t.File); ok {
		group, name = q.Workbook, q.DisplayTitle()
	}

	if d, ok := w.Draft(); ok {
		group, name = d.Workbook, d.Name
	}

	return group, name
}

// New starts an empty, unlinked query (the session is kept).
func (w *Workspace) New() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.leaveLocked()
	w.clearDraftLocked()
	w.tab.SQL, w.tab.File, w.tab.Title, w.tab.CursorLine, w.tab.CursorCol = "", "", "Untitled", 0, 0
	w.tab.LastJob = ""
	w.fileText, w.fileID = "", ""
	w.changedOnDisk, w.baseHash = false, ""
	w.scheduleLocked()
}

func (w *Workspace) queryIdentity(path, id string) string {
	if id == "" {
		id = w.opts.Sidecars.IDOf(path)
	}

	if id == "" {
		var ierr error
		if id, ierr = resolveIdentity(w.opts.DB, path); ierr != nil {
			w.opts.Logger.Warn("recording the query's local ID failed; using one for this session", "path", path, "err", ierr)

			if id == "" {
				id = store.NewID()
			}
		}
	}

	return id
}

// Open loads a saved query into the tab and returns its SQL. Plain .sql files
// without a /* bqui id = ... */ header are never modified on disk; their stable
// identity is recorded locally in SQLite (or kept in memory for this session).
func (w *Workspace) Open(path string) (string, error) {
	q, body, err := w.readQuery(path)
	if err != nil {
		return "", err
	}

	denied := store.WriteDenied(path)

	id := w.queryIdentity(path, q.ID)

	w.mu.Lock()
	defer w.mu.Unlock()

	title := q.Title
	if lq, ok := w.libraryQuery(path); ok {
		title = lq.DisplayTitle()
	}

	w.leaveLocked()
	w.clearDraftLocked()
	w.tab.SQL, w.tab.File, w.tab.Title, w.tab.CursorLine, w.tab.CursorCol = body, path, title, 0, 0
	w.tab.LastJob = ""
	w.fileText, w.fileID = body, id
	w.setAccessLocked(denied)
	w.changedOnDisk, w.baseHash = false, ""
	w.opts.Sidecars.Bind(id, path)
	w.scheduleLocked()

	return body, nil
}

// Save writes the tab to its linked file, keeping the file's metadata.
// When TrimTrailingWhitespace is enabled it strips trailing spaces and tabs
// from each line before writing and updates the tab text once the write
// succeeds.
func (w *Workspace) Save() error {
	return w.saveTab(false, false)
}

// SaveAnyway replaces a newer version after explicit confirmation.
func (w *Workspace) SaveAnyway() error {
	return w.saveTab(false, true)
}

// AutosaveNow writes pending edits only for files that save themselves.
func (w *Workspace) AutosaveNow() error {
	return w.saveTab(true, false)
}

// Bound the lock table even when a session opens many paths. Sibling windows
// serialize the comparison and replacement for the same file.
var (
	queryWrites [64]sync.Mutex
	querySeed   = maphash.MakeSeed()
)

func lockQueryWrite(path string) func() {
	key := strings.ToLower(store.CanonicalPath(path))
	mu := &queryWrites[maphash.String(querySeed, key)%uint64(len(queryWrites))]
	mu.Lock()
	return mu.Unlock
}

// saveMetadata preserves current headers while checking that the file text
// is still the one the editor started from. An absent file can be recreated.
// A present but unreadable file must never be replaced.
func (w *Workspace) saveMetadata(t store.Tab, base string, overwrite bool) (store.SavedQuery, error) {
	meta, body, err := w.readQuery(t.File)
	if errors.Is(err, fs.ErrNotExist) {
		return store.SavedQuery{Path: t.File, Title: t.Title}, nil
	}
	if err != nil {
		return store.SavedQuery{}, err
	}

	if !overwrite && strings.TrimRight(body, "\n") != strings.TrimRight(base, "\n") {
		w.mu.Lock()
		if w.tab.File == t.File {
			w.changedOnDisk = true
		}
		w.mu.Unlock()

		return store.SavedQuery{}, &FileChangedError{File: t.File}
	}

	meta.Path = t.File
	return meta, nil
}

func lockQueryRelease(path string) func() {
	unlock := lockQueryWrite(path)
	released := false

	return func() {
		if !released {
			released = true
			unlock()
		}
	}
}

func (w *Workspace) saveTab(auto, overwrite bool) error {
	path := w.Tab().File
	if path == "" {
		if auto {
			return nil
		}
		return ErrNoFile
	}
	release := lockQueryRelease(path)
	defer release()

	w.mu.Lock()
	t, base, trim := w.tab, w.fileText, !auto && w.trimTrailing
	skip := auto && (w.recovered || w.changedOnDisk || w.writeFailed || !w.dirtyLocked())
	w.mu.Unlock()

	if t.File != path || skip || auto && !w.savesItself(path) {
		return nil
	}
	meta, err := w.saveMetadata(t, base, overwrite)
	if err != nil {
		w.noteSaveTabError(err, auto, false, t.File, t.SQL)

		return err
	}

	sql := t.SQL
	if trim {
		sql = TrimTrailingSpaces(sql)
	}

	err = w.write(meta, sql, t.SQL, t.File, release)
	if err != nil {
		w.noteSaveTabError(err, auto, true, t.File, t.SQL)
	}

	return err
}

func (w *Workspace) noteSaveTabError(err error, auto, fromWrite bool, file, sql string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.tab.File != file || w.draft != nil {
		return
	}

	if auto && w.tab.SQL == sql && shouldLatchWriteFailed(err, fromWrite, file) {
		w.writeFailed = true
	}

	// A Save that found the file read-only updates the window's note.
	if ro, ok := errors.AsType[*store.ReadOnlyError](err); ok {
		w.access.ReadOnly, w.access.Folder = true, ro.Folder
	}
}

func shouldLatchWriteFailed(err error, fromWrite bool, file string) bool {
	if fromWrite {
		return true
	}

	if errors.Is(err, fsbound.ErrTooLarge) || errors.Is(err, fs.ErrPermission) {
		return true
	}

	return strings.HasPrefix(err.Error(), "store: "+filepath.Base(file)+" header: ")
}

// SaveAs writes the tab to a new file and links it. An empty title derives
// one from the file name. When TrimTrailingWhitespace is enabled it strips
// trailing spaces and tabs from each line before writing.
func (w *Workspace) SaveAs(path, title, project string) error {
	release := lockQueryRelease(path)
	defer release()

	if title == "" {
		title = store.DefaultQueryTitle(path)
		if lib := w.Library(); lib != nil {
			title = lib.DefaultQueryTitle(path)
		}
	}

	t := w.Tab()

	// The path may be in the library: its cached listings are stale.
	if lib := w.Library(); lib != nil {
		defer lib.Invalidate()
	}

	sql := t.SQL
	if w.TrimTrailingWhitespace() {
		sql = TrimTrailingSpaces(sql)
	}

	id, err := store.QueryID(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return w.write(store.SavedQuery{Path: path, Title: title, Project: project, ID: id}, sql, t.SQL, t.File, release)
}

// write writes sql to q.Path and links the tab to it, unless the tab left
// from (the file it showed when the save began) meanwhile. When sql differs
// from origSQL (trimmed on save) and the tab still holds origSQL, the tab's
// SQL is updated alongside fileText so the document stays clean. The autosave
// writes on the timer goroutine while the main thread may switch to
// another query: linking that query's text to this file would make the
// next save overwrite this file with it.
func (w *Workspace) write(q store.SavedQuery, sql, origSQL, from string, release func()) error {
	if err := w.writeQuery(q, sql); err != nil {
		return err
	}

	if from != q.Path {
		if lib := w.Library(); lib != nil {
			lib.Invalidate()
		}
	}

	if w.afterWrite != nil {
		w.afterWrite()
	}

	title := q.Title
	if lq, ok := w.libraryQuery(q.Path); ok {
		title = lq.DisplayTitle()
	}

	var destinationID string
	if from != q.Path {
		destinationID = w.queryIdentity(q.Path, q.ID)
	}
	w.mu.Lock()
	if w.tab.File != from || w.draft != nil {
		w.mu.Unlock()
		release()

		return nil // the file holds sql; the tab shows another document
	}

	if sql != origSQL && w.tab.SQL == origSQL {
		w.tab.SQL = sql
	}

	if destinationID != "" {
		w.fileID = destinationID
		w.tab.LastJob = ""
		w.opts.Sidecars.Bind(destinationID, q.Path)
	}
	w.recovered, w.writeFailed = false, false
	w.tab.File, w.tab.Title, w.fileText = q.Path, title, sql
	w.access = Access{} // the write proved the file and its folder writable
	w.changedOnDisk, w.baseHash = false, ""
	w.scheduleLocked()
	done := w.onWrite
	w.mu.Unlock()
	release()

	if done != nil {
		done()
	}

	return nil
}

// SavedQueries lists the saved-queries folder.
func (w *Workspace) SavedQueries() ([]store.SavedQuery, error) {
	if w.opts.QueriesDir == "" {
		return nil, nil
	}

	return store.ListQueries(w.opts.QueriesDir)
}

// SessionMode reports whether runs join a BigQuery session, and its ID.
func (w *Workspace) SessionMode() (on bool, id string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.tab.SessionMode, w.tab.SessionID
}

// SetSessionMode turns session mode on or off; turning it off forgets the
// session (EndSessionSQL aborts it server-side).
func (w *Workspace) SetSessionMode(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	wasOn := w.tab.SessionMode
	w.tab.SessionMode = on
	if !on {
		w.tab.SessionID = ""
		w.sessionAt = time.Now()
	} else if !wasOn {
		w.sessionAt = time.Now()
	}

	w.scheduleLocked()
}

// EndSessionSQL aborts the current BigQuery session.
const EndSessionSQL = "CALL BQ.ABORT_SESSION();"

// Prepare applies session mode to a query request.
func (w *Workspace) Prepare(req *bq.QueryRequest) {
	on, id := w.SessionMode()
	if !on {
		return
	}

	if id != "" {
		req.SessionID = id
	} else {
		req.CreateSession = true
	}
}

// Finished records a completed run: it keeps a new session ID, the last
// job, and appends to the local run history under fileID (the query file
// open when the run started; "" for none).
func (w *Workspace) Finished(snap RunSnapshot, project, fileID string) {
	if snap.Kind != RunKindQuery || snap.LoadsRows {
		return
	}

	w.mu.Lock()
	// The session belongs to the window, whichever query it shows now: a
	// run that created it, started before a switch, still names the
	// session the next run joins. A run that joined a session names one
	// the window has already.
	if snap.CreatedSession && snap.Result != nil && snap.Result.SessionID != "" && w.tab.SessionMode &&
		(w.sessionAt.IsZero() || !snap.Started.Before(w.sessionAt)) {
		w.tab.SessionID = snap.Result.SessionID
		w.scheduleLocked()
	}

	sameDoc := w.draft == nil && fileID == w.fileID
	if sameDoc {
		// A server sort's or derived-column's job is not the query's last job (LatestQueryRun).
		if snap.Job != nil && !IsResort(snap.SQL) && !IsDerive(snap.SQL) {
			w.tab.LastJob = snap.Job.Project + ":" + snap.Job.Location + "." + snap.Job.JobID
		}

		w.scheduleLocked()
	}
	w.mu.Unlock()

	if w.runs == nil {
		return
	}

	r := store.Run{
		Started: snap.Started, Project: project, SQL: snap.SQL, State: snap.State.String(), Elapsed: snap.Elapsed,
		FileID: fileID, FilePath: w.opts.Sidecars.PathOf(fileID),
	}
	if snap.Job != nil {
		r.JobID, r.Location, r.Project = snap.Job.JobID, snap.Job.Location, snap.Job.Project
	}

	if snap.JobDetails != nil {
		r.User = snap.JobDetails.UserEmail
		r.Script = IsScriptJob(snap.JobDetails)
	}

	if snap.Grid != nil {
		r.Rows, _, _ = snap.Grid.Size()
	}

	if snap.Result != nil {
		r.Bytes = snap.Result.BytesProc
	}

	r.SlotMs = snapshotSlotMs(snap)

	if snap.Err != nil {
		r.Error = snap.Err.Error()
	}

	w.runs.enqueue(runOp{run: r, runID: snap.ID})
}

// LateJob records in history the job BigQuery named for a run after it
// ended (Run.Cancel; RunnerOptions.OnLateJob): the run's entry, recorded
// by Finished without a job, gets the job's ID; no entry is added.
func (w *Workspace) LateJob(snap RunSnapshot) {
	if w.runs == nil || snap.Job == nil || snap.Kind != RunKindQuery || snap.LoadsRows {
		return
	}

	w.runs.enqueue(runOp{setJob: true, runID: snap.ID, run: store.Run{
		JobID: snap.Job.JobID, Location: snap.Job.Location, Project: snap.Job.Project,
	}})
}

// FinishRuns waits up to d for queued run history writes at quit and logs
// a warning if any remain pending.
func (w *Workspace) FinishRuns(d time.Duration) {
	writers := w.opts.Sidecars.allRunWriters()
	if w.runs != nil && !slices.Contains(writers, w.runs) {
		writers = append(writers, w.runs)
	}

	if len(writers) == 0 {
		return
	}

	deadline := time.Now().Add(d)
	pending := 0

	for _, rw := range writers {
		if !rw.wait(max(0, time.Until(deadline))) {
			rw.mu.Lock()
			pending += len(rw.queue)
			rw.mu.Unlock()
		}
	}

	if pending > 0 {
		w.opts.Logger.Warn("run history writes still pending at quit; they are dropped", "pending", pending)
	}
}

const maxPendingRuns = 64

type runWriter struct {
	db  *store.DB
	log *slog.Logger

	mu    sync.Mutex
	queue []runOp
	done  chan struct{}
	// entries maps the newest recorded runs' IDs to their history
	// entries, oldest first in order (at most maxTrackedRuns), under mu.
	entries map[int]int64
	order   []int
}

// runOp is one queued history write: run to record, or (setJob) the late
// job of the run recorded before it under the same runID (the run's
// RunSnapshot.ID), which finds its entry (store.DB.SetRunJob).
type runOp struct {
	run    store.Run
	runID  int
	setJob bool
}

// maxTrackedRuns bounds the entries a runWriter remembers for late jobs:
// a late job comes seconds after its run, far fewer runs than this later.
const maxTrackedRuns = 64

func newRunWriter(db *store.DB, log *slog.Logger) *runWriter {
	if db == nil {
		return nil
	}

	return &runWriter{db: db, log: log}
}

func (rw *runWriter) enqueue(op runOp) {
	rw.mu.Lock()
	if len(rw.queue) >= maxPendingRuns {
		rw.queue = rw.queue[1:]
		rw.log.Warn("run history backlog full; dropping oldest record", "limit", maxPendingRuns)
	}

	rw.queue = append(rw.queue, op)
	if rw.done == nil {
		rw.done = make(chan struct{})
		go rw.drain(rw.done)
	}
	rw.mu.Unlock()
}

func (rw *runWriter) drain(done chan struct{}) {
	for {
		rw.mu.Lock()
		if len(rw.queue) == 0 {
			rw.done = nil
			rw.mu.Unlock()
			close(done)

			return
		}

		op := rw.queue[0]
		rw.queue = rw.queue[1:]
		rw.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		if err := rw.write(ctx, op); err != nil {
			rw.log.Warn("recording run failed", "err", err)
		}
		cancel()
	}
}

// write records op's run and remembers its entry, or gives the entry of
// the run recorded under op.runID its late job.
func (rw *runWriter) write(ctx context.Context, op runOp) error {
	if op.setJob {
		rw.mu.Lock()
		id, ok := rw.entries[op.runID]
		delete(rw.entries, op.runID)
		rw.mu.Unlock()

		if !ok {
			return nil
		}

		return rw.db.SetRunJob(ctx, id, op.run)
	}

	id, err := rw.db.RecordRunID(ctx, op.run)
	if err != nil {
		return err
	}

	rw.mu.Lock()
	if rw.entries == nil {
		rw.entries = map[int]int64{}
	}

	rw.entries[op.runID] = id
	rw.order = append(rw.order, op.runID)

	if len(rw.order) > maxTrackedRuns {
		delete(rw.entries, rw.order[0])
		rw.order = rw.order[1:]
	}
	rw.mu.Unlock()

	return nil
}

func (rw *runWriter) wait(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		rw.mu.Lock()
		done := rw.done
		rw.mu.Unlock()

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

// RunUser is the account bqui last ran BigQuery as: the newest recorded
// run's (store.DB.RunUser), "" when no run names one.
func (w *Workspace) RunUser(ctx context.Context) (string, error) {
	if w.opts.DB == nil {
		return "", nil
	}

	return w.opts.DB.RunUser(ctx)
}

// SearchRuns searches local run history (newest first).
func (w *Workspace) SearchRuns(ctx context.Context, query string) ([]store.Run, error) {
	if w.opts.DB == nil {
		return nil, nil
	}

	return w.opts.DB.SearchRuns(ctx, query, searchRunLimit)
}

// String describes the workspace for logs.
func (w *Workspace) String() string {
	t := w.Tab()

	return fmt.Sprintf("tab %s (%s, %d bytes)", t.ID, t.File, len(t.SQL))
}

// ApplyPreferences sets the location and default dataset on a query request
// (explicit request values win). The byte limit comes from the query's
// configuration (ApplyConfig).
func ApplyPreferences(p store.Preferences, req *bq.QueryRequest) {
	if req.Location == "" {
		req.Location = p.Location
	}

	if req.DefaultDataset == nil && p.DefaultDataset != "" {
		if ds, err := bq.ParseDatasetRef(p.DefaultDataset, ""); err == nil {
			req.DefaultDataset = &ds
		}
	}
}

func (w *Workspace) libraryQuery(path string) (store.Query, bool) {
	if w.opts.Library == nil || path == "" {
		return store.Query{}, false
	}

	return w.opts.Library.Find(path)
}

// OpenPickerReader gives a search window its own history reader. A workspace
// without persistence has no local runs or snapshots.
func (w *Workspace) OpenPickerReader(ctx context.Context) (*store.PickerReader, error) {
	if w.opts.DB == nil {
		return nil, errors.New("local run and snapshot history unavailable")
	}
	return w.opts.DB.OpenPickerReader(ctx)
}
