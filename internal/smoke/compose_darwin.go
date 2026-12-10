package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/fakeacp"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	composeSQL     = "SELECT order_id FROM orders;\n"
	composeEdited  = "SELECT order_id\n  FROM orders\n WHERE order_id > 10;\n" // formatted by bqlang
	composeTimeout = 20 * time.Second
)

// composeBox is what the page's composeProbe reports.
type composeBox struct {
	// Perf is the page's timing of box renders and review applies (ms).
	Perf struct {
		Renders   int     `json:"renders"`
		RenderMs  float64 `json:"renderMs"`
		RenderMax float64 `json:"renderMax"`
		Applies   int     `json:"applies"`
		ApplyMs   float64 `json:"applyMs"`
		ApplyMax  float64 `json:"applyMax"`
	} `json:"perf"`
	Open  bool   `json:"open"`
	Phase string `json:"phase"`
	Agent *struct {
		Name  string `json:"name"`
		Model string `json:"model"`
	} `json:"agent"`
	Error *struct {
		Text string `json:"text"`
		Kind string `json:"kind"`
	} `json:"error"`
	Label      string `json:"label"`
	Summary    string `json:"summary"`
	Review     int    `json:"review"`
	Blocked    string `json:"blocked"`
	Height     int    `json:"height"`
	FocusInBox bool   `json:"focusInBox"`
	Text       string `json:"text"`
	// Line is the line the box sits under; BoxTop and DOMTop are its top
	// against the editor's viewport, by Monaco's layout and by the DOM,
	// and ViewHeight is the viewport's height.
	Line       int     `json:"line"`
	BoxTop     float64 `json:"boxTop"`
	DOMTop     float64 `json:"domTop"`
	ViewHeight float64 `json:"viewHeight"`
	// InputHeight is the instruction field's height; Retries counts the
	// retries when bqui came back to the front.
	InputHeight int    `json:"inputHeight"`
	InputText   string `json:"inputText"`
	Retries     int    `json:"retries"`
	// Tables are the tables picked from table menus; Models counts the
	// model picker's entries, ModelID is the model selected, Switching the
	// model being switched to.
	Tables      []string `json:"tables"`
	Placeholder string   `json:"placeholder"`
	Models      int      `json:"models"`
	ModelID     string   `json:"modelId"`
	Switching   string   `json:"switching"`
	Warning     string   `json:"warning"`
	// Efforts lists the level picker's entries, the selected one with ✓.
	Efforts       []string `json:"efforts"`
	ToolStatus    string   `json:"toolStatus"`
	DryRunPending bool     `json:"dryRunPending"`
	DryRunError   string   `json:"dryRunError"`
}

type composeResult struct {
	Opened     composeBox // after open, once the fake agent is ready
	Review     composeBox // the edit under review
	RunBlocked composeBox // Run (⌘↩ outside the box) during the review
	RunStarted bool       // a run started anyway
	Accepted   composeBox
	SavedSQL   string // the workspace's text after Accept
	Stopped    composeBox
	Answer     composeBox
	Discarding composeBox // the second edit under review
	Refine     composeRefine
	Discarded  composeBox // after Discard
	InView     composeBox // a review that arrived with the box scrolled away
	InViewSQL  string     // the workspace's text after that review was discarded
	Focus      composeFocus

	// Settings: the Compose section, the agents before and after Stop
	// Agents Now, and Compose turned off from the menu.
	PrefsAgent, PrefsKeepWarm, PrefsStatus string
	PrefsAgents                            int
	AgentsBefore, AgentsAfter              []compose.AgentStatus
	OffFile, OffAgent                      string
	OffBox                                 composeBox

	More    composeMore
	Deletes int    // session/delete calls the fake agent received
	record  string // the fake agent's record file
	Prompts []string
	Shots   []string
	Err     string
}

