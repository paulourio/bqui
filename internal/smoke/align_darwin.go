//go:build darwin

package smoke

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/ui"
)

// alignResult is what the page reported after each step of the align
// flow: alignment while typing (bqui-align.js, editor.Layout).
type alignResult struct {
	Steps []alignStep `json:"steps"`
	Stats alignStats  `json:"stats"`
	// Enabled is the page's view of [ui.editor] align_on_type.
	Enabled bool `json:"enabled"`
	Missing bool `json:"missing"`
	// Whys are the page's last refusal reasons, "mode line: why".
	Whys []string `json:"whys"`

	// Off is the same typing with align_on_type off.
	Off alignStepsOnly `json:"-"`

	// Directive checks an in-file `-- bqlang: format.indentation = 4` directive.
	Directive alignStepsOnly `json:"-"`

	// Tabs checks tab-indented realignment (`\t\t` -> `  FROM `) and stop move.
	Tabs     alignStepsOnly `json:"-"`
	TabsStop alignStepsOnly `json:"-"`

	// Go's counters after the flow.
	Go ui.LayoutStats `json:"-"`

	Err string `json:"-"`
}

type alignStepsOnly struct {
	Steps []alignStep `json:"steps"`
	Stats alignStats  `json:"stats"`
}

type alignStep struct {
	Text   string `json:"text"`
	Column int    `json:"column"`
	Stops  []int  `json:"stops"`
	Key    bool   `json:"stopsKey"` // Backspace and Tab use stops before this step
}

type alignStats struct {
	Asked     int `json:"asked"`
	Moved     int `json:"moved"`
	Kept      int `json:"kept"`
	Stale     int `json:"stale"`
	Late      int `json:"late"`
	Refused   int `json:"refused"`
	StopMoves int `json:"stopMoves"`
}

// lastLine is the text's last line.
func (s alignStep) lastLine() string { return s.Text[strings.LastIndexByte(s.Text, '\n')+1:] }

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

// typeEach types text one key at a time.
func typeEach(text string) []ui.AlignStep {
	out := make([]ui.AlignStep, 0, len(text))
	for _, r := range text {
		k := string(r)
		out = append(out, ui.AlignStep{Type: &k})
	}

	return out
}

func typeAll(text string) ui.AlignStep { return ui.AlignStep{Type: &text} }

// alignMarks index the steps of alignFlow's script that the checks read.
type alignMarks struct {
	enter, from, enter2, where, enter3, and, undo, enter4, back, tab, back2, plain int
}

// alignScript types a query the way a user would, in a fresh query that
// holds "SELECT abc" with the cursor at its end.
func alignScript() ([]ui.AlignStep, alignMarks) {
	var (
		steps []ui.AlignStep
		m     alignMarks
	)

	add := func(s ...ui.AlignStep) int { steps = append(steps, s...); return len(steps) - 1 }

	m.enter = add(typeAll("\n"))
	m.from = add(typeEach("FROM ")...)
	add(typeAll("t"))
	m.enter2 = add(typeAll("\n"))
	m.where = add(typeEach("WHERE ")...)
	add(typeAll("a = 1"))
	m.enter3 = add(typeAll("\n"))
	m.and = add(typeEach("AND ")...)
	m.undo = add(ui.AlignStep{Key: "undo"})
	add(typeAll("b = 2"))
	m.enter4 = add(typeAll("\n"))
	m.back = add(ui.AlignStep{Key: "backspace"})
	m.tab = add(ui.AlignStep{Key: "tab"})
	m.back2 = add(ui.AlignStep{Key: "backspace"})
	m.plain = add(typeEach("xy ")...)

	return steps, m
}

func alignFlow(s *ui.Shell) alignResult {
	var r alignResult

	start := func() {
		onMain(func() {
			s.NewWorkbook()
			s.Editor.SetTextAt("", 0, 0)
			s.Editor.InsertText("SELECT abc")
		})
	}

	start()

	steps, _ := alignScript()

	raw, err := s.Editor.ProbeAlign(steps, loadTimeout)
	if err == nil {
		err = json.Unmarshal(raw, &r)
	}

	if err != nil {
		r.Err = err.Error()

		return r
	}

	// With the setting off, Enter and FROM stay where Monaco puts them.
	start()
	onMain(func() { s.Editor.SetOptions(map[string]any{"bquiAlignOnType": false}) })

	raw, err = s.Editor.ProbeAlign(append([]ui.AlignStep{typeAll("\n")}, typeEach("FROM ")...), loadTimeout)
	if err == nil {
		err = json.Unmarshal(raw, &r.Off)
	}

	onMain(func() { s.Editor.SetOptions(map[string]any{"bquiAlignOnType": true}) })

	if err == nil {
		onMain(func() {
			s.NewWorkbook()
			s.Editor.SetTextAt("-- bqlang: format.indentation = 4\nSELECT CASE", 1, len("SELECT CASE"))
		})

		var draw json.RawMessage

		draw, err = s.Editor.ProbeAlign([]ui.AlignStep{typeAll("\n")}, loadTimeout)
		if err == nil {
			err = json.Unmarshal(draw, &r.Directive)
		}
	}

	if err == nil {
		onMain(func() {
			s.NewWorkbook()
			s.Editor.SetTextAt("SELECT abc\n\t\t", 1, 2)
		})

		var traw json.RawMessage

		traw, err = s.Editor.ProbeAlign(typeEach("FROM "), loadTimeout)
		if err == nil {
			err = json.Unmarshal(traw, &r.Tabs)
		}
	}

	if err == nil {
		onMain(func() {
			s.NewWorkbook()
			s.Editor.SetTextAt("", 0, 0)
			s.Editor.InsertText("  SELECT abc\n\t\t")
		})

		var sraw json.RawMessage

		sraw, err = s.Editor.ProbeAlign([]ui.AlignStep{{Key: "backspace"}}, loadTimeout)
		if err == nil {
			err = json.Unmarshal(sraw, &r.TabsStop)
		}
	}

	// Hand over with Go holding the page's text, so no change report of
	// this flow is still in the page's debounce when the next one starts.
	if page, perr := s.Editor.ProbeSync("", "", loadTimeout); perr == nil {
		var p struct {
			Text string `json:"text"`
		}

		if json.Unmarshal(page, &p) == nil {
			waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == p.Text })
		}
	}

	if err != nil {
		r.Err = "off: " + err.Error()
	}

	r.Go = s.Editor.LayoutStats()

	return r
}

