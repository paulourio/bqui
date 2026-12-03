package app

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

// ErrNoSQL reports blank SQL where a query needs some.
var ErrNoSQL = errors.New("there is no SQL to open")

// QueryOfName names the query that opens the SQL of a job or an object:
// "Query of <id>", with the ID made fit for a file name (fileNameID), or
// "Query of SQL" for a blank ID. The name always passes store.ValidName.
func QueryOfName(id string) string {
	id = strings.TrimSpace(fileNameID(id))
	if id == "" {
		id = "SQL"
	}

	return "Query of " + id
}

// CheckQuerySQL checks SQL before it goes into a new query file: blank
// SQL fails with ErrNoSQL, and SQL over store.MaxNewQueryTextBytes (the
// 16 MiB query file limit less the file's header, so the new query can be
// opened) with an error wrapping fsbound.ErrTooLarge.
func CheckQuerySQL(sql string) (string, error) {
	if strings.TrimSpace(sql) == "" {
		return "", ErrNoSQL
	}

	if len(sql) > store.MaxNewQueryTextBytes {
		return "", fmt.Errorf("the SQL is over the %d MiB query limit: %w", store.MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	return sql, nil
}

// NewNamedQuery creates name (with -2, -3, … when taken) holding sql in a
// workbook and opens it, saving the open query first as NewQuery does.
// When the new query cannot be opened, its file is removed.
func (w *Workspace) NewNamedQuery(workbook, name, sql string) (store.Query, error) {
	lib := w.Library()
	if lib == nil {
		return store.Query{}, errors.New("no library")
	}

	q, err := lib.CreateNamedQuery(workbook, name, sql)
	if err != nil {
		return q, err
	}

	if _, err := w.Switch(q.Path); err != nil {
		if cur, ok := w.CurrentQuery(); !ok || cur.Path != q.Path {
			_ = os.Remove(q.Path) // never opened: do not leave it behind
			lib.Invalidate()
		}

		return store.Query{}, err
	}

	return q, nil
}
