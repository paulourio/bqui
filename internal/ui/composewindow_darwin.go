//go:build darwin

package ui

import (
	"fmt"
	"strconv"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

// Size of the Compose window and its inset.
const (
	composeWinWidth  = 600
	composeWinHeight = 620
	composeWinInset  = 16
	// commandKeyMask is NSEventModifierFlagCommand, for Submit's ⌘⏎.
	commandKeyMask = uint64(1 << 20)
)

// composeWindow is the Compose window (docs/compose.md, "When the agent
// asks"): the conversation of one Compose box while the agent asks
// questions, one form per round. It is AppKit controls in a view list,
// with no web view. The shell creates it on the first round and frees it
// when it closes; nothing of it exists while no agent asks.
type composeWindow struct {
	s      *Shell
	id     int // the Compose box
	window objc.ID
	list   *appkit.ViewList
	// cells are the list's rows, retained: the instruction, then one per
	// round.
	cells  []objc.ID
	header objc.ID
	rounds []*roundView

	agent, model, status, submit, cancel objc.ID
	modelIDs                             []compose.Pick

	waiting bool
	// quiet is set when the controller closed the window (a result, a
	// closed box): closing then cancels nothing.
	quiet bool
}

// roundView is the form of one round of questions.
type roundView struct {
	q        compose.Questions
	items    []questionView
	note     objc.ID
	controls []objc.ID // every control, for disabling
}

// questionView holds one question's controls: radio buttons or check
// boxes, or a text field, and the comment field behind Add Comment.
type questionView struct {
	choices    []objc.ID
	text       objc.ID
	comment    objc.ID
	addComment objc.ID
}

// onComposeWindow takes a message for the Compose window (main thread).
func (s *Shell) onComposeWindow(m compose.Message) {
	w := s.composeWin

	switch m.Op {
	case "questions":
		created := false

		if w != nil && w.id != m.ID {
			w.closeQuietly()
			w = nil
		}

		if w == nil {
			w = s.newComposeWindow(m.ID, m.Doc)
			s.composeWin, created = w, true
		}

		w.update(m)
		w.present(m.Rect, created)
	case "state":
		if w != nil && w.id == m.ID {
			w.state(m)
		}
	case "close":
		if w != nil && w.id == m.ID {
			w.closeQuietly()
		}
	}
}

func (s *Shell) newComposeWindow(id int, doc string) *composeWindow {
	w := &composeWindow{s: s, id: id}

	title := "Compose"
	if _, name, ok := s.resolveComposeDoc(doc); ok && name != "" {
		title += " · " + name
	} else if !ok {
		s.resolveComposeDocLater(doc, func(_, name string) {
			if s.composeWin == w && name != "" {
				objc.Msg(w.window, "setTitle:", objc.String("Compose · "+name))
			}
		})
	}

	w.window = appkit.NewPlainWindow(title, appkit.MakeRect(0, 0, composeWinWidth, composeWinHeight))
	objc.Msg(w.window, "setContentMinSize:", objc.Size{Width: 420, Height: 320})

	content := objc.Msg(w.window, "contentView")
	appkit.SetIdentifier(content, "compose-window")

	w.header = objc.Retain(appkit.WrappingLabel("", 0))
	objc.Msg(w.header, "setFont:", objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", appkit.UISize(13)))
	w.cells = []objc.ID{objc.Retain(appkit.ListCell(w.header, 0))}
	objc.Release(w.header) // the cell keeps it

	w.list = appkit.NewViewList(func() int { return len(w.cells) }, func(i int) objc.ID {
		if i < 0 || i >= len(w.cells) {
			return objc.Nil
		}

		return w.cells[i]
	})
	appkit.SetIdentifier(w.list.View, "compose-window-list")

	w.agent = appkit.SecondaryLabel("")
	w.model = appkit.PopUp(nil, -1, w.pickModel)
	appkit.SetIdentifier(w.model, "compose-window-model")
	w.status = appkit.SecondaryLabel("")
	appkit.SetIdentifier(w.status, "compose-window-status")
	appkit.SetHuggingPriority(w.status, 0, 1)
	appkit.SetCompressionResistance(w.status, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	w.cancel = appkit.Button("Cancel", w.closeAndCancel)
	objc.Msg(w.cancel, "setKeyEquivalent:", objc.String("\x1b"))
	appkit.SetIdentifier(w.cancel, "compose-window-cancel")

	w.submit = appkit.Button("Submit ⌘⏎", w.send)
	objc.Msg(w.submit, "setKeyEquivalent:", objc.String("\r"))
	objc.Msg(w.submit, "setKeyEquivalentModifierMask:", commandKeyMask)
	objc.Msg(w.submit, "setBezelColor:", appkit.SystemColor("controlAccentColor"))
	appkit.SetIdentifier(w.submit, "compose-window-submit")

	foot := appkit.HStack(8, w.agent, w.model, w.status, w.cancel, w.submit)

	for _, v := range []objc.ID{w.list.Scroll, foot} {
		appkit.UseAutoLayout(v)
		objc.Msg(content, "addSubview:", v)
	}

	c := appkit.Anchor
	appkit.Activate(
		appkit.Equal(c(w.list.Scroll, "topAnchor"), c(content, "topAnchor"), composeWinInset),
		appkit.Equal(c(w.list.Scroll, "leadingAnchor"), c(content, "leadingAnchor"), composeWinInset),
		appkit.Equal(c(w.list.Scroll, "trailingAnchor"), c(content, "trailingAnchor"), -composeWinInset),
		appkit.Equal(c(foot, "topAnchor"), c(w.list.Scroll, "bottomAnchor"), 12),
		appkit.Equal(c(foot, "leadingAnchor"), c(content, "leadingAnchor"), composeWinInset),
		appkit.Equal(c(foot, "trailingAnchor"), c(content, "trailingAnchor"), -composeWinInset),
		appkit.Equal(c(foot, "bottomAnchor"), c(content, "bottomAnchor"), -12),
	)

	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})

	return w
}

// present shows the window. A new one grows out of the box's frame,
// when the box is shown, to its place over the editor window.
func (w *composeWindow) present(rect *compose.BoxRect, created bool) {
	if !created {
		objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)

		return
	}

	final := w.finalFrame()

	start, ok := w.boxFrame(rect)
	if !ok {
		objc.Msg(w.window, "setFrame:display:", final, false)
		objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)

		return
	}

	objc.Msg(w.window, "setFrame:display:", start, false)
	objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)
	objc.Msg(objc.Msg(w.window, "animator"), "setFrame:display:", final, true)
}

