package compose

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/acp"
)

// Host is what the controller needs from the editor: the page, bqpls and
// the query's configuration. Its methods may be called from any
// goroutine.
type Host interface {
	// Send delivers one compose message to the page.
	Send(msg Message)
	// Statements is bqpls/statements for the document.
	Statements(ctx context.Context, uri string) ([]lsp.StatementInfo, error)
	// DocumentTables is bqpls/documentTables; an error means the block is
	// left out.
	DocumentTables(ctx context.Context, uri string, extraRefs []string) (lsp.DocumentTablesResult, error)
	// PrintOptions are the formatter options of the query whose model has
	// this URI, or nil for the defaults.
	PrintOptions(uri string) *formatter.PrintOptions
	// ModelChosen hears that the user switched a box of the agent profile
	// to a model and level, so the setting can follow
	// ([ui.compose.agents.<agent>] model and effort). It must not block.
	ModelChosen(agent string, p Pick)
	// Window delivers one message to the Compose window, which holds the
	// conversation while the agent asks: op "questions" opens it or adds
	// a round, "state" reports a turn, "close" closes it. It must not
	// block.
	Window(msg Message)
	// SearchTables searches tables already in bqpls's local catalog cache
	// and datasets already loaded in the Explorer, without remote listing
	// calls.
	SearchTables(ctx context.Context, words string) []TableSearchHit
	// DryRunEnabled reports whether BigQuery dry-run validation
	// (bigquery_api_enabled) is active for this document.
	DryRunEnabled(uri string) bool
	// HasDryRunOK reports whether bqpls already holds a recent successful
	// dry-run estimate for sql, avoiding a duplicate before dry-run.
	HasDryRunOK(uri, sql string) bool
	// DryRun dry-runs sql against BigQuery. It returns (rejection, nil)
	// when BigQuery rejects the query, ("", nil) when accepted, and
	// ("", err) on transport or cancellation errors.
	DryRun(ctx context.Context, uri, sql string) (rejection string, err error)
}

// Message is one compose message to the page: Op names it and the other
// fields depend on it (docs/compose.md, Modules).
type Message struct {
	Op      string `json:"op"`
	ID      int    `json:"id"`
	MergeID int    `json:"mergeId,omitempty"`

	// state
	Phase      string    `json:"phase,omitempty"` // ready, waiting, receiving, review, answer, stopped
	Agent      string    `json:"agent,omitempty"` // profile key
	Name       string    `json:"name,omitempty"`  // "Kiro"
	Model      string    `json:"model,omitempty"`
	Notice     string    `json:"notice,omitempty"`
	Warning    string    `json:"warning,omitempty"`
	Error      *BoxError `json:"error,omitempty"`
	Label      string    `json:"label,omitempty"`      // "Replacing statement"
	ToolStatus string    `json:"toolStatus,omitempty"` // "Looking up shop.sales.orders…"
	Bytes      int       `json:"bytes,omitempty"`
	Tail       string    `json:"tail,omitempty"`
	ElapsedS   float64   `json:"elapsed,omitempty"`

	// ready: the box's model picker, filled when the session offers
	// models; Effort is the level of a model with an effort option.
	ModelID string        `json:"modelId,omitempty"`
	Effort  string        `json:"effort,omitempty"`
	Models  []ModelChoice `json:"models,omitempty"`

	// answer and review
	Text          string   `json:"text,omitempty"`
	Summary       string   `json:"summary,omitempty"`
	Changes       []Change `json:"changes,omitempty"`
	Forced        []Change `json:"forced,omitempty"`
	Conflict      string   `json:"conflict,omitempty"`
	Deleted       bool     `json:"deleted,omitempty"`
	ParseError    string   `json:"parseError,omitempty"`
	Formatted     bool     `json:"formatted,omitempty"`
	DryRunPending bool     `json:"dryRunPending,omitempty"`
	DryRunError   string   `json:"dryRunError,omitempty"`

	// questions (Compose window): the box's query, the instruction that
	// led to the questions, and every round so far, oldest first.
	Doc         string  `json:"doc,omitempty"`
	Instruction string  `json:"instruction,omitempty"`
	Rounds      []Round `json:"rounds,omitempty"`
	// Rect is the box's frame, for the window's zoom.
	Rect *BoxRect `json:"rect,omitempty"`
}

// Round is one round of questions in the Compose window.
type Round struct {
	Questions Questions `json:"questions"`
	// Responses are the answers sent; nil while the round waits for them.
	Responses *Responses `json:"responses,omitempty"`
}

// ModelChoice is one entry of the box's model picker: a Family. A model
// with Levels is chosen by level, in a second picker.
type ModelChoice struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Levels []Level `json:"levels,omitempty"`
}

