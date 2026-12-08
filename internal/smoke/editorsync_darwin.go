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
	editorSyncDeltaMax   = 1 << 10
	editorSyncLate       = "-- typed just before the switch"
	editorSyncLateForget = "-- typed out of step, just before the switch"
	editorSyncSaved      = "-- typed out of step, then saved"
	// editorSyncSaveWait is how long ⌘S may take to write the typed text:
	// well under the autosave delay, which would write it anyway.
	editorSyncSaveWait = time.Second
	editorSyncInFlight = "-- typed out of step, its delta in flight at the switch"
	// editorSyncDebounceWait holds the main thread past the page's 300 ms
	// report debounce, so the page posts the delta before Go reads it.
	editorSyncDebounceWait = 500 * time.Millisecond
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

	// LateFile is the left query's file after a switch within 50 ms;
	// LateForget* the same with Go's copy out of step.
	LateFile, LateForgetFile string
	LateForget               bool
	// SaveHeld: ⌘S right after typing, Go's copy out of step, saved the
	// typed text within editorSyncSaveWait; SaveFile is the file then.
	SaveHeld bool
	SaveFile string
	// InFlight: a delta Go reads only after the switch, out of step,
	// still reached the left query's file; InFlightFile is that file.
	InFlight     bool
	InFlightFile string
	Late         bool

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

	// Wait for the switch (setText(a)) and any pending page reports to
	// finish before sampling sync0, so earlier edits cannot land after it.
	if !editorFlushed(s.Editor, loadTimeout) {
		r.Err = "editor flush after switch timed out"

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

	r.Late, r.LateFile = editorSyncLateEdit(s, &r, a, b, editorSyncLate, false)
	// Go's copy out of step when the switch comes: the late edits must
	// still reach the left query, which the page no longer shows.
	r.LateForget, r.LateForgetFile = editorSyncLateEdit(s, &r, b, a, editorSyncLateForget, true)
	r.SaveHeld, r.SaveFile = editorSyncSaveOutOfStep(s, &r, a)
	r.InFlight, r.InFlightFile = editorSyncDeltaInFlight(s, &r, a, b)

	return r
}

// editorSyncDeltaInFlight drops Go's copy of from's text (open) and
// types; then, in one main-thread turn, waits past the page's debounce
// (the page posts the delta, which Go cannot read yet) and switches to
// to. Go reads the delta after the switch, it does not apply, and Go asks
// for from's text, which the page no longer shows: the page answers with
// the text it kept, and from's file must hold the typed text.
func editorSyncDeltaInFlight(s *ui.Shell, r *editorSyncResult, from, to store.Query) (bool, string) {
	const start = "SELECT 3\n"

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(start) })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == start }) {
		r.Err = "delta in flight: the new text was not reported"

		return false, ""
	}

	onMain(s.Editor.ForgetMirror)

	if _, err := s.Editor.ProbeSync("type", editorSyncInFlight, loadTimeout); err != nil {
		r.Err = "delta in flight: " + err.Error()

		return false, ""
	}

	onMain(func() {
		time.Sleep(editorSyncDebounceWait)
		s.OpenLibraryQuery(to.Path)
	})

	var file string

	ok := waitMain(loadTimeout, func() bool {
		_, body, err := store.ReadQuery(from.Path)
		file = body

		return err == nil && strings.Contains(body, editorSyncInFlight)
	})

	return ok, file
}

// editorSyncSaveOutOfStep drops Go's copy of q's text (open), types and
// saves at once (⌘S): Save must wait for the whole text the page sends
// on the resync, so the file holds the typed text well before autosave
// (2 s) could write it.
func editorSyncSaveOutOfStep(s *ui.Shell, r *editorSyncResult, q store.Query) (bool, string) {
	const start = "SELECT 2\n"

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(start) })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == start }) {
		r.Err = "save out of step: the new text was not reported"

		return false, ""
	}

	onMain(s.Editor.ForgetMirror)

	if _, err := s.Editor.ProbeSync("type", editorSyncSaved, loadTimeout); err != nil {
		r.Err = "save out of step: " + err.Error()

		return false, ""
	}

	onMain(s.SaveNow)

	var file string

	ok := waitMain(editorSyncSaveWait, func() bool {
		_, body, err := store.ReadQuery(q.Path)
		file = body

		return err == nil && strings.Contains(body, editorSyncSaved)
	})

	return ok, file
}

// editorSyncLateEdit types marker into from (open), switches to to within
// 50 ms (inside the page's report debounce) and waits for from's file to
// hold the text. With forget, Go's copy of the text is dropped first.
func editorSyncLateEdit(s *ui.Shell, r *editorSyncResult, from, to store.Query, marker string, forget bool) (bool, string) {
	// The new text's report goes first, so the late one lists edits.
	const start = "SELECT 1\n"

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(start) })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == start }) {
		r.Err = "late edit: the new text was not reported"

		return false, ""
	}

	if forget {
		onMain(s.Editor.ForgetMirror)
	}

	if _, err := s.Editor.ProbeSync("type", marker, loadTimeout); err != nil {
		r.Err = "late edit: " + err.Error()

		return false, ""
	}

	time.Sleep(50 * time.Millisecond)
	onMain(func() { s.OpenLibraryQuery(to.Path) })

	var file string

	ok := waitMain(loadTimeout, func() bool {
		_, body, err := store.ReadQuery(from.Path)
		file = body

		return err == nil && strings.Contains(body, marker)
	})

	return ok, file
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
		tail(r.LateFile), editorSyncLate)
	rep.check("editor-sync-late-edit-resync", r.LateForget,
		"Go's copy out of step, a switch 50 ms after typing: the left query's file holds %q; want it to contain %q",
		tail(r.LateForgetFile), editorSyncLateForget)
	rep.check("editor-sync-save-resync", r.SaveHeld,
		"Go's copy out of step, ⌘S right after typing: within %v the file holds %q; want it to contain %q",
		editorSyncSaveWait, tail(r.SaveFile), editorSyncSaved)
	rep.check("editor-sync-in-flight-resync", r.InFlight,
		"a delta Go read after the switch did not apply: the left query's file holds %q; want it to contain %q",
		tail(r.InFlightFile), editorSyncInFlight)
}

// tailBytes is how much of a file a check shows.
const tailBytes = 80

// tail returns the last tailBytes bytes of s.
func tail(s string) string {
	if len(s) <= tailBytes {
		return s
	}

	return "…" + s[len(s)-tailBytes:]
}