// composeScript is the fake agent's turns, in the order the flow sends.
var composeScript = fakeacp.Script{
	SessionCaps: []string{"delete"},
	Turns: append(append([]fakeacp.Turn{
		{ChunkDelayMS: 50, Chunks: []string{
			"<summary>Kept orders above 10.</summary>\n<replace_statement>\n",
			"SELECT order_id FROM orders WHERE order_id > 10\n", "</replace_statement>",
		}},
		{Hang: true},
		{Chunks: []string{"<answer>It lists order IDs.</answer>"}},
		{Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 20</replace_statement>"}},
		// For the review that arrives while the box is scrolled away.
		{DelayMS: 1500, Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 40</replace_statement>"}},
		// For the review that arrives after focus moved to the Workbooks tree.
		{DelayMS: 500, Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 50</replace_statement>"}},
		// For the status bar: answers that arrive after the user moved to
		// another query.
		{DelayMS: 2000, Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 30</replace_statement>"}},
		{DelayMS: 2000, Error: &fakeacp.RPCError{Code: -32603, Message: "Quota exceeded for today"}},
		// For Compose in New Query… on a table.
		{Chunks: []string{composeTableTurn}},
	}, composeAskTurns...), composeToolsTurns...),
}

// composeSetup writes the fake agent's script and a user file whose
// [ui.compose] runs the bqui binary itself as that agent. It returns the
// user file and the agent's record.
func composeSetup(dir string, script fakeacp.Script) (user, record string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}

	scriptPath := filepath.Join(dir, "compose-script.json")
	record = filepath.Join(dir, "compose-record.jsonl")

	b, err := json.Marshal(script)
	if err != nil {
		return "", "", err
	}

	if err = os.WriteFile(scriptPath, b, filePerm); err != nil {
		return "", "", err
	}

	user = filepath.Join(dir, "state", bqconfig.FileName)
	conf := fmt.Sprintf("[ui.compose]\nagent = \"fake\"\n\n[ui.compose.agents.fake]\ncommand = [%q, %q, %q, %q, %q, %q]\n",
		exe, "--fake-acp", "-script", scriptPath, "-record", record)

	return user, record, os.WriteFile(user, []byte(conf), filePerm)
}

// composeDriver drives the box through the page's composeProbe.
type composeDriver struct {
	s   *ui.Shell
	dir string
	r   *composeResult
}

// probe runs one action and returns the box.
func (d composeDriver) probe(do, text string) composeBox {
	var box composeBox

	raw, err := d.s.Editor.ProbeCompose(do, text, loadTimeout)
	if err == nil {
		_ = json.Unmarshal(raw, &box)
	} else if d.r.Err == "" {
		d.r.Err = err.Error()
	}

	return box
}

// until reads the box until cond holds, or composeTimeout passes.
func (d composeDriver) until(cond func(composeBox) bool) composeBox {
	deadline := time.Now().Add(composeTimeout)

	for {
		box := d.probe("", "")
		if cond(box) || time.Now().After(deadline) {
			return box
		}

		time.Sleep(100 * time.Millisecond)
	}
}

// ask opens a box, waits for the agent and sends text.
func (d composeDriver) ask(text string) {
	d.probe("open", "")
	d.until(func(b composeBox) bool { return b.Agent != nil || b.Phase == "stopped" })
	d.probe("send", text)
}

// shot captures the window for a look at the box (not checked).
func (d composeDriver) shot(name string) {
	time.Sleep(settleDelay)
	onMain(func() {
		if err := appkit.WriteWindowPNG(d.s.Window, filepath.Join(d.dir, name)); err == nil {
			d.r.Shots = append(d.r.Shots, name)
		}
	})
}

func settled(b composeBox) bool { return b.Phase == "review" || b.Phase == "stopped" }

// composeFlow drives the Compose box against the bqui binary itself
// running as the scripted fake agent (--fake-acp): open, an edit under
// review, Run held during the review, Accept, Stop of a hanging request,
// a text answer and Discard.
func composeFlow(s *ui.Shell, dir string) composeResult {
	var r composeResult

	user, record, err := composeSetup(dir, composeScript)
	if err != nil {
		r.Err = err.Error()

		return r
	}

	defer func() {
		_ = os.Remove(user)

		onMain(s.ApplyUserSettings)
	}()

	onMain(s.ApplyUserSettings)
	onMain(func() { s.Editor.Focus(); s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(composeSQL) })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == composeSQL }) {
		r.Err = "the query never reached the workspace"

		return r
	}

	r.record = record
	d := composeDriver{s: s, dir: dir, r: &r}

	// Open: the fake agent starts while the user types.
	d.probe("open", "")
	r.Opened = d.until(func(b composeBox) bool { return b.Agent != nil || b.Phase == "stopped" })
	d.shot("compose-open.png")

	// Send: the edit arrives, is applied in place and waits for review.
	d.probe("send", "keep orders above 10")
	r.Review = d.until(settled)
	d.shot("compose-review.png")

	composeRunHeld(d)

	r.Accepted = d.probe("accept", "")
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == composeEdited })
	onMain(func() { r.SavedSQL = s.Workspace.Tab().SQL })

	// Stop a request that never answers.
	d.ask("make it faster")
	d.until(func(b composeBox) bool { return b.Phase == "waiting" })
	r.Stopped = d.probe("stop", "")
	d.probe("close", "")

	// A question gets a text answer and changes nothing. It spans three
	// lines: the field grows with them, and they all reach the prompt.
	d.probe("open", "")
	d.until(func(b composeBox) bool { return b.Agent != nil })
	r.More.InputOne = d.probe("type", "x").InputHeight
	r.More.InputMulti = d.probe("type", composeMultiline).InputHeight
	d.probe("send", composeMultiline)
	r.Answer = d.until(func(b composeBox) bool { return b.Phase == "answer" || b.Phase == "stopped" })
	d.probe("close", "")

	// Discard reverts the change through its tracked decorations. Before
	// that, Refine… is given up and the same review comes back.
	d.ask("raise the bound")
	r.Discarding = d.until(settled)
	composeRefineBack(d)
	r.Discarded = d.probe("discard", "")

	composeInView(d)

	// Closed boxes delete their sessions in the background.
	waitMain(5*time.Second, func() bool {
		r.Deletes, r.Prompts = recordCounts(record)

		return r.Deletes >= 4
	})

	composeFocusFlow(s, d)
	composeStatusFlow(s, d)
	composeModelFlow(s, d, user)
	composeTableFlow(s, d, user)
	composeAskFlow(s, d)
	composeToolsFlow(s, d)
	composeSettingsFlow(s, d, user) // needs the agent the steps above left warm
	composeRetryFlow(s, d, user)
	composeFailuresFlow(s, d, user)

	return r
}

