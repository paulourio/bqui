//go:build darwin

package smoke

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/ui"
)

// copyResult captures the results grid's JSON copy items.
type copyResult struct {
	RowJSON, Indented, NDJSON    string
	HasRow, HasIndent, HasNDJSON bool
	Pasted                       string // after running Copy Row as Indented JSON from the menu
	Ran                          bool
}

// copyFlow reads what the results menu copies for the first rows of the
// current result, then runs Copy Row as Indented JSON, which builds the
// text off the main thread.
func copyFlow(s *ui.Shell) copyResult {
	var r copyResult

	onMain(func() {
		r.RowJSON, r.HasRow = s.Results.CopyText("Copy Row as JSON", 0, []int{0})
		r.Indented, r.HasIndent = s.Results.CopyText("Copy Row as Indented JSON", 0, []int{0})
		r.NDJSON, r.HasNDJSON = s.Results.CopyText("Copy Rows as NDJSON", 0, []int{0, 1})
		appkit.CopyToPasteboard("-smoke-marker-")
		r.Ran = s.Results.RunMenuItem("Copy Row as Indented JSON", 0)
	})

	if r.Ran && r.Indented != "" {
		waitMain(loadTimeout, func() bool { return appkit.PasteboardString() == r.Indented })
	}

	onMain(func() { r.Pasted = appkit.PasteboardString() })

	return r
}

func copyChecks(rep *Report, r copyResult) {
	var obj map[string]any

	oneLine := json.Unmarshal([]byte(r.RowJSON), &obj) == nil && !strings.Contains(r.RowJSON, "\n")
	rep.check("results-copy-row-json", r.HasRow && oneLine, "menu item %v, one-line object %v: %.60q", r.HasRow, oneLine, r.RowJSON)

	// The layout may keep a short row on one line: check that only
	// whitespace differs from the one-line copy.
	var squeezed bytes.Buffer

	laidOut := json.Compact(&squeezed, []byte(r.Indented)) == nil && squeezed.String() == r.RowJSON && r.RowJSON != ""
	rep.check("results-copy-row-indented-json", r.HasIndent && laidOut && r.Ran && r.Pasted == r.Indented,
		"menu item %v, laid-out row %v, ran %v, pasted %.40q", r.HasIndent, laidOut, r.Ran, r.Pasted)

	lines := strings.Split(strings.TrimSuffix(r.NDJSON, "\n"), "\n")
	compact := len(lines) == 2

	for _, l := range lines {
		compact = compact && json.Valid([]byte(l)) && !strings.Contains(l, "\n")
	}

	rep.check("results-copy-ndjson", r.HasNDJSON && compact, "menu item %v, %d compact lines: %.60q", r.HasNDJSON, len(lines), r.NDJSON)
}