// BoxError is a failure as the box shows it, with what the user can do.
type BoxError struct {
	Text string `json:"text"`
	// Kind is nocli, notfound, auth, broken, unavailable, request, reply
	// or off.
	Kind string `json:"kind"`
	// Login is the command that logs the CLI in, for "Copy command".
	Login string `json:"login,omitempty"`
	// Others are profiles found on this machine, for "Use agy".
	Others []string `json:"others,omitempty"`
	// Details are the version, command line and stderr tail.
	Details string `json:"details,omitempty"`
	// Reply is the raw reply, for "Show reply".
	Reply string `json:"reply,omitempty"`
}

// progressEvery throttles the streaming updates sent to the page.
const progressEvery = 100 * time.Millisecond

// Controller runs the Compose boxes of one editor. The page sends it
// requests (Handle); it answers with Messages through the host. At most
// one box has a request or a review at a time.
type Controller struct {
	svc  *Service
	host Host
	log  *slog.Logger

	mu      sync.Mutex
	boxes   map[int]*boxState
	active  int // box with a request or review, 0 for none
	noticed map[string]bool
	now     func() time.Time
}

// Backoff of the retry when bqui comes back to the front, for a box whose
// CLI could not start: the first retry waits retryFirst after the
// failure, and each failed retry doubles the wait, up to retryMax.
const (
	retryFirst = 5 * time.Second
	retryMax   = 5 * time.Minute
)

// retryOnReturn are the failures a user typically fixes in a terminal
// (a login, an install) before switching back to bqui.
var retryOnReturn = map[string]bool{"auth": true, "nocli": true, "notfound": true}

type boxState struct {
	id        int
	doc, uri  string
	agent     string // requested profile key, "" for the setting
	opened    chan struct{}
	box       *Box
	openErr   error
	cancel    context.CancelFunc
	dryCancel context.CancelFunc
	answer    Answer
	checked   Checked
	answerGen int // the gen whose request produced answer
	instr     string
	retried   bool
	started   time.Time
	// gen numbers the box's requests; a goroutine whose request was
	// stopped or replaced sees a newer gen and sends nothing more.
	gen int
	// failKind is the kind of the last start failure, "" once started;
	// retryAt and retryWait pace the retries on return.
	failKind  string
	retryAt   time.Time
	retryWait time.Duration
	// asking is set while the Compose window holds the conversation;
	// askInstr is the instruction that led to the first round, and rounds
	// are the box's rounds, at most one per turn (MaxTurns).
	asking   bool
	askInstr string
	rounds   []Round
	claim    *activeClaim
}

// NewController returns a controller for one editor.
func NewController(svc *Service, host Host, log *slog.Logger) *Controller {
	if log == nil {
		log = slog.Default()
	}

	return &Controller{svc: svc, host: host, log: log, boxes: map[int]*boxState{}, noticed: map[string]bool{}, now: time.Now}
}

// request is a page message to the controller.
type request struct {
	Op          string `json:"op"`
	ID          int    `json:"id"`
	MergeID     int    `json:"mergeId"`
	Doc         string `json:"doc"`
	URI         string `json:"uri"`
	Agent       string `json:"agent"`
	Text        string `json:"text"`
	Cursor      int    `json:"cursor"` // UTF-16 offsets, as Monaco's
	SelStart    int    `json:"selStart"`
	SelEnd      int    `json:"selEnd"`
	Instruction string `json:"instruction"`
	// Tables are the tables the user picked from a table's context menu
	// (Compose in Current Query…); PickedRefs bounds them.
	Tables []string `json:"tables"`
	// Model is the model ID to switch the box to (op "model"), and Effort
	// its level when the agent takes one through its effort option.
	Model  string `json:"model"`
	Effort string `json:"effort"`
	// Rect is the box's frame in the page (op "show"), where the Compose
	// window grows from; nil when the box is not shown.
	Rect *BoxRect `json:"rect"`
}

// BoxRect is the box's frame in the page's CSS pixels, from the top left
// of the web view.
type BoxRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Handle takes one message from the page. It never blocks.
func (c *Controller) Handle(raw json.RawMessage) {
	var r request
	if err := json.Unmarshal(raw, &r); err != nil || r.ID <= 0 {
		c.log.Warn("compose: bad message from page", "error", err)

		return
	}

	switch r.Op {
	case "open":
		c.open(r)
	case "send":
		c.send(r)
	case "refine":
		c.refine(r)
	case "fix":
		c.fix(r)
	case "merge":
		c.merge(r)
	case "stop":
		c.stop(r.ID)
	case "tables": // tables picked while the box was open
		c.prefetchTables(r)
	case "model":
		c.selectModel(r)
	case "retry":
		c.svc.Reset()
		c.closeBox(r.ID)
		c.open(r)
	case "done": // accepted or discarded
		var (
			dryCancel context.CancelFunc
			cl        *activeClaim
		)

		c.mu.Lock()
		if st := c.boxes[r.ID]; st != nil {
			dryCancel = st.dryCancel
			st.dryCancel = nil
			cl = st.claim
			st.claim = nil
		}

		if c.active == r.ID {
			c.active = 0
		}
		c.mu.Unlock()

		if cl != nil {
			c.svc.releaseActive(cl)
		}

		if dryCancel != nil {
			dryCancel()
		}
	case "close":
		c.closeBox(r.ID)
	case "show": // the box asks for the Compose window, with its frame
		c.showWindow(r.ID, r.Rect)
	case "cancelAsk":
		c.CancelAsk(r.ID)
	default:
		c.log.Warn("compose: unknown op", "op", r.Op)
	}
}

