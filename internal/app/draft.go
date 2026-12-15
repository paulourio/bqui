package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// ErrNoDraft is returned when no draft is open.
var ErrNoDraft = errors.New("app: no draft is open")

// Draft is a job's SQL shown as a query that does not exist yet (M20,
// Open Job, docs/job-copy.md). The first edit, Save or Run creates it
// (Workspace.Materialize); leaving it untouched drops it.
type Draft struct {
	// Job is the job the SQL came from.
	Job bq.JobRef
	// Workbook is the workbook the query goes into.
	Workbook string
	// Placeholder is true while Workbook does not exist: it is created
	// with the query.
	Placeholder bool
	// Name is the query's name, free in Workbook when the draft opened.
	Name string
	// ID is the query file's stable ID, picked when the draft opens. It
	// is the draft's document key, so the editor's document keeps its key
	// (and its undo) when the file is created.
	ID string
	// Path is the file the query will be, the draft's document path.
	Path string
}

// CopyOfName names the query a draft of job id becomes: "Copy of <id>",
// with the ID made fit for a file name (fileNameID), or "Copy of job" for
// a blank ID. The name always passes store.ValidName.
func CopyOfName(id string) string {
	id = strings.TrimSpace(fileNameID(id))
	if id == "" {
		id = "job"
	}

	return "Copy of " + id
}

// OpenDraft shows a job's SQL as a draft of the query "Copy of <job>" in
// workbook ("" or a workbook that does not exist: a placeholder, created
// with the query). The open query is saved first. A draft is never
// autosaved or persisted, so relaunching restores the query shown before
// it. Blank SQL, SQL over the query limit (CheckQuerySQL) and a missing
// library fail and leave the open document as it was.
func (w *Workspace) OpenDraft(ref bq.JobRef, workbook, sql string, now time.Time) error {
	sql, err := CheckQuerySQL(sql)
	if err != nil {
		return err
	}

	lib := w.Library()
	if lib == nil {
		return errors.New("app: no library")
	}

	d := Draft{Job: ref, Workbook: workbook, ID: store.NewID()}
	if d.Workbook == "" && lib.Managed {
		d.Workbook = lib.FreeWorkbookName(now)
	}

	d.Placeholder = d.Workbook != "" && !lib.WorkbookExists(d.Workbook)

	if d.Name, err = lib.FreeQueryName(d.Workbook, CopyOfName(ref.JobID)); err != nil {
		return err
	}

	d.Path = lib.NewQueryPath(d.Workbook, d.Name)

	if err := w.AutosaveNow(); err != nil {
		return err
	}

	if err := w.Flush(); err != nil {
		w.opts.Logger.Warn("flush before draft", "err", err)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.leaveLocked()
	w.clearDraftLocked()
	w.pending = false
	w.cursorOnly = false
	if w.timer != nil {
		w.timer.Stop()
	}

	w.draft, w.draftText = &d, sql
	w.tab.SQL, w.tab.File, w.tab.Title, w.tab.CursorLine, w.tab.CursorCol = sql, "", d.Name, 0, 0
	w.tab.LastJob = ""
	w.fileText, w.fileID = "", ""

	return nil
}

// Draft returns the open draft, if one is open.
func (w *Workspace) Draft() (Draft, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.draft == nil {
		return Draft{}, false
	}

	return *w.draft, true
}

// DraftChanged reports whether the open draft's text differs from the
// job's SQL it opened with (line endings at the end aside): the edit
// that turns it into a query.
func (w *Workspace) DraftChanged() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.draft != nil && strings.TrimRight(w.tab.SQL, "\n") != strings.TrimRight(w.draftText, "\n")
}

// Materialize turns the open draft into a library query holding the
// editor's text and links the tab to it, keeping the cursor and the
// document key. name ("": the draft's) is the query's name, with -2, -3,
// … when taken. A placeholder workbook is created first, unless one of
// that name appeared meanwhile. On failure the draft stays as it was, so
// the next edit, Save or Run tries again.
func (w *Workspace) Materialize(name string, now time.Time) (store.Query, error) {
	return w.materialize(name, now, false)
}

