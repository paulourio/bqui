package compose

import (
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fakeacp"
)

// nextWin waits for the next Compose window message of op (and phase,
// when given).
func (h *fakeHost) nextWin(t *testing.T, op, phase string) Message {
	t.Helper()

	timeout := time.After(10 * time.Second)

	for {
		select {
		case m := <-h.win:
			if m.Op == op && (phase == "" || m.Phase == phase) {
				return m
			}
		case <-timeout:
			t.Fatalf("no window %s/%s message", op, phase)
		}
	}
}

const askReply = "<questions><intro>Active is not defined.</intro>" +
	"<question kind=\"single\">What makes a user active?\n- ordered\n- logged in\n</question></questions>"

func askTurn(chunks ...string) fakeacp.Turn { return fakeacp.Turn{Chunks: chunks} }

// startAsk opens box 1 on ctlDoc, sends an instruction and waits for the
// first round of questions in the window.
func startAsk(t *testing.T, c *Controller, h *fakeHost) Message {
	t.Helper()

	handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql", "text": ctlDoc})
	h.next(t, "state", "ready")
	handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "cursor": 3, "instruction": "keep active users"})
	h.next(t, "asking", "")
	handle(c, map[string]any{"op": "show", "id": 1, "rect": map[string]float64{"x": 10, "y": 20, "w": 300, "h": 60}})

	m := h.nextWin(t, "questions", "asking")
	if m.Rect == nil || m.Rect.W != 300 {
		t.Errorf("rect %+v", m.Rect)
	}

	return m
}

// TestControllerAsk covers two rounds of questions answered in the
// Compose window, then an edit: the window gets every round with the
// answers sent, the answers go as follow-up turns without the query, and
// the edit closes the window and opens the review in the box.
func TestControllerAsk(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{
		askTurn(askReply),
		askTurn("<questions><question kind=\"text\">Since when?</question></questions>"),
		askTurn("<replace_document>SELECT 2;\nSELECT a FROM t;\n</replace_document>"),
	}})

	m := startAsk(t, c, h)
	if m.Doc != "/q.sql" || m.Instruction != "keep active users" || len(m.Rounds) != 1 ||
		m.Rounds[0].Questions.Items[0].Options[1] != "logged in" || m.Rounds[0].Responses != nil {
		t.Fatalf("first round %+v", m)
	}

	if !c.Busy() {
		t.Error("not busy while the window holds the request")
	}

	c.Respond(1, Responses{Items: []Response{{Choices: []int{1}, Comment: "in the app"}}})
	h.nextWin(t, "state", "waiting")
	h.next(t, "asking", "")
	handle(c, map[string]any{"op": "show", "id": 1})

	m = h.nextWin(t, "questions", "asking")
	if len(m.Rounds) != 2 || m.Rounds[0].Responses == nil || m.Rounds[0].Responses.Items[0].Choices[0] != 1 ||
		m.Rounds[1].Questions.Items[0].Kind != KindText {
		t.Fatalf("second round %+v", m.Rounds)
	}

	c.Respond(1, Responses{Items: []Response{{Text: "last month"}}, Note: "keep it simple"})
	h.nextWin(t, "close", "")
	h.next(t, "needText", "")
	handle(c, map[string]any{"op": "merge", "id": 1, "text": ctlDoc})

	if r := h.next(t, "review", "review"); len(r.Changes) == 0 {
		t.Errorf("review %+v", r)
	}

	prompts := params(t, record, "session/prompt")
	if len(prompts) != 3 {
		t.Fatalf("%d prompts", len(prompts))
	}

	if p := prompts[1]; !strings.Contains(p, `Answer: logged in\nComment: in the app`) || strings.Contains(p, "SELECT a FROM t") {
		t.Errorf("first answers %s", p)
	}

	if p := prompts[2]; !strings.Contains(p, `1. Since when?\nAnswer: last month\nAnything else: keep it simple`) {
		t.Errorf("second answers %s", p)
	}
}

// TestControllerAskCancel covers closing the window while an answer turn
// runs: the turn stops, the window closes, the box gets the instruction
// back, and the one-Compose claim is free.
func TestControllerAskCancel(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{askTurn(askReply), {Hang: true}}})

	startAsk(t, c, h)
	c.Respond(1, Responses{Items: []Response{{Choices: []int{0}}}})
	h.nextWin(t, "state", "waiting")

	c.CancelAsk(1)
	h.nextWin(t, "close", "")

	if m := h.next(t, "resume", ""); m.Text != "keep active users" {
		t.Errorf("resume %+v", m)
	}

	if c.Busy() {
		t.Error("busy after cancel")
	}

	h.quiet(t, 200*time.Millisecond)
	c.CancelAsk(1) // a second cancel does nothing

	select {
	case m := <-h.win:
		t.Errorf("window message after cancel: %+v", m)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestControllerAskFailure covers a failed answer turn: the failure goes
// to the window, not the box, the claim stays, and Submit again sends
// the answers.
func TestControllerAskFailure(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{
		askTurn(askReply),
		{Error: &fakeacp.RPCError{Code: -32603, Message: "quota exceeded"}},
		askTurn("<answer>Done.</answer>"),
	}})

	startAsk(t, c, h)
	c.Respond(1, Responses{Items: []Response{{Choices: []int{0}}}})

	if m := h.nextWin(t, "state", "stopped"); m.Error == nil || !strings.Contains(m.Error.Text, "quota") {
		t.Fatalf("stopped %+v", m)
	}

	if !c.Busy() {
		t.Error("claim released after a failed answer turn")
	}

	c.Respond(1, Responses{Items: []Response{{Choices: []int{0}}}})
	h.nextWin(t, "close", "")

	if m := h.next(t, "answer", "answer"); m.Text != "Done." {
		t.Errorf("answer %+v", m)
	}

	if n := len(params(t, record, "session/prompt")); n != 3 {
		t.Errorf("%d prompts", n)
	}
}

// TestControllerAskBounds covers answers over the bound: the window shows
// the limit and nothing is sent.
func TestControllerAskBounds(t *testing.T) {
	c, h, record := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{askTurn(askReply)}})

	startAsk(t, c, h)
	c.Respond(1, Responses{Note: strings.Repeat("x", MaxResponseRunes+1)})

	if m := h.nextWin(t, "state", "stopped"); m.Error == nil || m.Error.Text != string(ErrLongResponse) {
		t.Fatalf("stopped %+v", m)
	}

	if n := len(params(t, record, "session/prompt")); n != 1 {
		t.Errorf("%d prompts", n)
	}
}

// TestControllerAskClose covers the box closing while the window is open
// (its query closed): the window closes too; Show brings it back before.
func TestControllerAskClose(t *testing.T) {
	c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{askTurn(askReply)}})

	startAsk(t, c, h)
	handle(c, map[string]any{"op": "show", "id": 1})

	if m := h.nextWin(t, "questions", ""); len(m.Rounds) != 1 {
		t.Errorf("show %+v", m)
	}

	handle(c, map[string]any{"op": "close", "id": 1})
	h.nextWin(t, "close", "")

	if c.Busy() {
		t.Error("busy after close")
	}
}
