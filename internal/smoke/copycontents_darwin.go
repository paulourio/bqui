//go:build darwin

package smoke

import (
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

// copyContentsResult captures the query menu's Copy Contents: another
// query's file body, and the open query's unsaved editor text.
type copyContentsResult struct {
	Other, OtherWant string
	Open, OpenWant   string
	HasMarker        bool // the open query's copy has the typed marker
	Err              string
}

// runQueryMenuItem runs the item titled title of path's context menu.
func runQueryMenuItem(s *ui.Shell, path, title string) bool {
	for _, it := range s.Workbooks.QueryMenu(path) {
		if it.Title == title && it.Run != nil {
			it.Run()

			return true
		}
	}

	return false
}

func copyContentsFlow(s *ui.Shell) copyContentsResult {
	var r copyContentsResult

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no open query"

		return r
	}

	var other string

	for _, name := range s.Workbooks.Queries(q.Workbook) {
		if p := filepath.Join(filepath.Dir(q.Path), name+".sql"); p != q.Path {
			other = p

			break
		}
	}

	if other == "" {
		r.Err = "no other query"

		return r
	}

	// Give the other query a body (new queries are empty).
	if err := setQueryBody(other, "SELECT 'other contents'\n"); err != nil {
		r.Err = err.Error()

		return r
	}

	_, body, err := store.ReadQuery(other)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	r.OtherWant = body

	onMain(func() {
		appkit.CopyToPasteboard("")

		if !runQueryMenuItem(s, other, "Copy Contents") {
			r.Err = "no Copy Contents item"
		}

		r.Other = appkit.PasteboardString()
	})

	// The open query copies what the editor shows, including keystrokes
	// still in the autosave debounce.
	const marker = "-- copy contents marker"

	onMain(func() {
		appkit.CopyToPasteboard("")
		s.Editor.InsertText(marker)
		runQueryMenuItem(s, q.Path, "Copy Contents")
	})
	waitMain(loadTimeout, func() bool { return appkit.PasteboardString() != "" })
	onMain(func() {
		r.Open, r.OpenWant = appkit.PasteboardString(), s.Workspace.Tab().SQL
		r.HasMarker = strings.Contains(r.Open, marker)
	})

	return r
}

// setQueryBody replaces a query file's SQL, keeping its header.
func setQueryBody(path, sql string) error {
	q, _, err := store.ReadQuery(path)
	if err != nil {
		return err
	}

	return store.WriteQuery(q, sql)
}

func copyContentsChecks(rep *Report, r copyContentsResult) {
	rep.check("workbooks-copy-contents", r.Err == "" && r.Other == r.OtherWant && strings.Contains(r.Other, "other contents") &&
		!strings.Contains(r.Other, "/* bqui") && r.HasMarker && r.Open == r.OpenWant,
		"other query copied %q (want %q); open query copied %q (marker %v, editor text %q) %s",
		firstLines(r.Other, 2), firstLines(r.OtherWant, 2), firstLines(r.Open, 2), r.HasMarker, firstLines(r.OpenWant, 2), r.Err)
}