// MaterializeSave is Materialize triggered by an explicit Save: when
// TrimTrailingWhitespace is enabled it strips trailing spaces and tabs from
// each line before creating the file and updates the tab text on success.
func (w *Workspace) MaterializeSave(name string, now time.Time) (store.Query, error) {
	return w.materialize(name, now, w.TrimTrailingWhitespace())
}

func (w *Workspace) materialize(name string, now time.Time, trim bool) (store.Query, error) {
	w.mu.Lock()
	d, origText := w.draft, w.tab.SQL
	w.mu.Unlock()

	if d == nil {
		return store.Query{}, ErrNoDraft
	}

	lib := w.Library()
	if lib == nil {
		return store.Query{}, errors.New("app: no library")
	}

	if name == "" {
		name = d.Name
	}

	workbook := d.Workbook
	if workbook != "" && !lib.WorkbookExists(workbook) {
		wb, err := lib.CreateWorkbook(workbook, now)
		if err != nil {
			return store.Query{}, err
		}

		workbook = wb.Name
	}

	text := origText
	if trim {
		text = TrimTrailingSpaces(text)
	}

	q, err := lib.CreateNamedQuery(workbook, name, text)
	if err != nil {
		return store.Query{}, err
	}

	if w.opts.DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), dbTimeout)
		if berr := w.opts.DB.BindFileIdentity(ctx, q.Path, d.ID); berr != nil {
			w.opts.Logger.Warn("binding the draft's local ID failed", "path", q.Path, "err", berr)
		}
		cancel()
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.draft != d {
		return q, nil // another document opened meanwhile; the file stays
	}

	if text != origText && w.tab.SQL == origText {
		w.tab.SQL = text
	}

	w.draft, w.draftText = nil, ""
	w.tab.File, w.tab.Title = q.Path, q.DisplayTitle()
	w.fileText, w.fileID = text, d.ID
	w.opts.Sidecars.Bind(d.ID, q.Path)
	w.scheduleLocked()

	return q, nil
}

// EnsureDraftWorkbook creates the open draft's placeholder workbook (a
// new window or a new query needs it to exist). It does nothing without
// a draft or when the workbook exists.
func (w *Workspace) EnsureDraftWorkbook(now time.Time) error {
	w.mu.Lock()
	d := w.draft
	w.mu.Unlock()

	lib := w.Library()
	if d == nil || lib == nil || d.Workbook == "" || lib.WorkbookExists(d.Workbook) {
		return nil
	}

	wb, err := lib.CreateWorkbook(d.Workbook, now)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.draft == d {
		nd := *d
		nd.Workbook, nd.Placeholder = wb.Name, false
		nd.Path = lib.NewQueryPath(nd.Workbook, nd.Name)
		w.draft = &nd
	}

	return nil
}

// DiscardDraft drops the open draft without the dropped note and returns
// the path of the query shown before it ("" for none), which the caller
// opens next. The tab is left empty and unlinked until then.
func (w *Workspace) DiscardDraft() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.draft == nil {
		return ""
	}

	// prev is still the document shown before the draft (OpenDraft
	// recorded it); the draft's late reports must not land on what comes
	// next, so the unlinked tab gets a key of its own.
	path := w.prev.path
	w.shown++
	w.draft, w.draftText = nil, ""
	w.tab.SQL, w.tab.File, w.tab.Title, w.tab.CursorLine, w.tab.CursorCol = "", "", "Untitled", 0, 0
	w.tab.LastJob = ""

	if _, ok := w.libraryQuery(path); !ok {
		return ""
	}

	return path
}

// TakeDroppedDraft returns the name of a draft another document replaced
// since the last call ("" for none) and forgets it, so the window can
// say it was not kept.
func (w *Workspace) TakeDroppedDraft() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	name := w.dropped
	w.dropped = ""

	return name
}

// Workbook is the workbook of the open query or draft ("" for neither).
func (w *Workspace) Workbook() string {
	if d, ok := w.Draft(); ok {
		return d.Workbook
	}

	if q, ok := w.CurrentQuery(); ok {
		return q.Workbook
	}

	return ""
}

// clearDraftLocked drops the open draft, if any, as another document
// replaces it; TakeDroppedDraft then names it.
func (w *Workspace) clearDraftLocked() {
	if w.draft != nil {
		w.dropped = w.draft.Name
	}

	w.draft, w.draftText = nil, ""
}
