//go:build darwin

package smoke

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/ui"
)

// runMarkState is the page's run mark and run error markers
// (EditorPane.ProbeRunMark).
type runMarkState struct {
	Region  []int    `json:"region"`
	Classes []string `json:"classes"`
	Markers []struct {
		Line    int    `json:"line"`
		Col     int    `json:"col"`
		EndLine int    `json:"endLine"`
		EndCol  int    `json:"endCol"`
		Msg     string `json:"msg"`
	} `json:"markers"`
	Err string `json:"-"`
}

func (m runMarkState) has(class string) bool { return slices.Contains(m.Classes, class) }

func (m runMarkState) String() string {
	b, _ := json.Marshal(m)

	return string(b) + m.Err
}

// editorNote is what the bar under the editor shows.
type editorNote struct {
	Shown bool
	Title string
	Rows  []string
}

// runErrorsResult captures a failed run's error in the results banner, in
// the bar under the editor and in the page, and the statement mark.
type runErrorsResult struct {
	Title, Detail, Hint     string
	Running, Failed, Faded  runMarkState
	Note                    editorNote
	Shifted                 runMarkState // after a line was added above the run
	ShiftedNote             editorNote
	Edited                  runMarkState
	EditedNote              editorNote
	PermTitle               string
	Perm                    runMarkState
	PermNote                editorNote
	OK                      runMarkState
	OKNote                  editorNote
	BeforeSwitch            runMarkState // a line was added above while it ran
	BeforeSwitchNote        editorNote
	Switched                runMarkState
	SwitchedNote            editorNote
	SwitchedTo, SwitchedErr string
	Err                     string
}

const (
	runErrorsBad  = "SELECT 1 AS ok;\n\n  SELEC broken;\n"
	runErrorsPerm = "SELECT 1;\nSELECT a FROM `bqui-demo.secret.forbidden`;\n"
	runErrorsOK   = "SELECT 1 AS ok;\n"
	// runFadeWait outlasts the page's RUN_FADE_MS (2 s).
	runFadeWait = 2500 * time.Millisecond
)

func probeMark(s *ui.Shell) runMarkState {
	var m runMarkState

	raw, err := s.Editor.ProbeRunMark(selfTestTimeout)
	if err == nil {
		err = json.Unmarshal(raw, &m)
	}

	if err != nil {
		m.Err = err.Error()
	}

	return m
}

func readNote(s *ui.Shell) editorNote {
	var n editorNote

	onMain(func() {
		n.Shown = s.SQLErrors.Visible()
		n.Title, _, _ = s.SQLErrors.Text()
		n.Rows = s.SQLErrors.LinkRows()
	})

	return n
}

// runEditorAtCursor sets text with the cursor at line:character (0-based),
// lets bqpls catch up, and runs the statement at the cursor; mid, if set,
// is called while the run is in flight. It returns once the run's final
// update landed.
func runEditorAtCursor(s *ui.Shell, text string, line, character int, mid func()) error {
	var before *app.Run

	onMain(func() {
		before = s.Results.Current()
		s.Editor.SetTextAt(text, line, character)
	})
	time.Sleep(settleDelay) // bqpls gets the text for bqpls/statements

	onMain(func() { s.Editor.RequestRun(true) })

	var run *app.Run

	if !waitMain(runTimeout, func() bool { run = s.Results.Current(); return run != nil && run != before }) {
		return errors.New("the run at the cursor never started")
	}

	if mid != nil {
		mid()
	}

	select {
	case <-run.Done():
	case <-time.After(loadTimeout):
		return errors.New("the run never finished")
	}

	waitMain(loadTimeout, func() bool {
		return s.Results.StatusText() != "" && !strings.HasPrefix(s.Results.StatusText(), "Running")
	})

	return nil
}

