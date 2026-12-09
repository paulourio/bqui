package smoke

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/ui"
)

// composeMultiline is a three-line instruction.
const composeMultiline = "what does this query do?\nanswer in one line\nno SQL"

// composeMore are the results of the steps after the main flow.
type composeMore struct {
	InputOne, InputMulti int // the field's height with one and three lines

	// Status bar: answers that arrive while another query is shown.
	ReadyMessage, FailedMessage string
	ReadyBack, FailedBack       composeBox
	ReadyPath, FailedPath       bool // the click opened the Compose query

	// Model picker in the status bar.
	SegTitle, SegTitleAfter string
	SegModels               []string
	ModelFile               string
	// Effort levels: the entries with a submenu, whether its level was
	// there to choose, the segment and the user file after.
	SegLevels             []string
	LevelChosen           bool
	LevelTitle, LevelFile string
	ModelBox              composeBox

	// Retry when bqui comes back to the front.
	RetryMissing, RetrySoon, RetryReady composeBox

	// Failures: a CLI that exits at once, and no CLI at all, with the
	// status bar segment's title after each (✕) and after a success (✦).
	Broken, NoCLI                          composeBox
	BrokenSegment, NoCLISegment, OKSegment string

	// The box's model picker and Compose from a table's menu.
	Table composeTable

	// The Compose window.
	Ask   composeAsk
	Tools composeTools
}

// waitStatus waits for a status bar message starting with prefix.
func waitStatus(s *ui.Shell, prefix string) string {
	var text string

	waitMain(composeTimeout, func() bool {
		for _, m := range s.LastMessages() {
			if strings.HasPrefix(m.Text, prefix) {
				text = m.Text

				return true
			}
		}

		return false
	})

	return text
}

// composeStatusFlow sends a request, moves to another query before the
// answer arrives, and follows the status bar message back: once for an
// answer, once for a failure.
func composeStatusFlow(s *ui.Shell, d composeDriver) {
	r := d.r

	q, ok := s.Workspace.CurrentQuery()
	if !ok {
		r.Err = "no query for the status bar step"

		return
	}

	other, err := s.Workspace.Library().CreateQuery(q.Workbook, "SELECT 'other'")
	if err != nil {
		r.Err = err.Error()

		return
	}

	defer func() {
		_ = os.Remove(other.Path)

		onMain(s.Workbooks.Reload)
	}()

	back := func() bool {
		cur, _ := s.Workspace.CurrentQuery()

		return cur.Path == q.Path
	}

	// The delayed edit arrives while "other" is shown.
	d.ask("lower the bound")
	onMain(func() { s.OpenLibraryQuery(other.Path) })
	r.More.ReadyMessage = waitStatus(s, "Compose ready in ")
	onMain(s.ClickStatus)
	waitMain(loadTimeout, back)
	r.More.ReadyBack = d.until(func(b composeBox) bool { return b.Phase == "review" || b.Phase == "stopped" })
	onMain(func() { r.More.ReadyPath = back() })
	d.probe("discard", "")

	// The delayed error arrives while "other" is shown.
	d.ask("lower it again")
	onMain(func() { s.OpenLibraryQuery(other.Path) })
	r.More.FailedMessage = waitStatus(s, "Compose failed in ")
	onMain(s.ClickStatus)
	waitMain(loadTimeout, back)
	r.More.FailedBack = d.until(func(b composeBox) bool { return b.Phase == "stopped" && b.Open })
	onMain(func() { r.More.FailedPath = back() })
	d.probe("close", "")
}

// composeModelFlow reads the status bar's Compose segment, picks a
// model's effort level from its submenu, then another model; the next
// box uses it.
func composeModelFlow(s *ui.Shell, d composeDriver, user string) {
	r := d.r

	onMain(func() {
		var items []compose.MenuItem

		r.More.SegTitle, items = s.ComposeSegmentState()

		for _, it := range items {
			if it.Action == compose.MenuModel {
				r.More.SegModels = append(r.More.SegModels, it.Title)
			}

			// A model's effort levels; Ghost Text's modes are not levels.
			if len(it.Items) > 0 && it.Items[0].Action == compose.MenuModel {
				r.More.SegLevels = append(r.More.SegLevels, it.Title)
			}
		}
	})

	// The level, chosen in the real submenu, saves model and effort.
	onMain(func() { r.More.LevelChosen = s.ChooseComposeLevel("Deep 1", "Low") })
	waitMain(loadTimeout, func() bool {
		r.More.LevelTitle, _ = s.ComposeSegmentState()

		return strings.HasSuffix(r.More.LevelTitle, "Deep 1 (Low)")
	})

	if b, err := os.ReadFile(user); err == nil {
		r.More.LevelFile = string(b)
	}

	onMain(func() { s.SetComposeModel("fake", compose.Pick{Model: "small-1"}) })

	if b, err := os.ReadFile(user); err == nil {
		r.More.ModelFile = string(b)
	}

	waitMain(loadTimeout, func() bool {
		r.More.SegTitleAfter, _ = s.ComposeSegmentState()

		return strings.HasSuffix(r.More.SegTitleAfter, "Small 1")
	})

	d.probe("open", "")
	r.More.ModelBox = d.until(func(b composeBox) bool { return b.Agent != nil || b.Phase == "stopped" })
	d.probe("close", "")
}