// composeSettingsFlow checks the Settings section, Stop Agents Now and
// turning Compose off from the Query ▸ Compose Agent menu. The fake agent
// is still warm from the flow above (keep_warm defaults to 30 min).
func composeSettingsFlow(s *ui.Shell, d composeDriver, user string) {
	r := d.r

	onMain(func() {
		s.ShowPreferences()
		s.SettingsSelectTab(0) // the User tab holds [ui.compose]
	})
	waitMain(loadTimeout, func() bool {
		_, _, status, _ := s.ComposePrefsState()

		return status != ""
	})
	onMain(func() {
		r.PrefsAgent, r.PrefsKeepWarm, r.PrefsStatus, r.PrefsAgents = s.ComposePrefsState()
		objc.Msg(s.PreferencesWindow(), "orderOut:", objc.Nil)
	})

	r.AgentsBefore = s.ComposeService().Agents(context.Background())

	onMain(s.StopComposeAgents)
	waitMain(loadTimeout, func() bool { return !s.ComposeService().Running() })
	r.AgentsAfter = s.ComposeService().Agents(context.Background())

	onMain(func() { s.SetComposeAgent("off") })

	if b, err := os.ReadFile(user); err == nil {
		r.OffFile = string(b)
	}

	onMain(func() { r.OffAgent = s.ComposeService().Settings().Agent })

	d.probe("open", "")
	r.OffBox = d.until(func(b composeBox) bool { return b.Phase == "stopped" })
	d.probe("close", "")
}