// Busy reports whether a box has a request running or a review open.
func (c *Controller) Busy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.active != 0
}

// Disable ends every box with text, when Compose is turned off: running
// requests stop, and each box shows why it can no longer send.
func (c *Controller) Disable(text string) {
	c.mu.Lock()
	boxes := make([]*boxState, 0, len(c.boxes))
	for _, st := range c.boxes {
		boxes = append(boxes, st)
	}
	c.mu.Unlock()

	for _, st := range boxes {
		c.cancelRequest(st)
		c.host.Send(Message{Op: "state", ID: st.id, Phase: "stopped", Error: &BoxError{Text: text, Kind: "off"}})
		c.closeBox(st.id)
	}
}

// Close ends every box, when the editor closes.
func (c *Controller) Close() {
	c.mu.Lock()
	ids := make([]int, 0, len(c.boxes))
	for id := range c.boxes {
		ids = append(ids, id)
	}
	c.mu.Unlock()

	for _, id := range ids {
		c.closeBox(id)
	}
}

// CloseDoc ends every box belonging to doc (for example when that query
// or workbook is trashed), cancelling any running turn and closing any
// open Compose question window for doc.
func (c *Controller) CloseDoc(doc string) {
	if doc == "" {
		return
	}

	c.mu.Lock()
	var ids []int
	for id, st := range c.boxes {
		if st.doc == doc {
			ids = append(ids, id)
		}
	}
	c.mu.Unlock()

	for _, id := range ids {
		c.closeBox(id)
	}
}

// open starts the CLI and the session in the background, so a missing
// login shows while the user types.
func (c *Controller) open(r request) {
	c.openBox(r, 0)
	c.prefetchTables(r)
}

// prefetchTables asks bqpls for the query's tables when a box opens.
// The answer is dropped: the call only makes bqpls fetch the tables its
// cache lacks while the user types, so the table block at send time
// holds them. It never blocks.
func (c *Controller) prefetchTables(r request) {
	picked := PickedRefs(r.Tables)
	if (r.Text == "" && len(picked) == 0) || !c.svc.Settings().SendSchemas {
		return
	}

	refs := extraRefs("", picked)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		if _, err := c.host.DocumentTables(ctx, r.URI, refs); err != nil {
			c.log.Debug("compose: table prefetch", "error", err)
		}
	}()
}

// openBox opens the box, keeping wait, the backoff of earlier retries.
func (c *Controller) openBox(r request, wait time.Duration) {
	st := &boxState{id: r.ID, doc: r.Doc, uri: r.URI, agent: r.Agent, opened: make(chan struct{}), retryWait: wait}

	c.mu.Lock()
	if old := c.boxes[r.ID]; old != nil {
		c.mu.Unlock()
		c.closeBox(r.ID)
		c.mu.Lock()
	}

	c.boxes[r.ID] = st
	c.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), acp.DefaultStartTimeout+ShellTimeout+time.Second)
		defer cancel()

		box, err := c.svc.Open(ctx, r.Agent)

		c.mu.Lock()
		st.box, st.openErr = box, err
		gone := c.boxes[r.ID] != st
		c.mu.Unlock()
		close(st.opened)

		if gone {
			if box != nil {
				box.Close()
			}

			return
		}

		if err != nil {
			be := c.boxError(ctx, st.agent, err, "")

			c.mu.Lock()
			st.failKind = be.Kind
			if st.retryWait == 0 {
				st.retryWait = retryFirst
			}

			st.retryAt = c.now().Add(st.retryWait)
			c.mu.Unlock()

			c.host.Send(Message{Op: "state", ID: r.ID, Phase: "stopped", Error: be})

			return
		}

		c.mu.Lock()
		st.retryWait = 0 // started: a later failure backs off from the start
		c.mu.Unlock()

		c.host.Send(c.readyMessage(r.ID, box))
	}()
}