func runErrorsFlow(s *ui.Shell) runErrorsResult {
	var r runErrorsResult

	// A syntax error in the statement at the cursor, on line 3 after
	// indentation: BigQuery says [1:3], the editor line 3, column 3.
	err := runEditorAtCursor(s, runErrorsBad, 2, 4, func() {
		time.Sleep(200 * time.Millisecond)
		r.Running = probeMark(s)
	})
	if err != nil {
		r.Err = err.Error()

		return r
	}

	r.Failed = probeMark(s)

	onMain(func() { r.Title, r.Detail, r.Hint = s.Results.Banner.Text() })
	waitMain(loadTimeout, func() bool { return s.EditorRunError() != nil })

	r.Note = readNote(s)

	time.Sleep(runFadeWait)

	r.Faded = probeMark(s)

	// A line added above the statement moves the underline and the note's
	// row with it.
	onMain(func() {
		s.Editor.GoTo(1, 1)
		s.Editor.InsertText("-- above\n")
	})
	waitMain(loadTimeout, func() bool { e := s.EditorRunError(); return e != nil && e.Line == 4 })

	r.Shifted = probeMark(s)
	r.ShiftedNote = readNote(s)

	// An edit in the statement clears its marks; bqpls' own error stays.
	onMain(func() {
		s.Editor.GoTo(4, 5)
		s.Editor.InsertText("x")
	})
	waitMain(loadTimeout, func() bool { return s.EditorRunError() == nil })

	r.Edited = probeMark(s)
	r.EditedNote = readNote(s)

	// A denied table: the reference is underlined.
	if err := runEditorAtCursor(s, runErrorsPerm, 1, 2, nil); err != nil {
		r.Err = err.Error()

		return r
	}

	waitMain(loadTimeout, func() bool { return s.EditorRunError() != nil })
	onMain(func() { r.PermTitle, _, _ = s.Results.Banner.Text() })

	r.Perm = probeMark(s)
	r.PermNote = readNote(s)

	// A run that works: a green bar, no marker, no note.
	if err := runEditorAtCursor(s, runErrorsOK, 0, 3, nil); err != nil {
		r.Err = err.Error()

		return r
	}

	r.OK = probeMark(s)
	waitMain(loadTimeout, func() bool { return !s.SQLErrors.Visible() })
	r.OKNote = readNote(s)

	runErrorsSwitch(s, &r)

	// Leave clean text for the flows that follow.
	onMain(func() {
		s.Editor.SetTextAt(sqlErrorsGood, 0, 0)
		s.Workspace.Edited(sqlErrorsGood, 0, 0)
	})

	return r
}

// runErrorsSwitch fails a run, then opens another query: the note and the
// markers go.
func runErrorsSwitch(s *ui.Shell, r *runErrorsResult) {
	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.SwitchedErr = "no open query"

		return
	}

	// While the run goes, a line is added at the top: the error is placed
	// one line lower than the run's start says.
	err := runEditorAtCursor(s, runErrorsBad, 2, 4, func() {
		onMain(func() {
			s.Editor.GoTo(1, 1)
			s.Editor.InsertText("-- above\n")
		})
	})
	if err != nil {
		r.SwitchedErr = err.Error()

		return
	}

	waitMain(loadTimeout, func() bool { e := s.EditorRunError(); return e != nil && e.Line == 4 })

	r.BeforeSwitch = probeMark(s)
	r.BeforeSwitchNote = readNote(s)

	onMain(func() {
		for _, name := range s.Workbooks.Queries(q.Workbook) {
			if p := filepath.Join(filepath.Dir(q.Path), name+".sql"); p != q.Path {
				r.SwitchedTo = p
				s.OpenLibraryQuery(p)

				break
			}
		}
	})

	if r.SwitchedTo == "" {
		r.SwitchedErr = "no other query in " + q.Workbook

		return
	}

	time.Sleep(settleDelay)

	r.Switched = probeMark(s)
	r.SwitchedNote = readNote(s)

	onMain(func() { s.OpenLibraryQuery(q.Path) })
	time.Sleep(settleDelay)
}