// composeRunHeld runs from the query text during a review: nothing may
// run, and the box asks to accept first. (⌘↩ inside the box would
// accept instead.)
func composeRunHeld(d composeDriver) {
	onMain(d.s.Editor.Focus)
	d.until(func(b composeBox) bool { return !b.FocusInBox })

	var before *app.Run

	onMain(func() { before = d.s.Results.Current(); d.s.Editor.RequestRun(false) })

	d.r.RunBlocked = d.until(func(b composeBox) bool { return b.Blocked != "" })

	time.Sleep(300 * time.Millisecond) // a run the page did start would show by now

	onMain(func() { d.r.RunStarted = d.s.Results.Current() != before })
}

// composeFiller follows the statement in composeInView, long enough that
// the editor can scroll the box out of view.
var composeFiller = strings.Repeat("-- filler\n", 150)

// composeInView sends from the WHERE line of a long query's first
// statement, scrolls to its end while the agent works, and reads the box
// once the review arrives: it must be back in view, under the changed
// line. Discard then leaves the query as the steps after it expect.
func composeInView(d composeDriver) {
	s, r := d.s, d.r
	long := composeEdited + composeFiller

	// SetTextAt reports nothing to the workspace; the review's edits will.
	onMain(func() { s.Editor.SetTextAt(long, 2, 0) })
	d.until(func(b composeBox) bool { return b.Text == long })

	d.ask("raise it again")
	d.probe("scrollEnd", "")
	d.until(settled)
	time.Sleep(settleDelay) // the overlay follows its zone on Monaco's next frame
	r.InView = d.probe("", "")
	d.shot("compose-in-view.png")
	d.probe("discard", "")

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(composeEdited) })
	waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == composeEdited })
	onMain(func() { r.InViewSQL = s.Workspace.Tab().SQL })
}

type composeFocus struct {
	Away      bool       // Workbooks tree stayed focused after async reply + focusHold
	Reply     composeBox // review that landed while focus was away
	CloseBack bool       // closing Compose while focused restored editor text focus
}

// composeFocusFlow verifies async Compose replies do not steal native focus
// from another view, and closing Compose while focused restores editor focus.
func composeFocusFlow(s *ui.Shell, d composeDriver) {
	f := &d.r.Focus

	onMain(s.Editor.Focus)
	d.ask("check focus")

	onMain(func() {
		s.SelectSidebar(ui.SidebarWorkbooks)
		s.SidebarOutline().Focus()
	})

	f.Reply = d.until(settled)
	time.Sleep(focusHold)
	onMain(func() { f.Away = s.SidebarOutline().Focused() })

	d.probe("discard", "")
	onMain(func() {
		s.SelectSidebar(ui.SidebarExplorer)
		s.Editor.Focus()
	})
	waitPageFocus(s, keyWait, func(p pageFocus) bool { return p.TextFocus })

	d.probe("open", "")
	d.until(func(b composeBox) bool { return b.Open && b.FocusInBox })
	d.probe("close", "")
	f.CloseBack = waitPageFocus(s, keyWait, func(p pageFocus) bool { return p.TextFocus })
}

// composeChangedLine is the 1-based line of text holding mark, or 0.
func composeChangedLine(text, mark string) int {
	for i, l := range strings.Split(text, "\n") {
		if strings.Contains(l, mark) {
			return i + 1
		}
	}

	return 0
}

// composeRefine is Refine… given up during a review.
type composeRefine struct {
	Refining   composeBox // the refine field, with an unsent follow-up
	Back       composeBox // after Esc in the field
	Again      composeBox // Refine… again: the follow-up is back
	RunHeld    composeBox // Run from the query text while refining
	RunStarted bool       // a run started anyway
	ButtonBack composeBox // after Esc on the box's first button
}