// composeRetryFlow points the agent at a CLI that is not there yet: the
// box shows it missing; coming back to bqui at once does not retry (the
// backoff); once the CLI exists and the wait has passed, coming back
// makes the box ready.
func composeRetryFlow(s *ui.Shell, d composeDriver, user string) {
	r := d.r
	dir := filepath.Dir(filepath.Dir(user)) // the smoke folder

	exe, err := os.Executable()
	if err != nil {
		r.Err = err.Error()

		return
	}

	later := filepath.Join(dir, "compose-agent-later")
	_ = os.Remove(later)

	defer func() { _ = os.Remove(later) }()

	restore := writeComposeAgent(user, "fake", later, dir)
	defer func() {
		restore()
		onMain(s.ApplyUserSettings)
	}()

	onMain(s.ApplyUserSettings)

	d.probe("open", "")
	r.More.RetryMissing = d.until(func(b composeBox) bool { return b.Phase == "stopped" })
	failed := time.Now()

	onMain(s.DidBecomeActive)
	time.Sleep(500 * time.Millisecond)
	r.More.RetrySoon = d.probe("", "")

	if err := os.Symlink(exe, later); err != nil {
		r.Err = err.Error()

		return
	}

	time.Sleep(time.Until(failed.Add(5500 * time.Millisecond)))
	onMain(s.DidBecomeActive)
	r.More.RetryReady = d.until(func(b composeBox) bool { return b.Agent != nil })
	r.More.OKSegment = segmentTitle(s, "✦")
	d.probe("close", "")
}

// writeComposeAgent rewrites the user file so agent key runs path as the
// fake agent with the flow's script; restore puts the old file back.
func writeComposeAgent(user, key, path, dir string) (restore func()) {
	old, _ := os.ReadFile(user)
	conf := fmt.Sprintf("[ui.compose]\nagent = %q\n\n[ui.compose.agents.%s]\ncommand = [%q, %q, %q, %q, %q, %q]\n",
		key, key, path, "--fake-acp", "-script", filepath.Join(dir, "compose-script.json"),
		"-record", filepath.Join(dir, "compose-record.jsonl"))
	_ = os.WriteFile(user, []byte(conf), filePerm)

	return func() { _ = os.WriteFile(user, old, filePerm) } //nolint:gosec // the smoke run's own settings file
}

// composeFailuresFlow checks a CLI that exits at once, then no CLI at
// all: agent "auto" with every built-in profile overridden to a
// non-existent absolute path through [ui.compose.agents] (avoiding
// process-wide os.Setenv mutation while AppKit and WebKit threads run).
func composeFailuresFlow(s *ui.Shell, d composeDriver, user string) {
	r := d.r
	dir := filepath.Dir(filepath.Dir(user))
	old, _ := os.ReadFile(user)

	defer func() {
		_ = os.WriteFile(user, old, filePerm) //nolint:gosec // the smoke run's own settings file
		onMain(s.ApplyUserSettings)
	}()

	broken := "[ui.compose]\nagent = \"broken\"\n\n[ui.compose.agents.broken]\ncommand = [\"/usr/bin/false\"]\n"
	_ = os.WriteFile(user, []byte(broken), filePerm)

	onMain(s.ApplyUserSettings)
	d.probe("open", "")
	r.More.Broken = d.until(func(b composeBox) bool { return b.Phase == "stopped" })
	r.More.BrokenSegment = segmentTitle(s, "✕")
	d.probe("close", "")

	missingKiro := filepath.Join(dir, "compose-missing-kiro")
	missingAgy := filepath.Join(dir, "compose-missing-agy")
	_ = os.Remove(missingKiro)
	_ = os.Remove(missingAgy)

	noCLI := fmt.Sprintf("[ui.compose]\nagent = \"auto\"\n\n[ui.compose.agents.kiro]\ncommand = [%q]\n\n[ui.compose.agents.agy]\ncommand = [%q]\n",
		missingKiro, missingAgy)
	_ = os.WriteFile(user, []byte(noCLI), filePerm)

	onMain(s.ApplyUserSettings)
	d.probe("open", "")
	r.More.NoCLI = d.until(func(b composeBox) bool { return b.Phase == "stopped" })
	r.More.NoCLISegment = segmentTitle(s, "✕")
	d.probe("close", "")
}