// RetryOnReturn runs when bqui comes back to the front: a box whose CLI
// was not logged in or not found starts it again, since the user may
// have fixed that in a terminal. Retries back off from retryFirst to
// retryMax, so switching apps often never floods the CLI or its service;
// a retry only starts the CLI and a session, and sends no prompt. It
// never blocks.
func (c *Controller) RetryOnReturn() {
	now := c.now()

	var due []request

	var waits []time.Duration

	c.mu.Lock()
	for _, st := range c.boxes {
		if !retryOnReturn[st.failKind] || now.Before(st.retryAt) {
			continue
		}

		due = append(due, request{ID: st.id, Doc: st.doc, URI: st.uri, Agent: st.agent})
		waits = append(waits, min(st.retryWait*2, retryMax))
		st.failKind = "" // claimed: a second return before the open ends does nothing
	}
	c.mu.Unlock()

	if len(due) > 0 {
		c.svc.finder.Reset() // a CLI installed meanwhile is found
	}

	for i, r := range due {
		c.log.Info("compose: retrying on return", "box", r.ID, "next_wait", waits[i])
		c.host.Send(Message{Op: "state", ID: r.ID, Phase: "starting"})
		c.openBox(r, waits[i])
	}
}

func (c *Controller) readyMessage(id int, box *Box) Message {
	p := box.Profile()
	m := Message{
		Op: "state", ID: id, Phase: "ready", Agent: p.Key, Name: p.Name, Model: box.Model(), Warning: box.Warning,
		ModelID: box.ModelID(), Effort: box.Effort(), Models: box.Models(),
	}

	c.mu.Lock()
	if !c.noticed[p.Key] {
		m.Notice = noticeText(p)
	}
	c.mu.Unlock()

	return m
}

func noticeText(p Profile) string {
	if p.Provider == "" {
		return "Compose sends this query and its table schemas to " + p.Name
	}

	return "Compose sends this query and its table schemas to " + p.Provider + " (" + p.Name + ")"
}

// modelSwitchTimeout bounds one model switch from the box's picker.
const modelSwitchTimeout = 15 * time.Second

// selectModel switches an open box to another model between requests:
// the session keeps its conversation, and the setting follows, so the
// next box and the status bar use the same model. A failure keeps the old
// model and shows as the box's warning. It never blocks.
func (c *Controller) selectModel(r request) {
	c.mu.Lock()
	st := c.boxes[r.ID]

	var box *Box
	if st != nil {
		box = st.box
	}
	c.mu.Unlock()

	// The page offers the picker only while the user types an instruction
	// or a refinement, after the box started; Box.SelectModel waits for a
	// turn that is starting.
	if box == nil || r.Model == "" {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), modelSwitchTimeout)
		defer cancel()

		pick := Pick{Model: r.Model, Effort: r.Effort}
		err := box.SelectModel(ctx, pick)

		c.mu.Lock()
		live := c.boxes[r.ID] == st
		c.mu.Unlock()

		if !live {
			return
		}

		m := c.readyMessage(r.ID, box)
		if err != nil {
			c.log.Warn("compose: model switch", "agent", box.Profile().Key, "model", r.Model, "effort", r.Effort, "error", err)
			m.Warning = "Could not switch to " + r.Model + ": " + cutRunes(oneLine(err.Error()), 200)
		} else {
			c.host.ModelChosen(box.Profile().Key, Pick{Model: box.ModelID(), Effort: box.Effort()})
		}

		c.host.Send(m)

		c.mu.Lock()
		asking := st.asking
		c.mu.Unlock()

		if asking {
			c.host.Window(m)
		}
	}()
}

// send runs the first request of a box, or a fresh one in it.
func (c *Controller) send(r request) {
	st, ok := c.claim(r.ID)
	if !ok {
		return
	}

	ctx, gen := c.begin(st, r.Instruction)

	go func() {
		box, err := c.waitOpen(ctx, st)
		if err != nil {
			c.stopped(ctx, st, gen, err, "")

			return
		}

		req := c.buildRequest(ctx, st, r, box)

		c.mu.Lock()
		c.noticed[box.Profile().Key] = true
		c.mu.Unlock()

		c.sendIf(st, gen, Message{Op: "state", ID: st.id, Phase: "waiting", Name: box.Profile().Name, Model: box.Model()})

		unbind := box.BindTurn(ctx, st.uri, c.host)
		a, err := box.Send(ctx, req, c.progress(st, gen))
		unbind()

		c.finish(ctx, st, gen, box, a, err)
	}()
}

// refine sends a follow-up in the same conversation.
func (c *Controller) refine(r request) {
	st, ok := c.claim(r.ID)
	if !ok {
		return
	}

	c.mu.Lock()
	box := st.box
	c.mu.Unlock()

	if box == nil {
		c.release(st)

		return
	}

	ctx, gen := c.begin(st, r.Instruction)

	go func() {
		c.sendIf(st, gen, Message{Op: "state", ID: st.id, Phase: "waiting", Name: box.Profile().Name, Model: box.Model()})

		unbind := box.BindTurn(ctx, st.uri, c.host)
		a, err := box.Refine(ctx, r.Instruction, c.progress(st, gen))
		unbind()

		c.finish(ctx, st, gen, box, a, err)
	}()
}

