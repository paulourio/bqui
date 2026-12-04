package smoke

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/fakeacp"
	"github.com/paulourio/bqui/internal/ui"
)

// composeAsk are the results of the Compose window (docs/compose.md,
// "When the agent asks"): two rounds of questions answered in the
// window, an edit that closes it, and a cancel.
type composeAsk struct {
	Asking       composeBox            // the box once the agent asked
	First        ui.ComposeWindowState // the window with the first round
	Second       ui.ComposeWindowState // after the second round
	Review       composeBox            // the edit under review in the box
	After        ui.ComposeWindowState // the window after the edit
	AnswerPrompt string                // the prompt with the first answers
	Cancelled    composeBox            // the box after Cancel in the window
	CancelWin    ui.ComposeWindowState
}

// composeAskTurns are the fake agent's turns for the flow, after the
// table step's.
var composeAskTurns = []fakeacp.Turn{
	{Chunks: []string{
		"<questions><intro>Active is not defined.</intro>\n",
		"<question kind=\"single\">What makes an order active?\n- paid\n- shipped\n- not cancelled\n</question>\n",
		"<question kind=\"text\">Since when?</question></questions>",
	}},
	{Chunks: []string{"<questions><question kind=\"multi\">Which columns?\n- order_id\n- status\n- total\n</question></questions>"}},
	{Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 40</replace_statement>"}},
	{Chunks: []string{"<questions><question kind=\"text\">Which table?</question></questions>"}},
}

// composeAskFlow answers two rounds of questions in the Compose window,
// discards the edit they lead to, then cancels a third round from the
// window. The agent is warm from the steps before.
func composeAskFlow(s *ui.Shell, d composeDriver) {
	r := &d.r.More.Ask

	window := func() (w ui.ComposeWindowState) {
		onMain(func() { w = s.ComposeWindow() })

		return w
	}
	waitWindow := func(cond func(ui.ComposeWindowState) bool) ui.ComposeWindowState {
		var w ui.ComposeWindowState

		waitMain(composeTimeout, func() bool { w = s.ComposeWindow(); return cond(w) })

		return w
	}

	_, before := recordCounts(d.r.record)

	d.ask("keep active orders")
	r.Asking = d.until(func(b composeBox) bool { return b.Phase == "asking" || b.Phase == "stopped" })
	r.First = waitWindow(func(w ui.ComposeWindowState) bool { return w.Open && w.Rounds == 1 && w.Key })
	d.shotWindow(r.First, "compose-window.png")

	onMain(func() {
		s.ComposeWindowAnswer(0, 2, "")
		s.ComposeWindowAnswer(1, -1, "last month")
		s.ComposeWindowPress(true)
	})
	r.Second = waitWindow(func(w ui.ComposeWindowState) bool { return w.Rounds == 2 && !w.Waiting })
	d.shotWindow(r.Second, "compose-window-2.png")

	if _, prompts := recordCounts(d.r.record); len(prompts) > len(before)+1 {
		r.AnswerPrompt = prompts[len(before)+1]
	}

	onMain(func() {
		s.ComposeWindowAnswer(0, 0, "")
		s.ComposeWindowAnswer(0, 2, "")
		s.ComposeWindowPress(true)
	})
	r.Review = d.until(settled)
	r.After = window()
	d.probe("discard", "")

	// Cancel in the window gives the box its instruction back.
	d.ask("ask again")
	d.until(func(b composeBox) bool { return b.Phase == "asking" || b.Phase == "stopped" })
	waitWindow(func(w ui.ComposeWindowState) bool { return w.Open })
	onMain(func() { s.ComposeWindowPress(false) })
	r.Cancelled = d.until(func(b composeBox) bool { return b.Phase == "typing" })
	r.CancelWin = window()
	d.probe("close", "")
}

// shotWindow captures the Compose window for a look (not checked).
func (d composeDriver) shotWindow(w ui.ComposeWindowState, name string) {
	if !w.Open {
		return
	}

	time.Sleep(settleDelay) // the zoom from the box ends

	onMain(func() {
		if err := appkit.WriteWindowPNG(w.Window, filepath.Join(d.dir, name)); err == nil {
			d.r.Shots = append(d.r.Shots, name)
		}
	})
}

func composeAskChecks(rep *Report, m composeMore) {
	r := m.Ask

	rep.check("compose-ask-window", r.Asking.Phase == "asking" && r.First.Open && r.First.Key && r.First.Rounds == 1 &&
		slices.Equal(r.First.Questions, []int{2}) && strings.HasPrefix(r.First.Title, "Compose"),
		"box %q %+v; window open %v key %v rounds %d questions %v title %q",
		r.Asking.Phase, r.Asking.Error, r.First.Open, r.First.Key, r.First.Rounds, r.First.Questions, r.First.Title)
	rep.check("compose-ask-answers", r.Second.Rounds == 2 && slices.Equal(r.Second.Questions, []int{2, 1}) &&
		strings.Contains(r.AnswerPrompt, "Answer: not cancelled") && strings.Contains(r.AnswerPrompt, "Answer: last month") &&
		!strings.Contains(r.AnswerPrompt, "⟦STMT⟧"),
		"rounds %d %v, status %q; prompt %q", r.Second.Rounds, r.Second.Questions, r.Second.Status, r.AnswerPrompt)
	rep.check("compose-ask-result", !r.After.Open && r.Review.Phase == "review" && strings.Contains(r.Review.Text, "> 40"),
		"window open %v; box %q, text %q, error %+v", r.After.Open, r.Review.Phase, r.Review.Text, r.Review.Error)
	rep.check("compose-ask-cancel", !r.CancelWin.Open && r.Cancelled.Phase == "typing" && r.Cancelled.InputText == "ask again",
		"window open %v; box %q, input %q", r.CancelWin.Open, r.Cancelled.Phase, r.Cancelled.InputText)
}