// composeRefineBack opens the refine field during a review and leaves it
// with Esc, once in the field and once on a button: the change stays
// applied and under review, and Run stays held while refining.
func composeRefineBack(d composeDriver) {
	rf := &d.r.Refine
	rf.Refining = d.probe("refine", "use 30")
	rf.Back = d.probe("escape", "")
	rf.Again = d.probe("refine", "")

	onMain(d.s.Editor.Focus)
	d.until(func(b composeBox) bool { return !b.FocusInBox })

	var before *app.Run

	onMain(func() { before = d.s.Results.Current(); d.s.Editor.RequestRun(false) })

	rf.RunHeld = d.until(func(b composeBox) bool { return b.Blocked != "" })

	time.Sleep(300 * time.Millisecond) // a run the page did start would show by now

	onMain(func() { rf.RunStarted = d.s.Results.Current() != before })

	rf.ButtonBack = d.probe("escape", "button")
}

// recordCounts reads the fake agent's record: session/delete calls and
// the prompt texts.
func recordCounts(path string) (int, []string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, nil
	}

	deletes := 0

	var prompts []string

	for line := range strings.SplitSeq(string(b), "\n") {
		var m struct {
			Method string `json:"method"`
			Params struct {
				Prompt []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}

		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}

		switch m.Method {
		case "session/delete":
			deletes++
		case "session/prompt":
			if len(m.Params.Prompt) > 0 {
				prompts = append(prompts, m.Params.Prompt[0].Text)
			}
		}
	}

	return deletes, prompts
}