// fix sends a user-triggered follow-up turn asking the agent to fix a
// BigQuery dry-run rejection on the previous answer.
func (c *Controller) fix(r request) {
	st, ok := c.claim(r.ID)
	if !ok {
		return
	}

	c.mu.Lock()
	box := st.box
	c.mu.Unlock()

	if box == nil {
		c.release(st)

		return
	}

	ctx, gen := c.begin(st, "Fix BigQuery error")

	go func() {
		c.sendIf(st, gen, Message{Op: "state", ID: st.id, Phase: "waiting", Name: box.Profile().Name, Model: box.Model()})

		unbind := box.BindTurn(ctx, st.uri, c.host)
		a, err := box.FixDryRun(ctx, r.Instruction, c.progress(st, gen))
		unbind()

		c.finish(ctx, st, gen, box, a, err)
	}()
}

// begin starts a request of the box: a new generation and its context.
// The context ends when the request is stopped, replaced or the box
// closes.
func (c *Controller) begin(st *boxState, instruction string) (context.Context, int) {
	ctx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()

	st.gen++
	oldDry := st.dryCancel
	st.dryCancel = nil
	st.cancel, st.instr, st.retried, st.started = cancel, instruction, false, time.Now()
	gen := st.gen
	c.mu.Unlock()

	if oldDry != nil {
		oldDry()
	}

	return ctx, gen
}

// live reports whether gen is still the box's request and the box open.
func (c *Controller) live(st *boxState, gen int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.boxes[st.id] == st && st.gen == gen
}

// sendIf sends msg only while gen is the box's request.
func (c *Controller) sendIf(st *boxState, gen int, msg Message) {
	if c.live(st, gen) {
		c.host.Send(msg)
	}
}

// claim makes the box the active one, discarding another box's request
// or review first (one Compose at a time across the app).
func (c *Controller) claim(id int) (*boxState, bool) {
	c.mu.Lock()

	st := c.boxes[id]
	if st == nil {
		c.mu.Unlock()

		return nil, false
	}

	prev := c.active
	c.active = id

	var old *boxState
	if prev != 0 && prev != id {
		old = c.boxes[prev]
		if old != nil {
			old.claim = nil
		}
	}

	if st.cancel != nil {
		st.cancel()
	}

	cl := st.claim
	if cl == nil {
		cl = &activeClaim{}
		cl.discard = func() { c.discardByClaim(id, cl) }
		st.claim = cl
	}
	c.mu.Unlock()

	if old != nil {
		c.cancelRequest(old)
		c.host.Send(Message{Op: "discarded", ID: old.id, Text: "Another Compose started; this one was discarded"})
	}

	c.svc.claimActive(cl)

	c.mu.Lock()
	stillValid := c.boxes[id] == st && st.claim == cl
	c.mu.Unlock()

	if !stillValid {
		c.svc.releaseActive(cl)

		return nil, false
	}

	return st, true
}

func (c *Controller) discardByClaim(id int, cl *activeClaim) {
	c.mu.Lock()
	old := c.boxes[id]
	if old == nil || old.claim != cl {
		c.mu.Unlock()

		return
	}

	old.claim = nil
	if c.active == id {
		c.active = 0
	}
	c.mu.Unlock()

	c.cancelRequest(old)
	c.host.Send(Message{Op: "discarded", ID: old.id, Text: "Another Compose started; this one was discarded"})
}

func (c *Controller) waitOpen(ctx context.Context, st *boxState) (*Box, error) {
	select {
	case <-st.opened:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	c.mu.Lock()
	box, err := st.box, st.openErr
	c.mu.Unlock()

	if err == nil {
		return box, nil
	}

	// A failed start may have been fixed meanwhile (a login in a terminal):
	// try once more on Send.
	box, err = c.svc.Open(ctx, st.agent)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	gone := c.boxes[st.id] != st
	if !gone {
		st.box, st.openErr = box, nil
	}
	c.mu.Unlock()

	// The box closed while the session started: closeBox saw no session
	// to close, so this one is closed here, which lets the agent stop
	// when no other box keeps it warm.
	if gone {
		box.Close()

		return nil, context.Canceled
	}

	return box, nil
}

// buildRequest converts the page's offsets and fetches the statement and
// the table block. bqpls answers for its current copy of the document,
// which may lag the snapshot by a keystroke: statements whose text does
// not match the snapshot are asked for again, then left out.
func (c *Controller) buildRequest(ctx context.Context, st *boxState, r request, box *Box) Request {
	doc := r.Text
	req := Request{
		Doc: doc, Instruction: r.Instruction,
		Cursor:    byteOffset(doc, r.Cursor),
		Selection: Span{byteOffset(doc, r.SelStart), byteOffset(doc, r.SelEnd)},
	}

	stmtIndex := -1

	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(150 * time.Millisecond)
		}

		sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		sts, err := c.host.Statements(sctx, st.uri)

		cancel()

		if err != nil {
			break
		}

		if spans, ok := statementSpans(doc, sts); ok && len(spans) > 0 {
			req.Statements = spans
			req.Statement, stmtIndex = statementAt(spans, req.Cursor, req.Selection)

			break
		}

		if len(sts) == 0 {
			break
		}
	}

	if !c.svc.Settings().SendSchemas {
		return req
	}

	tctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	picked := PickedRefs(r.Tables)

	res, err := c.host.DocumentTables(tctx, st.uri, extraRefs(r.Instruction, picked))
	if err != nil {
		c.log.InfoContext(ctx, "compose: no table block", "agent", box.Profile().Key, "error", err)

		return req
	}

	req.Tables = RenderTables(res, stmtIndex, picked)

	return req
}

