package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

// Run Again places a job's SQL: in the open query when its text matches,
// else in the first library query whose text matches, else in a new
// workbook named after the job.

// ErrNoJobSQL reports a job without query SQL (load, copy and extract
// jobs, or a job not loaded).
var ErrNoJobSQL = errors.New("the job has no SQL to run")

// maxRunAgainIDBytes caps the ID in a new workbook's or query's name, so
// the name and a "-N" suffix stay within the 255-byte file name limit.
const maxRunAgainIDBytes = 200

// SameRunSQL reports whether running text would send the same SQL as a job
// that ran sql. Run sends the editor's text with leading and trailing
// whitespace trimmed (TrimRun), so the comparison ignores exactly that:
// whitespace inside the text, comments (such as the "-- From job" header
// Save Job SQL adds) and line endings (CRLF against LF) all count. Blank
// text never matches.
func SameRunSQL(text, sql string) bool {
	t := strings.TrimSpace(text)

	return t != "" && t == strings.TrimSpace(sql)
}

// JobRunSQL returns the SQL a query job ran, for running it again. It fails
// with ErrNoJobSQL when the job has none, and with an error wrapping
// fsbound.ErrTooLarge when it is over store.MaxNewQueryTextBytes, the most
// SQL a new query file holds alongside its ID header.
func JobRunSQL(j *bigquery.Job) (string, error) {
	if j == nil || j.Configuration == nil || j.Configuration.Query == nil {
		return "", ErrNoJobSQL
	}

	return CheckRunSQL(j.Configuration.Query.Query)
}

// CheckRunSQL checks SQL taken from a job or a run before Run Again places
// it, with the errors of JobRunSQL.
func CheckRunSQL(sql string) (string, error) {
	if strings.TrimSpace(sql) == "" {
		return "", ErrNoJobSQL
	}

	if len(sql) > store.MaxNewQueryTextBytes {
		return "", fmt.Errorf("the job's SQL is over the %d MiB query limit: %w", store.MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	return sql, nil
}

// RunAgainWorkbookName names the workbook Run Again creates for a job whose
// SQL is in no query: "New run of <job id>", with the ID made fit for a
// file name by fileNameID.
func RunAgainWorkbookName(jobID string) string {
	return strings.TrimSpace("New run of " + fileNameID(jobID))
}

// fileNameID is id with the characters a file name cannot hold replaced
// by "-" and cut to maxRunAgainIDBytes on a rune boundary, so a name built
// on it and a "-N" suffix stay within the 255-byte file name limit.
func fileNameID(id string) string {
	id = strings.Map(func(r rune) rune {
		if r == '/' || r == ':' || r == 0 {
			return '-'
		}

		return r
	}, strings.TrimSpace(id))

	if len(id) > maxRunAgainIDBytes {
		cut := maxRunAgainIDBytes
		for cut > 0 && !utf8.RuneStart(id[cut]) {
			cut--
		}

		id = id[:cut]
	}

	return id
}

// OpenMatches reports whether the open query's text would run sql. A job
// document is never a match: Run Again then looks for a real query.
func (w *Workspace) OpenMatches(sql string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.jobDoc == nil && SameRunSQL(w.tab.SQL, sql)
}

// FindQueryWithSQL looks in the library for a query whose text would run
// sql, within lim. It skips the open query, whose file may be older than
// the editor's text (OpenMatches covers it). Without a library it finds
// nothing. It reads files, so call it off the main thread.
func (w *Workspace) FindQueryWithSQL(ctx context.Context, sql string, lim store.FindLimits) (store.FindResult, error) {
	lib := w.Library()
	if lib == nil {
		return store.FindResult{}, nil
	}

	w.mu.Lock()
	skip := w.tab.File
	w.mu.Unlock()

	return lib.FindQuery(ctx, lim, skip, int64(len(strings.TrimSpace(sql))), func(body string) bool {
		return SameRunSQL(body, sql)
	})
}

// NewRunQuery creates the workbook RunAgainWorkbookName(jobID) (with -2,
// -3, … when taken) holding one query with sql, and opens it. It writes
// and reads back sql (at most store.MaxNewQueryTextBytes, so the file with
// its ID header fits within store.MaxQueryBytes). When creating or opening
// the query fails, the new query file and workbook are removed.
func (w *Workspace) NewRunQuery(jobID, sql string, now time.Time) (store.Query, error) {
	lib := w.Library()
	if lib == nil {
		return store.Query{}, errors.New("no library")
	}

	if len(sql) > store.MaxNewQueryTextBytes {
		return store.Query{}, fmt.Errorf("the job's SQL is over the %d MiB query limit: %w", store.MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	wb, err := lib.CreateWorkbook(RunAgainWorkbookName(jobID), now)
	if err != nil {
		return store.Query{}, err
	}

	q, err := lib.CreateQuery(wb.Name, sql)
	if err != nil {
		_ = os.Remove(wb.Path) // still empty: do not leave it behind
		lib.Invalidate()

		return store.Query{}, err
	}

	if _, err = w.Switch(q.Path); err != nil {
		_ = os.Remove(q.Path)
		_ = os.Remove(wb.Path)
		lib.Invalidate()

		return store.Query{}, err
	}

	return q, nil
}