// segmentTitle waits for the status bar's Compose segment to start with
// icon, and returns its title.
func segmentTitle(s *ui.Shell, icon string) string {
	var title string

	waitMain(loadTimeout, func() bool {
		title, _ = s.ComposeSegmentState()

		return strings.HasPrefix(title, icon)
	})

	return title
}

func composeMoreChecks(rep *Report, r composeResult) {
	m := r.More
	composeTableChecks(rep, m)
	composeAskChecks(rep, m)
	composeToolsChecks(rep, m)

	multiPrompt := len(r.Prompts) > 2 && strings.Contains(r.Prompts[2], "<instruction>\n"+composeMultiline+"\n</instruction>")

	rep.check("compose-multiline", m.InputMulti > m.InputOne && m.InputOne > 0 && multiPrompt,
		"field %d px with one line, %d px with three; prompt carries the three lines: %v", m.InputOne, m.InputMulti, multiPrompt)
	rep.check("compose-status-ready", strings.HasPrefix(m.ReadyMessage, "Compose ready in ") && !strings.Contains(m.ReadyMessage, "Edited") && m.ReadyPath &&
		m.ReadyBack.Phase == "review", "message %q, back %v, phase %q", m.ReadyMessage, m.ReadyPath, m.ReadyBack.Phase)
	rep.check("compose-status-failed", strings.Contains(m.FailedMessage, "Quota exceeded for today") && m.FailedPath &&
		m.FailedBack.Error != nil && strings.Contains(m.FailedBack.Error.Text, "Quota exceeded"),
		"message %q, back %v, box %+v", m.FailedMessage, m.FailedPath, m.FailedBack.Error)
	rep.check("compose-model-levels", slices.Equal(m.SegLevels, []string{"Deep 1"}) && m.LevelChosen &&
		m.LevelTitle == "✦ fake · Deep 1 (Low)" && strings.Contains(m.LevelFile, `model = "deep-1"`) &&
		strings.Contains(m.LevelFile, `effort = "low"`),
		"submenus %q, chosen %v, segment %q, file has deep-1 %v and low %v", m.SegLevels, m.LevelChosen, m.LevelTitle,
		strings.Contains(m.LevelFile, `"deep-1"`), strings.Contains(m.LevelFile, `"low"`))
	rep.check("compose-model-picker", m.SegTitle == "✦ fake · Big 1" &&
		slices.Equal(m.SegModels, []string{"Big 1", "Small 1", "Low", "High"}) &&
		strings.Contains(m.ModelFile, "model = \"small-1\"") && strings.Contains(m.ModelFile, `effort = ""`) &&
		m.SegTitleAfter == "✦ fake · Small 1" &&
		m.ModelBox.Agent != nil && m.ModelBox.Agent.Model == "Small 1",
		"segment %q %q -> %q, file has model %v, box %+v", m.SegTitle, m.SegModels, m.SegTitleAfter,
		strings.Contains(m.ModelFile, "small-1"), m.ModelBox.Agent)
	rep.check("compose-retry-on-return", m.RetryMissing.Error != nil && m.RetryMissing.Error.Kind == "notfound" &&
		m.RetrySoon.Retries == 0 && m.RetrySoon.Phase == "stopped" && m.RetryReady.Agent != nil && m.RetryReady.Retries == 1,
		"missing %+v; at once: %d retries, %q; after the wait: %d retries, agent %v",
		m.RetryMissing.Error, m.RetrySoon.Retries, m.RetrySoon.Phase, m.RetryReady.Retries, m.RetryReady.Agent != nil)
	rep.check("compose-broken-cli", m.Broken.Error != nil && m.Broken.Error.Kind == "broken" &&
		strings.Contains(m.Broken.Error.Text, "exited"), "box %+v", m.Broken.Error)
	rep.check("compose-no-cli", m.NoCLI.Error != nil && m.NoCLI.Error.Kind == "nocli" &&
		strings.HasPrefix(m.NoCLI.Error.Text, "No agent found"), "box %+v", m.NoCLI.Error)
	rep.check("compose-segment-icon", m.BrokenSegment == "✕ broken" && m.NoCLISegment == "✕ Compose" &&
		strings.HasPrefix(m.OKSegment, "✦ fake"),
		"broken %q, no CLI %q, after a start %q", m.BrokenSegment, m.NoCLISegment, m.OKSegment)
}