// statementSpans converts bqpls statements to byte spans of doc. ok is
// false when a statement's text does not match doc: bqpls answered for
// another version of the text. Line starts are indexed once, so a large
// query with many statements converts in linear time.
func statementSpans(doc string, sts []lsp.StatementInfo) ([]Span, bool) {
	lines := []int{0}
	for i := 0; ; {
		j := strings.IndexByte(doc[i:], '\n')
		if j < 0 {
			break
		}

		i += j + 1
		lines = append(lines, i)
	}

	offset := func(p lsp.Position) (int, bool) {
		if p.Line < 0 || p.Line >= len(lines) {
			return 0, false
		}

		start := lines[p.Line]
		end := len(doc)

		if p.Line+1 < len(lines) {
			end = lines[p.Line+1] - 1
		}

		off, ok := lspOffset(doc[start:end], lsp.Position{Character: p.Character})

		return start + off, ok
	}

	out := make([]Span, 0, len(sts))

	for _, s := range sts {
		start, ok1 := offset(s.Range.Start)
		end, ok2 := offset(s.Range.End)

		if !ok1 || !ok2 || end < start || doc[start:end] != s.Text {
			return nil, false
		}

		out = append(out, Span{start, end})
	}

	return out, true
}

// statementAt picks the statement holding the cursor, or the selection's
// start: the last one starting at or before it, or the first.
func statementAt(spans []Span, cursor int, sel Span) (Span, int) {
	at := cursor
	if !sel.Empty() {
		at = sel.Start
	}

	best := 0

	for i, sp := range spans {
		if sp.Start > at {
			break
		}

		best = i

		if at <= sp.End {
			break
		}
	}

	return spans[best], best
}

// progress throttles streaming updates to the page.
func (c *Controller) progress(st *boxState, gen int) func(Progress) {
	var (
		mu       sync.Mutex
		last     time.Time
		seen     Scope
		lastTool string
	)

	return func(p Progress) {
		mu.Lock()
		now := time.Now()
		due := now.Sub(last) >= progressEvery || p.Scope != seen || p.ToolStatus != lastTool
		if due {
			last, seen, lastTool = now, p.Scope, p.ToolStatus
		}
		mu.Unlock()

		if !due {
			return
		}

		tail := p.Tail
		if p.Scope == ScopeQuestions {
			tail = "" // markup, not SQL to preview
		}

		phase := "receiving"
		if p.Scope == ScopeNone && p.BodyBytes == 0 && p.ToolStatus != "" {
			phase = "waiting"
		}

		c.emit(st, gen, Message{
			Op: "state", ID: st.id, Phase: phase, Label: p.Scope.Label(), ToolStatus: p.ToolStatus,
			Bytes: p.BodyBytes, Tail: tail, ElapsedS: c.elapsed(st),
		})
	}
}

// finish handles a turn's result: an error, an answer, or an edit to
// check, retry once if it broke parsing, and merge.
func (c *Controller) finish(ctx context.Context, st *boxState, gen int, box *Box, a Answer, err error) {
	if !c.live(st, gen) {
		return
	}

	if err != nil {
		c.stopped(ctx, st, gen, err, a.Result.Text)

		return
	}

	if a.Reply.Scope == ScopeQuestions {
		c.ask(st, gen, a.Reply.Questions)

		return
	}

	c.endAsk(st)

	if !a.HasEdit {
		c.release(st)
		c.sendIf(st, gen, Message{Op: "answer", ID: st.id, Phase: "answer", Text: a.Reply.Body, ElapsedS: c.elapsed(st)})

		return
	}

	t0 := time.Now()
	checked := Check(a.Prompt, a.Edit, a.Reply.Scope, c.host.PrintOptions(st.uri), c.svc.Settings().FormatResult)

	c.log.InfoContext(ctx, "compose: check", "regions", checked.Regions, "region_bytes", checked.Bytes,
		"doc_bytes", len(a.Prompt.Snapshot()), "statements", checked.Statements,
		"took", time.Since(t0).Round(time.Millisecond), "parse_error", checked.ParseError != "")

	c.mu.Lock()
	retry := checked.ParseError != "" && !st.retried
	st.retried = st.retried || retry
	c.mu.Unlock()

	if retry {
		c.log.InfoContext(ctx, "compose: answer does not parse; retrying", "error", checked.ParseError)

		unbind := box.BindTurn(ctx, st.uri, c.host)
		a2, err2 := box.RetryParse(ctx, checked.ParseError, c.progress(st, gen))
		unbind()

		if err2 == nil && a2.HasEdit {
			c.finish(ctx, st, gen, box, a2, nil)

			return
		}
		// The retry failed: review the first answer with its warning.
	}

	c.mu.Lock()
	if st.gen == gen {
		st.answer, st.checked, st.answerGen = a, checked, gen
	}
	c.mu.Unlock()

	// The merge needs the text as it is now; the page answers with merge
	// when the query is shown.
	c.sendIf(st, gen, Message{Op: "needText", ID: st.id, Label: a.Reply.Scope.Label()})
}

