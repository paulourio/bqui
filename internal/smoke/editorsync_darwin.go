//go:build darwin

package smoke

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/workload"
)

// Sizes for the editor-sync flow: the document typed into, and a paste
// large enough to cross the page's pending-edit cap (half the text).
const (
	editorSyncDocBytes   = 100 << 10
	editorSyncPasteBytes = 200 << 10
	// editorSyncDeltaMax bounds the change report of one typed character
	// in the 100 KB document: edits only, not the text.
	editorSyncDeltaMax = 1 << 10
	editorSyncLate     = "-- typed just before the switch"
)

// editorSyncResult captures Go's copy of the text (TextMirror) against
// the page's text after each kind of edit.
type editorSyncResult struct {
	Steps []syncStep

	// DeltaBytes and DeltaReports are the app:changed traffic of one
	// typed character.
	DeltaBytes, DeltaReports int64
	// FullOnSwitch counts full-text reports from the document switch to
	// the paste: one, the first edit after Go set the text.
	FullOnSwitch int
	// Resyncs counts reports that did not apply before ForgetMirror;
	// AfterForget counts them after it and one keystroke.
	Resyncs, AfterForget int
	ForgetMatch          bool

	LateFile string // the left query's file after a switch within 100 ms
	Late     bool

	Err string
}

// syncStep is one edit and whether Go's text matched the page's after it.
type syncStep struct {
	Name  string
	Match bool
	Page  int // UTF-8 length of the page's text
	Go    int // UTF-8 length of Go's text
}

func (s syncStep) String() string {
	return fmt.Sprintf("%s: match %v (page %d bytes, Go %d)", s.Name, s.Match, s.Page, s.Go)
}

// editorSyncFlow makes a workbook with two queries, fills the first with
// about 100 KB of SQL and edits it in every way that sends a different
// change report, comparing Go's text with the page's after each.
func editorSyncFlow(s *ui.Shell) editorSyncResult {
	var (
		r    editorSyncResult
		a, b store.Query
	)

	onMain(func() {
		s.NewWorkbook()
		a, _ = s.Workspace.CurrentQuery()
		s.NewQueryIn(a.Workbook)
		b, _ = s.Workspace.CurrentQuery()
		s.OpenLibraryQuery(a.Path)
	})

	if a.Path == "" || b.Path == "" || a.Path == b.Path {
		r.Err = fmt.Sprintf("no two new queries: %q, %q", a.Path, b.Path)

		return r
	}

	sync0 := s.Editor.SyncStats()

	// probe makes one edit and waits until Go's text is the page's.
	probe := func(name, do, text string) bool {
		raw, err := s.Editor.ProbeSync(do, text, loadTimeout)

		var page struct {
			Text string `json:"text"`
		}

		if err == nil {
			err = json.Unmarshal(raw, &page)
		}

		if err != nil {
			r.Err = name + ": " + err.Error()

			return false
		}

		var goText string

		ok := waitMain(loadTimeout, func() bool { goText = s.Workspace.Tab().SQL; return goText == page.Text })
		r.Steps = append(r.Steps, syncStep{Name: name, Match: ok, Page: len(page.Text), Go: len(goText)})

		return ok
	}

	sql, _, _ := workload.Typical()
	doc := strings.Repeat(sql+"\n", editorSyncDocBytes/(len(sql)+1)+1)

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(doc) })

	if !probe("set 100 KB", "", "") {
		return r
	}

	changed := func() (n, bytes int64) {
		m := s.Editor.Bridge.Stats().PageByMethod["app:changed"]

		return m.N, m.Bytes
	}

	n0, b0 := changed()
	probe("type a character", "type", "x")
	n1, b1 := changed()
	r.DeltaReports, r.DeltaBytes = n1-n0, b1-b0

	probe("type a word", "type", " AND y")
	probe("several cursors", "multi", "-- ")
	probe("type an emoji", "type", "😀")

	// Format may replace the whole text in one edit, which the page
	// sends whole, as it does the paste.
	r.FullOnSwitch = s.Editor.SyncStats().Full - sync0.Full

	probe("format", "format", "")
	probe("undo", "undo", "")
	probe("redo", "redo", "")

	probe("paste 200 KB", "paste", strings.Repeat("SELECT 1;\n", editorSyncPasteBytes/10))
	probe("CRLF line ends", "crlf", "")
	probe("newline in CRLF", "type", "\n")

	r.Resyncs = s.Editor.SyncStats().Resyncs - sync0.Resyncs

	onMain(s.Editor.ForgetMirror)

	r.ForgetMatch = probe("after ForgetMirror", "type", "y")
	r.AfterForget = s.Editor.SyncStats().Resyncs - sync0.Resyncs - r.Resyncs

	editorSyncLateEdit(s, &r, a, b)

	return r
}

// editorSyncLateEdit types into a, switches to b within 100 ms (inside
// the page's report debounce) and waits for a's file to hold the text.
func editorSyncLateEdit(s *ui.Shell, r *editorSyncResult, a, b store.Query) {
	// The new text's report goes first, so the late one lists edits.
	const start = "SELECT 1\n"

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(start) })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == start }) {
		r.Err = "late edit: the new text was not reported"

		return
	}

	if _, err := s.Editor.ProbeSync("type", editorSyncLate, loadTimeout); err != nil {
		r.Err = "late edit: " + err.Error()

		return
	}

	time.Sleep(50 * time.Millisecond)
	onMain(func() { s.OpenLibraryQuery(b.Path) })

	r.Late = waitMain(loadTimeout, func() bool {
		_, body, err := store.ReadQuery(a.Path)
		r.LateFile = body

		return err == nil && strings.Contains(body, editorSyncLate)
	})
}

func editorSyncChecks(rep *Report, r editorSyncResult) {
	mismatched := []string{}

	for _, st := range r.Steps {
		if !st.Match {
			mismatched = append(mismatched, st.String())
		}
	}

	rep.check("editor-sync-mirror", r.Err == "" && len(r.Steps) == 12 && len(mismatched) == 0,
		"%d edits, Go's text differs from the page's after %q (%s)", len(r.Steps), mismatched, r.Err)
	rep.check("editor-sync-delta-bytes", r.DeltaReports >= 1 && r.DeltaBytes < editorSyncDeltaMax,
		"one typed character in a %d KB text sent %d change reports, %d bytes; want under %d",
		editorSyncDocBytes>>10, r.DeltaReports, r.DeltaBytes, editorSyncDeltaMax)
	rep.check("editor-sync-no-resync", r.Resyncs == 0, "%d change reports did not apply to Go's text", r.Resyncs)
	rep.check("editor-sync-full-once", r.FullOnSwitch == 1,
		"%d change reports carried the whole text from the switch to the paste; want 1", r.FullOnSwitch)
	rep.check("editor-sync-resync", r.AfterForget == 1 && r.ForgetMatch,
		"after ForgetMirror and a keystroke: %d resyncs, texts match %v; want 1 and a match", r.AfterForget, r.ForgetMatch)
	rep.check("editor-sync-late-edit", r.Late,
		"a switch 50 ms after typing: the left query's file holds %q; want it to contain %q",
		tail(r.LateFile, 80), editorSyncLate)
}

// tail returns the last n bytes of s.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return "…" + s[len(s)-n:]
}
