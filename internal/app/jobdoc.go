package app

import (
	"errors"
	"fmt"
	"os"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

// ErrNoJobDoc is returned when no job document is open.
var ErrNoJobDoc = errors.New("app: no job document is open")

// JobHistoryTitle titles job documents ("Job History / job_x").
const JobHistoryTitle = "Job History"

// OpenJobDoc shows a job's SQL as a read-only document. The open query is
// saved first; the job document itself is never autosaved or persisted, so
// relaunching restores the last real query.
func (w *Workspace) OpenJobDoc(ref bq.JobRef, sql string) error {
	if w.Tab().File != "" && w.Dirty() {
		if err := w.Save(); err != nil {
			return err
		}
	}

	if err := w.Flush(); err != nil {
		w.opts.Logger.Warn("flush before job document", "err", err)
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.leaveLocked()
	w.jobDoc = &ref
	w.tab.SQL, w.tab.File, w.tab.Title, w.tab.CursorLine, w.tab.CursorCol = sql, "", ref.JobID, 0, 0
	w.fileText, w.fileID = "", ""

	return nil
}

// JobDoc returns the job shown read-only, if a job document is open.
func (w *Workspace) JobDoc() (bq.JobRef, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.jobDoc == nil {
		return bq.JobRef{}, false
	}

	return *w.jobDoc, true
}

// SaveJobDocTo copies the job document's SQL into a new query in workbook
// and opens it (editable).
func (w *Workspace) SaveJobDocTo(workbook string) (store.Query, error) {
	ref, ok := w.JobDoc()
	if !ok {
		return store.Query{}, ErrNoJobDoc
	}

	lib := w.Library()
	if lib == nil {
		return store.Query{}, errors.New("app: no library")
	}

	text := "-- From job " + ref.JobID + "\n" + w.Tab().SQL
	if len(text) > store.MaxNewQueryTextBytes {
		return store.Query{}, fmt.Errorf("the job's SQL is over the %d MiB query limit: %w", store.MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	q, err := lib.CreateQuery(workbook, text)
	if err != nil {
		return q, err
	}

	if _, err = w.Open(q.Path); err != nil {
		_ = os.Remove(q.Path)
		lib.Invalidate()

		return store.Query{}, err
	}

	return q, nil
}

func (w *Workspace) clearJobDocLocked() { w.jobDoc = nil }