func composeChecks(rep *Report, r composeResult) {
	defer composeMoreChecks(rep, r)

	rep.check("compose-probe", r.Err == "", "probe: %s", r.Err)
	rep.check("compose-open", r.Opened.Open && r.Opened.Agent != nil && r.Opened.Phase == "typing" && r.Opened.FocusInBox && r.Opened.Height > 20,
		"box open %v, phase %q, agent %v, focus in box %v, height %d, error %+v",
		r.Opened.Open, r.Opened.Phase, r.Opened.Agent != nil, r.Opened.FocusInBox, r.Opened.Height, r.Opened.Error)
	rep.check("compose-review", r.Review.Phase == "review" && r.Review.Review == 1 && r.Review.Text == composeEdited &&
		r.Review.Summary == "Kept orders above 10." && r.Review.Label == "Replacing statement",
		"phase %q, %d changes, summary %q, label %q, text %q, error %+v",
		r.Review.Phase, r.Review.Review, r.Review.Summary, r.Review.Label, r.Review.Text, r.Review.Error)

	prompted := len(r.Prompts) > 0 && strings.Contains(r.Prompts[0], "⟦STMT⟧SELECT order_id FROM orders⟦/STMT⟧") &&
		strings.Contains(r.Prompts[0], "keep orders above 10")
	rep.check("compose-prompt", prompted, "first prompt has the statement markers and the instruction: %v", prompted)
	rep.check("compose-run-held", !r.RunStarted && r.RunBlocked.Phase == "review" && strings.Contains(r.RunBlocked.Blocked, "Accept"),
		"run started %v, phase %q, message %q", r.RunStarted, r.RunBlocked.Phase, r.RunBlocked.Blocked)
	rep.check("compose-accept", !r.Accepted.Open && r.Accepted.Text == composeEdited && r.SavedSQL == composeEdited,
		"box open %v, text %q, saved %q", r.Accepted.Open, r.Accepted.Text, r.SavedSQL)
	rep.check("compose-stop", r.Stopped.Phase == "stopped" && r.Stopped.Error != nil && r.Stopped.Error.Text == "Stopped",
		"phase %q, error %+v", r.Stopped.Phase, r.Stopped.Error)
	rep.check("compose-answer", r.Answer.Phase == "answer" && r.Answer.Text == composeEdited,
		"phase %q, text unchanged %v, error %+v", r.Answer.Phase, r.Answer.Text == composeEdited, r.Answer.Error)
	rep.check("compose-discard", r.Discarding.Phase == "review" && strings.Contains(r.Discarding.Text, "> 20") &&
		!r.Discarded.Open && r.Discarded.Text == composeEdited,
		"under review %q (%q), after discard open %v, text %q", r.Discarding.Phase, r.Discarding.Text, r.Discarded.Open, r.Discarded.Text)

	rf := r.Refine
	rep.check("compose-refine-back", rf.Refining.Phase == "refining" && rf.Refining.InputText == "use 30" &&
		rf.Back.Phase == "review" && rf.Back.Review == 1 && strings.Contains(rf.Back.Text, "> 20") &&
		rf.Again.Phase == "refining" && rf.Again.InputText == "use 30" &&
		rf.ButtonBack.Phase == "review" && rf.ButtonBack.Review == 1 && strings.Contains(rf.ButtonBack.Text, "> 20"),
		"refining %q %q, back %q (%d, %q), again %q %q, button back %q (%d, %q)",
		rf.Refining.Phase, rf.Refining.InputText, rf.Back.Phase, rf.Back.Review, rf.Back.Text,
		rf.Again.Phase, rf.Again.InputText, rf.ButtonBack.Phase, rf.ButtonBack.Review, rf.ButtonBack.Text)
	rep.check("compose-refine-run-held", !rf.RunStarted && rf.RunHeld.Phase == "refining" && strings.Contains(rf.RunHeld.Blocked, "Accept"),
		"run started %v, phase %q, message %q", rf.RunStarted, rf.RunHeld.Phase, rf.RunHeld.Blocked)
	iv := r.InView
	inView := func(top float64) bool { return top >= 0 && top+float64(iv.Height) <= iv.ViewHeight }
	rep.check("compose-review-in-view", iv.Phase == "review" && strings.Contains(iv.Text, "> 40") &&
		iv.Line == composeChangedLine(iv.Text, "> 40") && iv.ViewHeight > 0 && inView(iv.BoxTop) && inView(iv.DOMTop) &&
		r.InViewSQL == composeEdited,
		"phase %q, box under line %d (change on %d), top %.0f by layout, %.0f by DOM, height %d of %.0f, error %+v, text after %q",
		iv.Phase, iv.Line, composeChangedLine(iv.Text, "> 40"), iv.BoxTop, iv.DOMTop, iv.Height, iv.ViewHeight, iv.Error, r.InViewSQL)
	rep.check("compose-focus-away", r.Focus.Away && r.Focus.Reply.Phase == "review" && r.Focus.CloseBack,
		"workbooks stayed focused %v, reply phase %q (error %+v), close restored editor focus %v",
		r.Focus.Away, r.Focus.Reply.Phase, r.Focus.Reply.Error, r.Focus.CloseBack)
	rep.check("compose-sessions-deleted", r.Deletes >= 4, "%d session/delete calls, want 4", r.Deletes)
	// The agent menu: Automatic, Kiro, Antigravity, Codex, fake and Off.
	rep.check("compose-settings-section", r.PrefsAgent == "fake" && r.PrefsKeepWarm == "30m" && r.PrefsAgents == 6 &&
		strings.HasPrefix(r.PrefsStatus, "fake running, "),
		"agent %q of %d, keep warm %q, status %q", r.PrefsAgent, r.PrefsAgents, r.PrefsKeepWarm, r.PrefsStatus)
	rep.check("compose-stop-agents", len(r.AgentsBefore) == 1 && r.AgentsBefore[0].Bytes > 0 && len(r.AgentsAfter) == 0,
		"before %+v, after %+v", r.AgentsBefore, r.AgentsAfter)
	rep.check("compose-turned-off", strings.Contains(r.OffFile, "[ui.compose]\nagent = \"off\"\n") && r.OffAgent == "off" &&
		r.OffBox.Phase == "stopped" && r.OffBox.Error != nil && r.OffBox.Error.Kind == "off",
		"file %q, agent %q, box %q %+v", r.OffFile, r.OffAgent, r.OffBox.Phase, r.OffBox.Error)
}
