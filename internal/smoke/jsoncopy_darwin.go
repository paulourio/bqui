//go:build darwin

package smoke

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/ui"
)

// jsonCopyResult captures the JSON tab's copy items on the 5,000-row
// result.
type jsonCopyResult struct {
	Rows            int64
	AllLines        int
	CapLines        int
	CapMsg          string
	RowJSON, Indent string
}

// jsonPaste presets the pasteboard, runs fn on the main thread, waits for
// the copy job and returns the pasteboard and the status message.
func jsonPaste(s *ui.Shell, fn func()) (pasted, msg string) {
	onMain(func() {
		appkit.CopyToPasteboard(copyMarker)
		fn()
	})
	waitMain(loadTimeout, func() bool { return !s.Results.CopyBusy() })
	onMain(func() { pasted, msg = appkit.PasteboardString(), s.Message().Text })

	return pasted, msg
}

// jsonCopyFlow runs the JSON tab's Copy All as NDJSON, also under a
// lowered limit, and its two row copies, on the current 5,000-row result.
func jsonCopyFlow(s *ui.Shell) jsonCopyResult {
	var r jsonCopyResult

	onMain(func() { r.Rows = s.JSON.Rows() })

	all, _ := jsonPaste(s, func() { s.JSON.RunMenuItem("Copy All as NDJSON", -1) })
	r.AllLines = strings.Count(all, "\n")

	cut, msg := jsonPaste(s, func() {
		ui.SetCopyLimits(results.CopyLimits{Bytes: len(all) / 2})
		s.JSON.RunMenuItem("Copy All as NDJSON", -1)
	})
	r.CapLines, r.CapMsg = strings.Count(cut, "\n"), msg

	onMain(func() { ui.SetCopyLimits(results.CopyLimits{}) })

	r.RowJSON, _ = jsonPaste(s, func() { s.JSON.RunMenuItem("Copy Row as JSON", 0) })
	r.Indent, _ = jsonPaste(s, func() { s.JSON.RunMenuItem("Copy Row as Indented JSON", 0) })

	return r
}

func jsonCopyChecks(rep *Report, r jsonCopyResult) {
	rep.check("json-copy-all", r.Rows == 5000 && r.AllLines == 5000, "%d lines for %d rows", r.AllLines, r.Rows)
	rep.check("json-copy-all-cap",
		r.CapLines > 0 && r.CapLines < r.AllLines && strings.Contains(r.CapMsg, "Copied the first") && strings.Contains(r.CapMsg, "Export"),
		"%d of %d rows; status %q", r.CapLines, r.AllLines, r.CapMsg)

	var squeezed bytes.Buffer

	oneLine := json.Valid([]byte(r.RowJSON)) && !strings.Contains(r.RowJSON, "\n")
	same := json.Compact(&squeezed, []byte(r.Indent)) == nil && squeezed.String() == r.RowJSON
	rep.check("json-copy-row-forms", oneLine && same, "one line %v, indented compacts to it %v: %.40q", oneLine, same, r.RowJSON)
}