// merge merges the checked answer with the page's current text.
func (c *Controller) merge(r request) {
	c.mu.Lock()
	st := c.boxes[r.ID]

	var (
		a   Answer
		ch  Checked
		gen int
		uri string
	)

	// A merge for a request that was stopped or replaced since its answer
	// came is late: the page was already told, so it reviews nothing.
	if st != nil && st.answerGen == st.gen {
		a, ch, gen, uri = st.answer, st.checked, st.gen, st.uri
	}
	c.mu.Unlock()

	if !a.HasEdit {
		return
	}

	m := Merge(a.Prompt.Snapshot(), a.Prompt.Apply(ch.Edit), r.Text)
	msg := Message{
		Op: "review", ID: r.ID, MergeID: r.MergeID, Phase: "review", Label: a.Reply.Scope.Label(), Summary: a.Reply.Summary,
		Changes: m.Changes, ParseError: ch.ParseError, Formatted: ch.Formatted, ElapsedS: c.elapsed(st),
	}

	if m.Conflict != 0 {
		msg.Conflict, msg.Forced, msg.Deleted = m.Conflict.Message(), m.Forced, m.Conflict == ConflictDeleted
		c.host.Send(msg)

		return
	}

	pairs := CheckablePairs(ch.Pairs)
	if ch.ParseError != "" || len(pairs) == 0 || !c.host.DryRunEnabled(uri) {
		c.host.Send(msg)

		return
	}

	dryCtx, dryCancel := context.WithCancel(context.Background())

	var oldDry context.CancelFunc

	c.mu.Lock()
	live := c.boxes[r.ID] == st && st.gen == gen
	if live {
		oldDry = st.dryCancel
		st.dryCancel = dryCancel
		msg.DryRunPending = true
	}
	c.mu.Unlock()

	if oldDry != nil {
		oldDry()
	}

	c.host.Send(msg)

	if !live {
		dryCancel()

		return
	}

	go func() {
		defer dryCancel()

		rej := CheckDryRun(dryCtx, c.host, uri, pairs)
		if dryCtx.Err() != nil {
			return
		}

		c.sendIf(st, gen, Message{Op: "dryRun", ID: r.ID, MergeID: r.MergeID, DryRunError: rej})
	}()
}

func (c *Controller) elapsed(st *boxState) float64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	return time.Since(st.started).Seconds()
}

func (c *Controller) stopped(ctx context.Context, st *boxState, gen int, err error, reply string) {
	if !c.live(st, gen) || ctx.Err() != nil {
		return // stopped or replaced: whoever did it told the page
	}

	c.mu.Lock()
	asking := st.asking
	c.mu.Unlock()

	// A failed answer turn keeps the Compose window and its claim: the
	// user can submit again or cancel.
	if !asking {
		c.release(st)
	}

	c.emit(st, gen, Message{Op: "state", ID: st.id, Phase: "stopped", Error: c.boxError(ctx, st.agent, err, reply)})
}

// release ends the box's claim on the one-Compose rule.
func (c *Controller) release(st *boxState) {
	c.mu.Lock()
	if c.active == st.id {
		c.active = 0
	}

	cl := st.claim
	st.claim = nil
	c.mu.Unlock()

	if cl != nil {
		c.svc.releaseActive(cl)
	}
}

func (c *Controller) stop(id int) {
	c.mu.Lock()
	st := c.boxes[id]
	c.mu.Unlock()

	if st != nil {
		c.cancelRequest(st)
		c.host.Send(Message{Op: "state", ID: st.id, Phase: "stopped", Error: &BoxError{Text: "Stopped", Kind: "request"}})
	}
}