// finalFrame centers the window over the editor window, within it.
func (w *composeWindow) finalFrame() appkit.Rect {
	ed := objc.Send[appkit.Rect](w.s.Window, "frame")
	width := min(composeWinWidth, ed.Size.Width-40)
	height := min(composeWinHeight, ed.Size.Height-40)
	width, height = max(width, 420), max(height, 320)

	return appkit.MakeRect(ed.Origin.X+(ed.Size.Width-width)/2, ed.Origin.Y+(ed.Size.Height-height)/2, width, height)
}

// boxFrame converts the box's frame in the page to the screen.
func (w *composeWindow) boxFrame(rect *compose.BoxRect) (appkit.Rect, bool) {
	ed := w.s.Editor
	if rect == nil || rect.W <= 0 || rect.H <= 0 || ed == nil || ed.Web == nil {
		return appkit.Rect{}, false
	}

	web := ed.Web.View
	win := objc.Msg(web, "window")

	if win == objc.Nil {
		return appkit.Rect{}, false
	}

	inWin := objc.Send[appkit.Rect](web, "convertRect:toView:", appkit.MakeRect(rect.X, rect.Y, rect.W, rect.H), objc.Nil)

	return objc.Send[appkit.Rect](win, "convertRectToScreen:", inWin), true
}

// update shows the box's instruction, its rounds and the model picker.
// Rounds already shown stay; one answered since is disabled, and new
// ones are added below and scrolled into view.
func (w *composeWindow) update(m compose.Message) {
	appkit.SetString(w.header, "✦ "+m.Instruction)
	w.agentInfo(m)

	added := false

	for i, r := range m.Rounds {
		if i < len(w.rounds) {
			if r.Responses != nil {
				w.rounds[i].freeze()
			}

			continue
		}

		rv := w.buildRound(i, r.Questions)
		if r.Responses != nil {
			rv.apply(*r.Responses)
			rv.freeze()
		}

		w.rounds = append(w.rounds, rv)
		added = true
	}

	// Show (the box's button) sends the same rounds again: a turn that
	// runs keeps its state.
	if !added {
		return
	}

	w.list.Reload()
	w.setWaiting(false)
	w.setStatus("", false)
	w.list.ScrollToRow(len(w.cells) - 1)
	w.focusRound()
}