func alignChecks(rep *Report, r alignResult) {
	_, m := alignScript()

	if r.Err != "" || r.Missing || len(r.Steps) <= m.plain {
		rep.check("align-probe", false, "err %q, missing %v, %d steps", r.Err, r.Missing, len(r.Steps))

		return
	}

	line := func(i int) string { return r.Steps[i].lastLine() }
	want := func(name string, i int, wantLine string) {
		rep.check(name, line(i) == wantLine, "line %q, want %q (step %d)", line(i), wantLine, i)
	}

	rep.check("align-enabled", r.Enabled, "page enabled %v", r.Enabled)
	// SELECT abc⏎ puts the cursor under abc.
	want("align-enter", m.enter, "       ")
	rep.check("align-enter-cursor", r.Steps[m.enter].Column == 8, "column %d, want 8", r.Steps[m.enter].Column)
	// FROM␣ goes back to the river; WHERE␣ and AND␣ right-align to it.
	want("align-from", m.from, "  FROM ")
	want("align-enter-from", m.enter2, "       ")
	want("align-where", m.where, " WHERE ")
	want("align-enter-where", m.enter3, "       ")
	want("align-and", m.and, "   AND ")
	// ⌘Z first takes back the move, then the typing.
	want("align-undo", m.undo, "       AND ")

	// Backspace and Tab at the end of the indentation move between stops.
	st := r.Steps[m.enter4].Stops
	from := indentOf(line(m.enter4))
	prev, next := -1, -1

	for _, c := range st {
		if c < from {
			prev = c
		}
	}

	back := indentOf(line(m.back))
	if i := slices.IndexFunc(st, func(c int) bool { return c > back }); i >= 0 {
		next = st[i]
	}

	rep.check("align-backspace", prev >= 0 && back == prev && r.Steps[m.back].Key,
		"stops %v at %d: backspace went to %d, want %d (stops key %v)", st, from, back, prev, r.Steps[m.back].Key)
	rep.check("align-tab", next >= 0 && indentOf(line(m.tab)) == next,
		"stops %v: tab from %d went to %d, want %d", st, back, indentOf(line(m.tab)), next)

	// A word that goes where any word would stays where it was typed.
	plainAt := indentOf(line(m.back2))
	rep.check("align-plain-word", indentOf(line(m.plain)) == plainAt && strings.HasSuffix(line(m.plain), "xy "),
		"line %q, want xy at %d", line(m.plain), plainAt)

	// Answers come in time. bqlang may have no opinion on a line; Go must
	// not refuse for its copy of the text (the page sends its reports
	// before asking).
	mirror := slices.ContainsFunc(r.Whys, func(w string) bool { return strings.Contains(w, "mirror") })
	rep.check("align-answers", r.Stats.Late == 0 && r.Stats.Stale == 0 && r.Stats.Moved >= 5 && !mirror,
		"page %+v, Go %+v, refusals %q", r.Stats, r.Go, r.Whys)

	off := r.Off.Steps
	ok := len(off) == 6 && r.Off.Stats.Moved == r.Stats.Moved && off[5].lastLine() != "  FROM "
	rep.check("align-off", ok, "with align_on_type off: %d steps, moved %d (was %d), last line %q",
		len(off), r.Off.Stats.Moved, r.Stats.Moved, func() string {
			if len(off) == 0 {
				return ""
			}

			return off[len(off)-1].lastLine()
		}())

	alignEdgeChecks(rep, r)
}

func alignEdgeChecks(rep *Report, r alignResult) {
	dirLine, dirCol := "", 0
	if len(r.Directive.Steps) > 0 {
		dirLine = r.Directive.Steps[0].lastLine()
		dirCol = r.Directive.Steps[0].Column
	}

	rep.check("align-directive", len(r.Directive.Steps) == 1 && dirLine == strings.Repeat(" ", 11) && dirCol == 12,
		"in-file format.indentation=4: steps=%d line=%q col=%d", len(r.Directive.Steps), dirLine, dirCol)

	tabLine, tabCol := "", 0
	if len(r.Tabs.Steps) > 0 {
		last := r.Tabs.Steps[len(r.Tabs.Steps)-1]
		tabLine = last.lastLine()
		tabCol = last.Column
	}

	rep.check("align-tabs-from", len(r.Tabs.Steps) == 5 && tabLine == "  FROM " && tabCol == 8,
		"tab-indented FROM: steps=%d line=%q col=%d, want \"  FROM \" col 8", len(r.Tabs.Steps), tabLine, tabCol)

	stopLine, stopCol := "", 0
	if len(r.TabsStop.Steps) > 0 {
		stopLine = r.TabsStop.Steps[0].lastLine()
		stopCol = r.TabsStop.Steps[0].Column
	}

	rep.check("align-tabs-stop", len(r.TabsStop.Steps) == 1 && stopLine == "  " && stopCol == 3 && r.TabsStop.Steps[0].Key,
		"tab-indented backspace stop: steps=%d line=%q col=%d", len(r.TabsStop.Steps), stopLine, stopCol)
}