// cancelRequest ends the box's request; its goroutine then sends nothing.
// The Compose window, when open, closes.
func (c *Controller) cancelRequest(st *boxState) {
	c.mu.Lock()
	st.gen++
	cancel := st.cancel
	dryCancel := st.dryCancel
	st.dryCancel = nil
	cl := st.claim
	st.claim = nil
	if c.active == st.id {
		c.active = 0
	}

	asking := st.asking
	st.asking = false
	c.mu.Unlock()

	if cl != nil {
		c.svc.releaseActive(cl)
	}

	if cancel != nil {
		cancel()
	}

	if dryCancel != nil {
		dryCancel()
	}

	if asking {
		c.host.Window(Message{Op: "close", ID: st.id})
	}
}

func (c *Controller) closeBox(id int) {
	c.mu.Lock()
	st := c.boxes[id]
	delete(c.boxes, id)

	if c.active == id {
		c.active = 0
	}

	var (
		cancel    context.CancelFunc
		dryCancel context.CancelFunc
		cl        *activeClaim
		asking    bool
	)

	if st != nil {
		st.gen++
		cancel = st.cancel
		st.cancel = nil
		dryCancel = st.dryCancel
		st.dryCancel = nil
		cl = st.claim
		st.claim = nil
		asking = st.asking
		st.asking, st.rounds = false, nil
	}
	c.mu.Unlock()

	if cl != nil {
		c.svc.releaseActive(cl)
	}

	if st == nil {
		return
	}

	if cancel != nil {
		cancel()
	}

	if dryCancel != nil {
		dryCancel()
	}

	if asking {
		c.host.Window(Message{Op: "close", ID: id})
	}

	go func() {
		<-st.opened

		c.mu.Lock()
		box := st.box
		c.mu.Unlock()

		if box != nil {
			box.Close()
		}
	}()
}

// boxError turns a failure into the box's text and actions.
func (c *Controller) boxError(ctx context.Context, agent string, err error, reply string) *BoxError {
	e := &BoxError{Text: err.Error(), Kind: "request"}

	var (
		ae *acp.Error
		re ReplyError
		qe RequestError
	)

	switch {
	case errors.Is(err, ErrNoCLI):
		e.Kind = "nocli"
	case errors.Is(err, ErrOff):
		e.Kind = "off"
	case errors.As(err, &ae):
		e.Kind = acpKind(ae.Kind)
		e.Details = details(ae)

		if ae.Kind == acp.KindAuth {
			p, _, _ := c.svc.Resolve(ctx, agent)
			e.Login = p.Login
			e.Text = loginText(p, ae)
		}
	case errors.As(err, &re):
		e.Kind, e.Reply = "reply", cutRunes(reply, 64<<10)
	case errors.As(err, &qe):
		e.Kind = "request"
	}

	if e.Kind != "request" && e.Kind != "reply" && e.Kind != "off" {
		cur, _, _ := c.svc.Resolve(ctx, agent)
		for _, k := range c.svc.Available(ctx) {
			if k != cur.Key {
				e.Others = append(e.Others, k)
			}
		}
	}

	return e
}

func acpKind(k acp.Kind) string {
	switch k {
	case acp.KindNotFound:
		return "notfound"
	case acp.KindAuth:
		return "auth"
	case acp.KindUnavailable:
		return "unavailable"
	case acp.KindExited, acp.KindNotACP, acp.KindStartTimeout, acp.KindDied, acp.KindMalformed:
		return "broken"
	default:
		return "request"
	}
}

func loginText(p Profile, ae *acp.Error) string {
	name := p.Name
	if name == "" {
		name = ae.Agent
	}

	if p.Login == "" {
		return name + " isn't logged in. " + cutRunes(ae.Message, 300)
	}

	return name + " isn't logged in. Run " + p.Login + " in a terminal, then Retry."
}

func details(ae *acp.Error) string {
	var b strings.Builder

	b.WriteString(ae.Error())

	if ae.Exit != "" {
		b.WriteString("\nexit: " + ae.Exit)
	}

	if len(ae.Stderr) > 0 {
		b.WriteString("\n\n" + strings.Join(ae.Stderr, "\n"))
	}

	return b.String()
}

// byteOffset converts a UTF-16 offset, as Monaco counts, to a byte offset
// of s, clamped to s.
func byteOffset(s string, units int) int {
	if units <= 0 {
		return 0
	}

	n := 0

	for i, r := range s {
		if n >= units {
			return i
		}

		n += utf16.RuneLen(r)
	}

	return len(s)
}

// lspOffset converts an LSP position (0-based line, UTF-16 character) to
// a byte offset of s.
func lspOffset(s string, p lsp.Position) (int, bool) {
	start := 0

	for range p.Line {
		i := strings.IndexByte(s[start:], '\n')
		if i < 0 {
			return 0, false
		}

		start += i + 1
	}

	end := len(s)
	if i := strings.IndexByte(s[start:], '\n'); i >= 0 {
		end = start + i
	}

	units := 0

	for i, r := range s[start:end] {
		if units >= p.Character {
			return start + i, units == p.Character
		}

		if r == utf8.RuneError {
			units++

			continue
		}

		units += utf16.RuneLen(r)
	}

	return end, units == p.Character
}