// buildRound makes the form of round n and adds its row.
func (w *composeWindow) buildRound(n int, q compose.Questions) *roundView {
	rv := &roundView{q: q}

	var views []objc.ID

	if n > 0 {
		views = append(views, separator())
	}

	if q.Intro != "" {
		views = append(views, appkit.WrappingLabel(q.Intro, 0))
	}

	if q.Cut {
		cut := appkit.WrappingLabel(fmt.Sprintf("The agent asked more than this window shows: at most %d questions "+
			"with %d options each.", compose.MaxQuestions, compose.MaxOptions), 0)
		objc.Msg(cut, "setTextColor:", appkit.SystemColor("secondaryLabelColor"))
		views = append(views, cut)
	}

	for i, item := range q.Items {
		qv, vs := w.buildQuestion(rv, i, item)
		rv.items = append(rv.items, qv)
		views = append(views, vs...)
	}

	rv.note = textField("Anything else (optional)")
	appkit.SetIdentifier(rv.note, "compose-window-note")
	rv.controls = append(rv.controls, rv.note)
	views = append(views, rv.note)

	cell := objc.Retain(appkit.ListCell(appkit.VStack(10, 0, views...), 0))
	appkit.SetIdentifier(cell, "compose-window-round-"+strconv.Itoa(n))
	w.cells = append(w.cells, cell)

	return rv
}

