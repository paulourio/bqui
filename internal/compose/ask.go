package compose

import (
	"context"
	"slices"
)

// This file holds the controller's side of the Compose window
// (docs/compose.md, "When the agent asks"): a reply with questions moves
// the conversation from the box to the window, the window's Submit sends
// the answers as the next turn, and the first edit or answer closes the
// window and goes back to the box.

// Respond sends the user's answers to the box's last round of questions
// as the next turn, against the same query. The answers are kept with
// the round once the agent has replied.
func (b *Box) Respond(ctx context.Context, q Questions, r Responses, progress func(Progress)) (Answer, error) {
	b.mu.Lock()
	p := b.prompt
	b.mu.Unlock()

	text, err := p.Respond(q, r)
	if err != nil {
		return Answer{}, err
	}

	return b.turn(ctx, p, text, progress)
}

// emit sends a turn's state to the Compose window while it holds the
// conversation, otherwise to the box, and only while gen is the box's
// request.
func (c *Controller) emit(st *boxState, gen int, msg Message) {
	c.mu.Lock()
	live := c.boxes[st.id] == st && st.gen == gen
	asking := st.asking
	c.mu.Unlock()

	switch {
	case !live:
	case asking:
		c.host.Window(msg)
	default:
		c.host.Send(msg)
	}
}

// ask moves the conversation to the Compose window with a new round. The
// box keeps its claim on the one-Compose rule: the request goes on. The
// page answers "asking" with "show" and the box's frame, which opens the
// window or brings it to the front with the new round.
func (c *Controller) ask(st *boxState, gen int, q Questions) {
	c.mu.Lock()
	if !st.asking {
		st.asking, st.askInstr = true, st.instr
	}

	st.rounds = append(st.rounds, Round{Questions: q})
	c.mu.Unlock()

	if !c.live(st, gen) {
		return
	}

	c.host.Send(Message{Op: "asking", ID: st.id, ElapsedS: c.elapsed(st)})
}

// endAsk closes the Compose window when a turn brought an edit or an
// answer; the rounds stay, so a Refine that asks again shows them.
func (c *Controller) endAsk(st *boxState) {
	c.mu.Lock()
	asking := st.asking
	st.asking = false
	c.mu.Unlock()

	if asking {
		c.host.Window(Message{Op: "close", ID: st.id})
	}
}

// windowMessage is the Compose window's whole state: every round of the
// box and the agent's model picker.
func (c *Controller) windowMessage(st *boxState, box *Box) Message {
	m := c.readyMessage(st.id, box)
	m.Op, m.Phase, m.Notice = "questions", "asking", ""

	c.mu.Lock()
	m.Doc, m.Instruction = st.doc, st.askInstr
	m.Rounds = make([]Round, len(st.rounds))

	for i, r := range st.rounds {
		m.Rounds[i] = Round{Questions: r.Questions}
		if r.Responses != nil {
			resp := *r.Responses
			m.Rounds[i].Responses = &resp
		}
	}
	c.mu.Unlock()

	return m
}

// asked returns the box while the Compose window holds its conversation.
func (c *Controller) asked(id int) (*boxState, *Box) {
	c.mu.Lock()
	defer c.mu.Unlock()

	st := c.boxes[id]
	if st == nil || !st.asking || st.box == nil || len(st.rounds) == 0 {
		return nil, nil
	}

	return st, st.box
}

// showWindow opens the Compose window, or brings it to the front, with
// every round of the box; rect is the box's frame, where it grows from.
func (c *Controller) showWindow(id int, rect *BoxRect) {
	if st, box := c.asked(id); st != nil {
		m := c.windowMessage(st, box)
		m.Rect = rect
		c.host.Window(m)
	}
}

// Respond sends the window's answers to the box's last round. A failure
// shows in the window, which stays open so the user can submit again. It
// never blocks.
func (c *Controller) Respond(id int, r Responses) {
	st, box := c.asked(id)
	if st == nil {
		return
	}

	if _, ok := c.claim(id); !ok {
		return
	}

	c.mu.Lock()
	instr := st.instr
	last := len(st.rounds) - 1
	q := st.rounds[last].Questions
	c.mu.Unlock()

	r.Items = slices.Clone(r.Items)
	ctx, gen := c.begin(st, instr)

	go func() {
		c.emit(st, gen, Message{Op: "state", ID: st.id, Phase: "waiting", Name: box.Profile().Name, Model: box.Model()})

		unbind := c.svc.BindTurn(ctx, st.uri, c.host)
		a, err := box.Respond(ctx, q, r, c.progress(st, gen))
		unbind()

		if err == nil {
			c.mu.Lock()
			if last < len(st.rounds) {
				st.rounds[last].Responses = &r
			}
			c.mu.Unlock()
		}

		c.finish(ctx, st, gen, box, a, err)
	}()
}

// CancelAsk ends the conversation in the Compose window: a running turn
// stops, the window closes, and the box goes back to typing with the
// instruction that led to the questions. It never blocks.
func (c *Controller) CancelAsk(id int) {
	c.mu.Lock()
	st := c.boxes[id]

	if st == nil || !st.asking {
		c.mu.Unlock()

		return
	}

	instr := st.askInstr
	st.rounds = nil
	c.mu.Unlock()

	c.cancelRequest(st) // closes the window
	c.host.Send(Message{Op: "resume", ID: id, Text: instr})
}

// SelectModel switches the box to pick p from the Compose window's
// picker, as the box's own picker does. It never blocks.
func (c *Controller) SelectModel(id int, p Pick) {
	c.selectModel(request{ID: id, Model: p.Model, Effort: p.Effort})
}