func runErrorsChecks(rep *Report, r runErrorsResult) {
	rep.check("run-error-title", r.Err == "" && r.Title == "Syntax error" && strings.Contains(r.Detail, `Unexpected identifier "SELEC"`) &&
		r.Hint == "Line 3, column 3 in the editor.",
		"banner %q / %q / %q %s", r.Title, r.Detail, r.Hint, r.Err)
	rep.check("run-mark-running", slices.Equal(r.Running.Region, []int{3, 3}) && r.Running.has("bqui-run-tint") && r.Running.has("bqui-run-bar"),
		"while running: %s", r.Running)
	rep.check("run-mark-failed", r.Failed.has("bqui-run-failed") && !r.Failed.has("bqui-run-tint"), "after the run: %s", r.Failed)

	faded := !r.Faded.has("bqui-run-bar") && len(r.Faded.Markers) == 1 && r.Faded.Markers[0].Line == 3 && r.Faded.Markers[0].Col == 3
	rep.check("run-mark-fades", faded, "after %v: %s", runFadeWait, r.Faded)
	rep.check("run-error-note", r.Note.Shown && r.Note.Title == "Syntax error" && len(r.Note.Rows) == 1 &&
		strings.HasPrefix(r.Note.Rows[0], "Line 3, column 3 Syntax error: Unexpected identifier"),
		"bar %v %q rows %q", r.Note.Shown, r.Note.Title, r.Note.Rows)
	shifted := len(r.Shifted.Markers) == 1 && r.Shifted.Markers[0].Line == 4 && r.Shifted.Markers[0].Col == 3 &&
		len(r.ShiftedNote.Rows) == 1 && strings.HasPrefix(r.ShiftedNote.Rows[0], "Line 4, column 3 Syntax error")
	rep.check("run-error-follows-edits", shifted, "after a line above: %s; bar %q rows %q", r.Shifted, r.ShiftedNote.Title, r.ShiftedNote.Rows)

	during := len(r.BeforeSwitch.Markers) == 1 && r.BeforeSwitch.Markers[0].Line == 4 &&
		len(r.BeforeSwitchNote.Rows) > 0 && strings.HasPrefix(r.BeforeSwitchNote.Rows[0], "Line 4, column 3 Syntax error")
	rep.check("run-error-edit-while-running", during, "line added above during the run: %s; bar %q rows %q",
		r.BeforeSwitch, r.BeforeSwitchNote.Title, r.BeforeSwitchNote.Rows)

	// The mark existed before the edit (Shifted): the edit is what clears it.
	rep.check("run-mark-edit-clears", len(r.Shifted.Markers) == 1 && len(r.Edited.Markers) == 0 && r.Edited.Region == nil && r.EditedNote.Title == "1 error in this query",
		"after an edit: %s; bar %v %q", r.Edited, r.EditedNote.Shown, r.EditedNote.Title)

	ref := "`bqui-demo.secret.forbidden`"
	permOK := len(r.Perm.Markers) == 1 && r.Perm.Markers[0].Line == 2 && r.Perm.Markers[0].Col == 15 && r.Perm.Markers[0].EndCol == 15+len(ref)
	rep.check("run-permission-underline", r.PermTitle == "Permission denied" && permOK && len(r.PermNote.Rows) > 0 &&
		strings.HasPrefix(r.PermNote.Rows[0], "Line 2, column 15 Access Denied"),
		"banner %q; %s; bar %q rows %q", r.PermTitle, r.Perm, r.PermNote.Title, r.PermNote.Rows)
	rep.check("run-mark-ok", r.OK.has("bqui-run-ok") && len(r.OK.Markers) == 0 && !r.OKNote.Shown,
		"after a good run: %s; bar %v %q", r.OK, r.OKNote.Shown, r.OKNote.Title)
	// The run error was shown before the switch (BeforeSwitch).
	rep.check("run-error-doc-switch", r.SwitchedErr == "" && len(r.BeforeSwitch.Markers) == 1 && r.BeforeSwitchNote.Title == "Syntax error" &&
		r.SwitchedNote.Title != "Syntax error" && len(r.Switched.Markers) == 0 && r.Switched.Region == nil,
		"after opening %s: %s; bar %v %q %s", filepath.Base(r.SwitchedTo), r.Switched, r.SwitchedNote.Shown, r.SwitchedNote.Title, r.SwitchedErr)
}