// buildQuestion makes one question's views.
func (w *composeWindow) buildQuestion(rv *roundView, i int, item compose.Question) (questionView, []objc.ID) {
	var qv questionView

	title := strconv.Itoa(i+1) + ".  " + item.Text
	if item.Text == "" {
		title = strconv.Itoa(i+1) + ".  Your reply"
	}

	if item.Kind == compose.KindMulti {
		title += "  (choose any)"
	}

	label := appkit.WrappingLabel(title, 0)
	objc.Msg(label, "setFont:", objc.Msg(objc.Cls("NSFont"), "boldSystemFontOfSize:", appkit.UISize(13)))
	views := []objc.ID{label}

	switch item.Kind {
	case compose.KindText:
		qv.text = textField("Your answer")
		rv.controls = append(rv.controls, qv.text)
		views = append(views, qv.text)

		return qv, views
	case compose.KindMulti:
		for _, o := range item.Options {
			qv.choices = append(qv.choices, appkit.Checkbox(o, false, nil))
		}
	default:
		for _, o := range item.Options {
			qv.choices = append(qv.choices, appkit.Radio(o, false, nil))
		}
	}

	for j, b := range qv.choices {
		appkit.SetToolTip(b, item.Options[j])
		objc.Msg(objc.Msg(b, "cell"), "setLineBreakMode:", uint64(4)) // NSLineBreakByTruncatingTail
		appkit.SetCompressionResistance(b, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	}

	rv.controls = append(rv.controls, qv.choices...)
	// Radio buttons group by superview, so each question has its own.
	views = append(views, appkit.VStack(4, 0, qv.choices...))

	qv.comment = textField("Comment")
	appkit.SetHidden(qv.comment, true)

	comment := qv.comment

	var add objc.ID

	add = appkit.Button("Add Comment…", func() {
		appkit.SetHidden(add, true)
		appkit.SetHidden(comment, false)
		w.list.RefreshHeights()
		objc.Msg(w.window, "makeFirstResponder:", comment)
	})
	qv.addComment = add
	objc.Msg(add, "setBordered:", false)
	objc.Msg(add, "setContentTintColor:", appkit.SystemColor("linkColor"))

	rv.controls = append(rv.controls, qv.comment, add)
	views = append(views, appkit.HStack(0, add, appkit.NewView()), qv.comment)

	return qv, views
}

func textField(placeholder string) objc.ID {
	f := objc.Msg(objc.Cls("NSTextField"), "textFieldWithString:", objc.String(""))
	objc.Msg(f, "setPlaceholderString:", objc.String(placeholder))
	appkit.FitUIFont(f)
	appkit.UseAutoLayout(f)

	return f
}

func separator() objc.ID {
	b := objc.New("NSBox")
	objc.Msg(b, "setBoxType:", int64(2)) // NSBoxSeparator
	appkit.UseAutoLayout(b)

	return objc.Msg(b, "autorelease")
}

// focusRound puts the focus in the last round: its first text field, or
// its first option.
func (w *composeWindow) focusRound() {
	if len(w.rounds) == 0 {
		return
	}

	for _, q := range w.rounds[len(w.rounds)-1].items {
		target := q.text
		if len(q.choices) > 0 {
			target = q.choices[0]
		}

		if target != objc.Nil {
			objc.Msg(w.window, "makeFirstResponder:", target)

			return
		}
	}
}

// collect reads the round's answers.
func (rv *roundView) collect() compose.Responses {
	r := compose.Responses{Note: appkit.StringValue(rv.note)}

	for _, q := range rv.items {
		var res compose.Response

		for j, b := range q.choices {
			if appkit.Checked(b) {
				res.Choices = append(res.Choices, j)
			}
		}

		if q.text != objc.Nil {
			res.Text = appkit.StringValue(q.text)
		}

		if q.comment != objc.Nil {
			res.Comment = appkit.StringValue(q.comment)
		}

		r.Items = append(r.Items, res)
	}

	return r
}

// apply shows answers already sent, for a window opened again after a
// Refine.
func (rv *roundView) apply(r compose.Responses) {
	appkit.SetString(rv.note, r.Note)

	for i, q := range rv.items {
		if i >= len(r.Items) {
			break
		}

		res := r.Items[i]
		for _, c := range res.Choices {
			if c >= 0 && c < len(q.choices) {
				appkit.SetChecked(q.choices[c], true)
			}
		}

		if q.text != objc.Nil {
			appkit.SetString(q.text, res.Text)
		}

		if q.comment != objc.Nil && res.Comment != "" {
			appkit.SetString(q.comment, res.Comment)
			appkit.SetHidden(q.comment, false)
			appkit.SetHidden(q.addComment, true)
		}
	}
}

// freeze disables an answered round; its controls keep the values sent.
func (rv *roundView) freeze() {
	rv.enable(false)

	for _, q := range rv.items {
		if q.addComment != objc.Nil {
			appkit.SetHidden(q.addComment, true)
		}
	}
}

func (rv *roundView) enable(on bool) {
	for _, c := range rv.controls {
		appkit.SetEnabled(c, on)
	}
}

// agentInfo shows the agent and the model picker; an agent that offers
// one model or none shows its model as a disabled pop-up.
func (w *composeWindow) agentInfo(m compose.Message) {
	if m.Name != "" {
		appkit.SetString(w.agent, m.Name)
	}

	titles, ids, sel := []string{}, []compose.Pick{}, -1

	add := func(title string, p compose.Pick) {
		if p.Model == m.ModelID && (p.Effort == "" || m.Effort == "" || p.Effort == m.Effort) {
			sel = len(ids)
		}

		titles, ids = append(titles, title), append(ids, p)
	}

	// A model with effort levels lists one entry per level, such as
	// "Claude Opus 5.5 (High)".
	for _, mc := range m.Models {
		if len(mc.Levels) == 0 {
			add(cmpOr(mc.Name, mc.ID), compose.Pick{Model: mc.ID})
		}

		for _, l := range mc.Levels {
			add(cmpOr(mc.Name, mc.ID)+" ("+l.Name+")", compose.Pick{Model: l.ID, Effort: l.Effort})
		}
	}

	if len(titles) < 2 {
		titles, ids, sel = []string{cmpOr(m.Model, "default model")}, nil, 0
	}

	w.modelIDs = ids
	appkit.SetPopUpItems(w.model, titles, max(sel, 0))
	appkit.SetEnabled(w.model, len(ids) > 1 && !w.waiting)

	if m.Warning != "" {
		w.setStatus(m.Warning, true)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

// pickModel switches the box's model from the window's picker.
func (w *composeWindow) pickModel(i int) {
	if i < 0 || i >= len(w.modelIDs) || w.s.Editor == nil || w.s.Editor.compose == nil {
		return
	}

	w.setStatus("Switching to "+objc.GoString(objc.Msg(w.model, "titleOfSelectedItem"))+"…", false)
	w.s.Editor.compose.SelectModel(w.id, w.modelIDs[i])
}

// send submits the last round's answers.
func (w *composeWindow) send() {
	if w.waiting || len(w.rounds) == 0 || w.s.Editor == nil || w.s.Editor.compose == nil {
		return
	}

	w.setWaiting(true)
	w.setStatus("Sending…", false)
	w.s.Editor.compose.Respond(w.id, w.rounds[len(w.rounds)-1].collect())
}

// state shows a turn's progress or failure.
func (w *composeWindow) state(m compose.Message) {
	switch m.Phase {
	case "waiting":
		w.setWaiting(true)
		w.setStatus("Waiting for "+cmpOr(m.Name, "the agent")+"…", false)
	case "receiving":
		w.setWaiting(true)
		w.setStatus(fmt.Sprintf("%s… %.0f s", cmpOr(m.Label, "Receiving"), m.ElapsedS), false)
	case "stopped":
		w.setWaiting(false)

		text := "Stopped"
		if m.Error != nil {
			text = m.Error.Text
		}

		w.setStatus("✕ "+text, true)
	case "ready":
		w.agentInfo(m)

		if m.Warning == "" {
			w.setStatus("", false)
		}
	}
}

// setWaiting disables the open round, Submit and the picker while a turn
// runs.
func (w *composeWindow) setWaiting(on bool) {
	w.waiting = on

	if n := len(w.rounds); n > 0 {
		w.rounds[n-1].enable(!on)
	}

	appkit.SetEnabled(w.submit, !on)
	appkit.SetEnabled(w.model, !on && len(w.modelIDs) > 1)
}

func (w *composeWindow) setStatus(text string, failed bool) {
	appkit.SetString(w.status, text)
	appkit.SetToolTip(w.status, text)

	color := "secondaryLabelColor"
	if failed {
		color = "systemRedColor"
	}

	objc.Msg(w.status, "setTextColor:", appkit.SystemColor(color))
}

// closeAndCancel is Cancel: closing the window cancels the Compose.
func (w *composeWindow) closeAndCancel() { objc.Msg(w.window, "performClose:", objc.Nil) }

// closeQuietly closes the window for the controller, cancelling nothing.
func (w *composeWindow) closeQuietly() {
	w.quiet = true
	objc.Msg(w.window, "close")
}

// closed runs in windowWillClose:. A close the user made (Cancel, Esc,
// ⌘W, the close button) cancels the Compose; then the window and its
// views are freed.
func (w *composeWindow) closed() {
	if !w.quiet && w.s.Editor != nil && w.s.Editor.compose != nil {
		w.s.Editor.compose.CancelAsk(w.id)
	}

	if w.s.composeWin == w {
		w.s.composeWin = nil
	}

	win, cells := w.window, w.cells
	w.window, w.cells, w.rounds = objc.Nil, nil, nil

	if w.s.Window != objc.Nil && objc.Send[bool](w.s.Window, "isVisible") {
		objc.Msg(w.s.Window, "makeKeyAndOrderFront:", objc.Nil)
	}

	// Freed even when the editor window closed first (Shell.main would
	// skip it).
	objc.Main(func() { // app-wide: after the window
		appkit.DetachContent(win)

		for _, c := range cells {
			objc.Release(c)
		}

		objc.Release(win)
	})
}

// closeComposeWindow closes the window with its editor window.
func (s *Shell) closeComposeWindow() {
	if s.composeWin != nil {
		s.composeWin.closeQuietly()
	}
}

// ComposeWindowState is what the Compose window shows (smoke checks).
type ComposeWindowState struct {
	Window             objc.ID
	Open, Waiting, Key bool
	ID, Rounds         int
	Title, Status      string
	Questions          []int // per round, the number of questions
}

// ComposeWindow reports the Compose window (smoke checks; main thread).
func (s *Shell) ComposeWindow() ComposeWindowState {
	w := s.composeWin
	if w == nil {
		return ComposeWindowState{}
	}

	st := ComposeWindowState{
		Window: w.window, Open: true, Waiting: w.waiting, ID: w.id, Rounds: len(w.rounds),
		Key:    objc.Send[bool](w.window, "isKeyWindow"),
		Title:  objc.GoString(objc.Msg(w.window, "title")),
		Status: appkit.StringValue(w.status),
	}

	for _, r := range w.rounds {
		st.Questions = append(st.Questions, len(r.items))
	}

	return st
}

// ComposeWindowAnswer answers question q of the last round as a click
// or typing would: option picks a choice (-1: none), text fills a text
// field (smoke checks; main thread).
func (s *Shell) ComposeWindowAnswer(q, option int, text string) bool {
	w := s.composeWin
	if w == nil || len(w.rounds) == 0 {
		return false
	}

	rv := w.rounds[len(w.rounds)-1]
	if q < 0 || q >= len(rv.items) {
		return false
	}

	item := rv.items[q]

	switch {
	case option >= 0 && option < len(item.choices):
		objc.Msg(item.choices[option], "performClick:", objc.Nil)
	case item.text != objc.Nil:
		appkit.SetString(item.text, text)
	default:
		return false
	}

	return true
}

// ComposeWindowPress presses Submit or Cancel through their key
// equivalents' buttons (smoke checks; main thread).
func (s *Shell) ComposeWindowPress(submit bool) bool {
	w := s.composeWin
	if w == nil {
		return false
	}

	b := w.cancel
	if submit {
		b = w.submit
	}

	objc.Msg(b, "performClick:", objc.Nil)

	return true
}
