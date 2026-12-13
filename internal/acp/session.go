package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Model is a model the agent offers.
type Model struct {
	ID, Name string
	// Efforts are the effort levels the model accepts through the
	// session's effort option, and DefaultEffort the one it starts on.
	// Kiro lists them per model choice; an agent that lists a model once
	// per level (Antigravity) leaves them empty.
	Efforts       []string
	DefaultEffort string
}

// SessionParams configures session/new.
type SessionParams struct {
	Cwd string // absolute; the agent's workspace
	// MCPServers are the stdio MCP servers the agent may start for this
	// session; empty sends [].
	MCPServers []MCPServer
	// AllowPermission, when non-nil, decides whether a session/request_permission
	// call is answered with allow_once. Nil refuses every request.
	AllowPermission func(PermissionRequest) bool
	// Meta is sent as _meta: {"kiro":{"modeId":"bqui-compose"}} selects a
	// Kiro agent, {"antigravity":{"systemPrompt":{"append":brief}}} adds
	// to Antigravity's system prompt (verified 2026-11-29; a plain string
	// is ignored).
	Meta map[string]any
	// SystemPrompt, when set, goes in session/new's systemPrompt for the
	// agent to append to its instructions, if the agent advertises that
	// session capability. Session.HasSystemPrompt says whether it went.
	SystemPrompt string
}

// Session is one ACP session on an Agent. It runs one turn at a time:
// concurrent Prompt calls wait for each other. SelectModel, SelectEffort
// and SetConfigOption are not safe to call during a Prompt; the model
// state they read may also change from the agent's config updates.
type Session struct {
	agent     *Agent
	id        string
	allowPerm func(PermissionRequest) bool
	// sysPrompt is set when session/new carried SessionParams.SystemPrompt.
	sysPrompt bool

	// cfgMu guards the model state: replies change it, and so do the
	// agent's config_option_update notifications, on the reader goroutine.
	cfgMu sync.Mutex
	// models comes from session/new's "models", configModels from its
	// "model" config option; Antigravity sends both, Kiro only the second.
	models       []Model
	currentModel string
	configModels []Model
	modelOption  string
	// effortOption is the effort config option (category "thought_level";
	// Kiro's "effortLevel", offered while the model has levels) and
	// effort its value.
	effortOption string
	effort       string
	// cfgChanged has a token after a config update changed the models.
	cfgChanged chan struct{}

	busy      chan struct{} // holds a token while a turn runs or drains
	closeOnce sync.Once
}

// NewSession runs session/new. An auth failure (-32000) stops the process
// and returns KindAuth with the agent's message.
func (a *Agent) NewSession(ctx context.Context, p SessionParams) (*Session, error) {
	return a.newSession(ctx, p, false)
}

func (a *Agent) newSession(ctx context.Context, p SessionParams, reserved bool) (*Session, error) {
	if !reserved {
		a.mu.Lock()
		if a.closing || !a.Alive() {
			a.mu.Unlock()

			return nil, a.diedError(nil)
		}

		a.sessions++
		a.mu.Unlock()
	}

	servers := make([]MCPServer, len(p.MCPServers))
	for i, srv := range p.MCPServers {
		if srv.Args == nil {
			srv.Args = []string{}
		}

		if srv.Env == nil {
			srv.Env = []EnvVar{}
		}

		servers[i] = srv
	}

	params := newSessionParams{Cwd: p.Cwd, MCPServers: servers, Meta: p.Meta}
	if p.SystemPrompt != "" && slices.Contains(a.Info().SessionCapabilities, "systemPrompt") {
		params.SystemPrompt = &systemPrompt{Mode: "append", Content: []ContentBlock{Text(p.SystemPrompt)}}
	}

	a.mu.Lock()
	a.newCalls++
	a.mu.Unlock()

	defer a.settleHeld()

	var res newSessionResult
	if err := a.call(ctx, "session/new", params, &res); err != nil {
		a.releaseOpening(reserved)

		return nil, err
	}

	if res.SessionID == "" {
		a.releaseOpening(reserved)

		return nil, &Error{Kind: KindMalformed, Agent: a.name, Message: "session/new returned no sessionId"}
	}

	s := &Session{
		agent: a, id: res.SessionID, allowPerm: p.AllowPermission, sysPrompt: params.SystemPrompt != nil,
		busy: make(chan struct{}, 1), cfgChanged: make(chan struct{}, 1),
	}

	if res.Models != nil {
		for _, m := range res.Models.AvailableModels {
			s.models = append(s.models, Model{ID: m.ModelID, Name: m.Name})
		}

		s.currentModel = res.Models.CurrentModelID
	}

	s.noteConfig(res.ConfigOptions)

	a.mu.Lock()
	a.open[s.id] = s
	a.mu.Unlock()

	return s, nil
}

func (a *Agent) releaseOpening(reserved bool) {
	a.mu.Lock()
	a.sessions--
	a.lastUse = time.Now()
	idle, onIdle := a.sessions == 0 && a.active == 0, a.onIdle
	a.mu.Unlock()

	if !reserved && idle && onIdle != nil {
		onIdle()
	}
}

// noteConfig keeps the model config option of a session/new or
// session/set_config_option reply, or of a config_option_update: its
// values, and the model in use when session/new listed no "models".
// Kiro 3.8 may leave the option out of session/new, and lists only the
// current model until its model catalog has loaded; the catalog then
// comes as a config_option_update. Options also say whether the effort
// option is offered: Kiro offers it only while the model has levels.
func (s *Session) noteConfig(opts []configOption) {
	if len(opts) == 0 {
		return
	}

	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	s.effortOption, s.effort = "", ""

	for _, o := range opts {
		switch {
		case o.ID == "model" || o.Category == "model":
			s.configModels = o.values()
			s.modelOption = o.ID

			if len(s.models) == 0 {
				_ = json.Unmarshal(o.CurrentValue, &s.currentModel)
			}
		case o.Category == "thought_level":
			s.effortOption = o.ID
			_ = json.Unmarshal(o.CurrentValue, &s.effort)
		}
	}
}

// noteConfigUpdate applies a config_option_update and wakes WaitModels.
// It runs on the reader goroutine.
func (s *Session) noteConfigUpdate(opts []configOption) {
	s.noteConfig(opts)

	select {
	case s.cfgChanged <- struct{}{}:
	default:
	}
}

// WaitModels returns the models once the session lists more than one,
// waiting at most d for a config update that lists them (Kiro's catalog
// loads after the session starts). It returns what the session lists
// when d or ctx ends first.
func (s *Session) WaitModels(ctx context.Context, d time.Duration) []Model {
	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		if ms := s.Models(); len(ms) > 1 {
			return ms
		}

		select {
		case <-s.cfgChanged:
		case <-timer.C:
			return s.Models()
		case <-ctx.Done():
			return s.Models()
		case <-s.agent.done:
			return s.Models()
		}
	}
}

// model is the listed model id, or false. cfgMu is held.
func (s *Session) model(id string) (Model, bool) {
	for _, ms := range [][]Model{s.models, s.configModels} {
		if i := slices.IndexFunc(ms, func(m Model) bool { return m.ID == id }); i >= 0 {
			return ms[i], true
		}
	}

	return Model{}, false
}

// CurrentEffort is the effort level in use: the effort option's value
// while the current model has levels (Model.Efforts), else "".
func (s *Session) CurrentEffort() string {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	return s.currentEffort()
}

func (s *Session) currentEffort() string {
	if m, ok := s.model(s.currentModel); ok && len(m.Efforts) > 0 {
		return s.effort
	}

	return ""
}

// SelectEffort sets the current model's effort level through the
// effort option. A level the model does not list fails with KindModel
// and changes nothing.
func (s *Session) SelectEffort(ctx context.Context, effort string) error {
	s.cfgMu.Lock()
	m, _ := s.model(s.currentModel)
	option, cur, using := s.effortOption, s.currentModel, s.currentEffort()
	s.cfgMu.Unlock()

	if option == "" || !slices.Contains(m.Efforts, effort) {
		return &Error{
			Kind: KindModel, Agent: s.agent.name,
			Message: fmt.Sprintf("effort %s unavailable for %s; using %s", effort, firstNonEmpty(cur, "the agent's model"),
				firstNonEmpty(using, "the model's default")),
		}
	}

	if err := s.SetConfigOption(ctx, option, effort); err != nil {
		return err
	}

	s.cfgMu.Lock()
	s.effort = effort
	s.cfgMu.Unlock()

	return nil
}

// ID is the agent's session ID.
func (s *Session) ID() string { return s.id }

// HasSystemPrompt reports whether session/new carried the session's
// SystemPrompt. When it did not, the caller sends the text another way.
func (s *Session) HasSystemPrompt() bool { return s.sysPrompt }

// Agent is the process the session runs on.
func (s *Session) Agent() *Agent { return s.agent }

// Models lists the models the session can use, for the picker.
func (s *Session) Models() []Model {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	if len(s.models) > 0 {
		return slices.Clone(s.models)
	}

	return slices.Clone(s.configModels)
}

// CurrentModel is the model in use, as the agent last reported it.
func (s *Session) CurrentModel() string {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	return s.currentModel
}

// SelectModel switches the model. It uses session/set_model when
// session/new listed the model under "models" (Antigravity), else the
// model config option (Kiro, whose set_model fails with -32603). A model
// neither lists fails with KindModel and changes nothing.
func (s *Session) SelectModel(ctx context.Context, id string) error {
	has := func(ms []Model) bool {
		return slices.ContainsFunc(ms, func(m Model) bool { return m.ID == id })
	}

	s.cfgMu.Lock()
	inModels, inConfig, option, cur := has(s.models), has(s.configModels), s.modelOption, s.currentModel
	s.cfgMu.Unlock()

	switch {
	case inModels:
		if err := s.agent.call(ctx, "session/set_model", map[string]string{"sessionId": s.id, "modelId": id}, nil); err != nil {
			return err
		}
	case inConfig:
		if err := s.SetConfigOption(ctx, option, id); err != nil {
			return err
		}
	default:
		return &Error{
			Kind: KindModel, Agent: s.agent.name,
			Message: fmt.Sprintf("%s unavailable; using %s", id, firstNonEmpty(cur, "the agent's default")),
		}
	}

	s.cfgMu.Lock()
	s.currentModel = id
	s.cfgMu.Unlock()

	return nil
}

// SetConfigOption sets a session config option, such as Kiro's autopilot.
// The reply's options refresh the session's models (noteConfig); options
// bqui cannot read are ignored, as before it read them.
func (s *Session) SetConfigOption(ctx context.Context, id, value string) error {
	var res struct {
		ConfigOptions json.RawMessage `json:"configOptions"`
	}

	if err := s.agent.call(ctx, "session/set_config_option",
		map[string]string{"sessionId": s.id, "configId": id, "value": value}, &res); err != nil {
		return err
	}

	var opts []configOption
	if json.Unmarshal(res.ConfigOptions, &opts) == nil {
		s.noteConfig(opts)
	}

	return nil
}

// Close ends the session on the agent: session/delete when advertised
// (Kiro, which otherwise keeps every session on disk), else session/close
// when advertised, else nothing. Errors are ignored; the session is
// unusable afterwards either way.
func (s *Session) Close(ctx context.Context) {
	s.closeOnce.Do(func() { s.close(ctx) })
}

func (s *Session) close(ctx context.Context) {
	s.agent.mu.Lock()
	delete(s.agent.open, s.id)
	s.agent.mu.Unlock()

	// Hold the session count until session/delete finishes, so checkIdle
	// never kills the process mid-delete or races a concurrent Open.
	defer func() {
		s.agent.mu.Lock()
		s.agent.sessions--
		s.agent.lastUse = time.Now()
		idle, onIdle := s.agent.sessions == 0 && s.agent.active == 0, s.agent.onIdle
		s.agent.mu.Unlock()

		if idle && onIdle != nil {
			onIdle()
		}
	}()

	if !s.agent.Alive() {
		return
	}

	caps := s.agent.Info().SessionCapabilities
	for _, m := range []string{"delete", "close"} {
		if slices.Contains(caps, m) {
			_ = s.agent.call(ctx, "session/"+m, map[string]string{"sessionId": s.id}, nil)

			return
		}
	}
}

// PromptOptions bounds one turn. A zero duration means no limit.
type PromptOptions struct {
	FirstText time.Duration // until the first message text
	Silence   time.Duration // between chunks once text started
	Total     time.Duration
	// OnText, when set, receives each cleaned text chunk in order, on the
	// goroutine that called Prompt.
	OnText func(chunk string)
	// OnTool, when set, receives tool_call and tool_call_update events on
	// the goroutine that called Prompt.
	OnTool func(ev ToolEvent)
}

// maxQueuedToolEvents bounds pending ToolEvent notifications per turn so a
// chatty agent cannot grow memory unboundedly if the caller drains slowly.
const maxQueuedToolEvents = 64

// Result is a finished turn.
type Result struct {
	Text       string // cleaned; never empty
	StopReason string
	Usage      *Usage // nil when the agent reports none (Kiro)
	FirstText  time.Duration
	Elapsed    time.Duration
	Tools      int // tool requests refused during the turn
	Messages   int // messages received during the turn
	Unknown    int // unknown or unmatched messages during the turn
}

// turn is the state the reader goroutine updates for a running prompt.
type turn struct {
	mu         sync.Mutex
	raw        strings.Builder
	toolEvents []ToolEvent
	// calls names the tools of the turn's tool_call events by toolCallId,
	// for a permission request that gives only the ID (codex-acp). It
	// holds at most maxQueuedToolEvents; a call past that stays unnamed,
	// so its request is refused.
	calls   map[string]toolIdentity
	start   time.Time
	firstAt time.Time
	lastAt  time.Time
	// refused holds the toolCallIds of the turn's refused calls, at most
	// maxQueuedToolEvents: their updates show no progress and do not
	// count as activity.
	refused  map[string]struct{}
	tools    int
	messages int
	unknown  int
	fail     *Error // a limit the reader hit
	stopped  bool   // the caller gave up; late updates are dropped
	wake     chan struct{}
}

// toolIdentity is the tool and server a tool_call event named.
type toolIdentity struct{ name, server string }

// noteCall records the tool a tool_call event names, up to
// maxQueuedToolEvents calls. A later tool_call with the same ID replaces
// it, and one that names no tool clears it. A tool_call_update with a
// title or input of its own names a known call anew the same way. t.mu
// is held.
func (t *turn) noteCall(ev ToolEvent) {
	if ev.ToolCallID == "" {
		return
	}

	_, known := t.calls[ev.ToolCallID]

	switch ev.Kind {
	case "tool_call":
	case "tool_call_update":
		if !known || (ev.Title == "" && emptyJSON(ev.RawInput)) {
			return
		}
	default:
		return
	}

	if ev.Name == "" {
		delete(t.calls, ev.ToolCallID)

		return
	}

	if !known && len(t.calls) >= maxQueuedToolEvents {
		return
	}

	if t.calls == nil {
		t.calls = map[string]toolIdentity{}
	}

	t.calls[ev.ToolCallID] = toolIdentity{ev.Name, ev.ServerName}
}

func (t *turn) signal() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// Prompt sends one turn and waits for it to end. On a timeout, a limit or
// ctx's end it returns at once: it sends session/cancel, drops any later
// text, and stops the process if the turn has not ended CancelGrace later.
// A turn with no text fails with KindEmpty.
func (s *Session) Prompt(ctx context.Context, blocks []ContentBlock, opts PromptOptions) (Result, error) {
	a := s.agent

	select {
	case s.busy <- struct{}{}:
	case <-ctx.Done():
		return Result{}, &Error{Kind: KindCanceled, Agent: a.name, Err: ctx.Err()}
	case <-a.done:
		return Result{}, a.diedError(nil)
	}

	t := &turn{start: time.Now(), wake: make(chan struct{}, 1)}

	a.mu.Lock()
	a.turns[s.id] = t
	a.active++
	a.mu.Unlock()

	a.log.DebugContext(ctx, "acp prompt", "agent", a.name, "session", s.id, "blocks", blocks)

	ch, id, err := a.send(ctx, "session/prompt", promptParams{SessionID: s.id, Prompt: blocks})
	if err != nil {
		s.release()

		return Result{}, err
	}

	res, ended, err := s.await(ctx, t, ch, opts)
	if ended {
		s.release()
	} else {
		s.abandon(ctx, t, ch, id)
	}

	a.log.InfoContext(ctx, "acp turn", "agent", a.name, "first_text", res.FirstText,
		"elapsed", time.Since(t.start), "chars", len(res.Text), "tools", res.Tools,
		"messages", res.Messages, "error", errString(err))

	return res, err
}

func errString(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

// await runs the turn's event loop. ended reports whether the agent
// answered the prompt, successfully or not.
func (s *Session) await(ctx context.Context, t *turn, ch chan *message, opts PromptOptions) (res Result, ended bool, err error) {
	a := s.agent
	sent := 0
	timer := time.NewTimer(time.Hour)

	defer timer.Stop()

	for {
		raw, evs, fail, deadline, which, limit := t.snapshot(opts)
		if opts.OnTool != nil {
			for _, ev := range evs {
				opts.OnTool(ev)
			}
		}

		sent = deliver(raw, sent, opts.OnText)

		if fail != nil {
			return t.result(raw), false, fail
		}

		timer.Reset(time.Until(deadline))

		select {
		case m := <-ch:
			deliver(t.text(), sent, opts.OnText) // chunks that came with the reply

			res, err = s.finish(t, m)

			return res, true, err
		case <-t.wake:
		case <-timer.C:
			if time.Now().Before(deadline) {
				continue
			}

			return t.result(raw), false, &Error{Kind: KindTimeout, Agent: a.name, Which: which, Limit: limit}
		case <-ctx.Done():
			return t.result(raw), false, &Error{Kind: KindCanceled, Agent: a.name, Err: ctx.Err()}
		case <-a.done:
			select {
			case m := <-ch:
				deliver(t.text(), sent, opts.OnText)

				res, err = s.finish(t, m)

				return res, true, err
			default:
				return t.result(raw), false, a.diedError(nil)
			}
		}
	}
}

// deliver passes text past offset sent to onText and returns the new
// offset. Chunks are cleaned on their own; a CRLF split across two chunks
// only affects the preview, not Result.Text.
func deliver(raw string, sent int, onText func(string)) int {
	if onText != nil && len(raw) > sent {
		if c := cleanText(raw[sent:]); c != "" {
			onText(c)
		}
	}

	return len(raw)
}

// snapshot returns the text so far, pending tool events, a limit failure,
// and the next deadline with the name and length of the timeout behind it.
func (t *turn) snapshot(opts PromptOptions) (raw string, evs []ToolEvent, fail *Error, deadline time.Time, which string, limit time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()

	deadline = t.start.Add(24 * time.Hour)
	pick := func(d time.Duration, from time.Time, name string) {
		if d > 0 && from.Add(d).Before(deadline) {
			deadline, which, limit = from.Add(d), name, d
		}
	}

	pick(opts.Total, t.start, "total")

	if t.firstAt.IsZero() {
		pick(opts.FirstText, t.start, "first text")
	} else {
		pick(opts.Silence, t.lastAt, "silence")
	}

	if len(t.toolEvents) > 0 {
		evs = t.toolEvents
		t.toolEvents = nil
	}

	return t.raw.String(), evs, t.fail, deadline, which, limit
}

func (t *turn) result(raw string) Result {
	t.mu.Lock()
	defer t.mu.Unlock()

	r := Result{Text: cleanText(raw), Elapsed: time.Since(t.start), Tools: t.tools, Messages: t.messages, Unknown: t.unknown}
	if !t.firstAt.IsZero() {
		r.FirstText = t.firstAt.Sub(t.start)
	}

	return r
}

func (s *Session) finish(t *turn, m *message) (Result, error) {
	res := t.result(t.text())

	var pr promptResult
	if err := s.agent.decode("session/prompt", m, &pr); err != nil {
		return res, err
	}

	res.StopReason, res.Usage = pr.StopReason, pr.Usage

	if strings.TrimSpace(res.Text) == "" {
		return res, &Error{Kind: KindEmpty, Agent: s.agent.name, Tools: res.Tools, Message: pr.StopReason}
	}

	return res, nil
}

func (t *turn) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.raw.String()
}

// abandon cancels a turn the caller gave up on, without waiting for it.
func (s *Session) abandon(ctx context.Context, t *turn, ch chan *message, id int64) {
	a := s.agent

	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()

	if !a.Alive() {
		a.forget(id)
		s.release()

		return
	}

	_ = a.notify(context.WithoutCancel(ctx), "session/cancel", map[string]string{"sessionId": s.id})

	go func() {
		timer := time.NewTimer(cancelGrace)
		defer timer.Stop()

		select {
		case <-ch:
		case <-a.done:
		case <-timer.C:
			a.stop(&Error{Kind: KindDied, Agent: a.name, Message: "the turn did not end after session/cancel"})
		}

		a.forget(id)
		s.release()
	}()
}

func (s *Session) release() {
	a := s.agent

	a.mu.Lock()
	delete(a.turns, s.id)
	a.active--
	a.lastUse = time.Now()
	idle, onIdle := a.sessions == 0 && a.active == 0, a.onIdle
	a.mu.Unlock()

	<-s.busy

	if idle && onIdle != nil {
		onIdle()
	}
}

// The note* methods run on the reader goroutine.

// turnFor returns the session's running turn, or the only running turn
// for a message with no session ID.
func (a *Agent) turnFor(sessionID string) *turn {
	a.mu.Lock()
	defer a.mu.Unlock()

	if t := a.turns[sessionID]; t != nil {
		return t
	}

	if sessionID == "" && len(a.turns) == 1 {
		for _, t := range a.turns {
			return t
		}
	}

	return nil
}

// isOpen reports whether sessionID names a session bqui opened.
func (a *Agent) isOpen(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.open[sessionID] != nil
}

// maxHeldUnknown bounds the notifications held while a session/new is in
// flight; one past it counts as unknown at once.
const maxHeldUnknown = MaxUnknown

// hold sets aside a notification for the unregistered sessionID while a
// session/new is in flight: an agent may send a new session's first
// updates before its reply, or the reader may see them before the caller
// registers the session. It reports false when nothing is in flight or
// the buffer is full.
func (a *Agent) hold(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.newCalls == 0 || len(a.held) >= maxHeldUnknown {
		return false
	}

	a.held = append(a.held, sessionID)

	return true
}

// settleHeld ends a session/new call: held notifications for a session
// that is now open are dropped, and once no call is in flight the rest
// count as unknown.
func (a *Agent) settleHeld() {
	a.mu.Lock()
	a.newCalls--

	a.held = slices.DeleteFunc(a.held, func(id string) bool { return a.open[id] != nil })

	var stray []string
	if a.newCalls == 0 {
		stray, a.held = a.held, nil
	}
	a.mu.Unlock()

	for _, id := range stray {
		a.noteUnknown(id, "notification for unknown session")
	}
}

// unattributed returns the turns a message that names no running turn
// counts against: every running turn when it names no session or one bqui
// never opened (a stray response, a made-up session), none when its
// session is open but idle (late messages of a finished turn).
func (a *Agent) unattributed(sessionID string) []*turn {
	a.mu.Lock()
	defer a.mu.Unlock()

	if sessionID != "" && a.open[sessionID] != nil {
		return nil
	}

	out := make([]*turn, 0, len(a.turns))
	for _, t := range a.turns {
		out = append(out, t)
	}

	return out
}

// refuse records the turn's refused call id. t.mu is held.
func (t *turn) refuse(id string) {
	if id == "" || len(t.refused) >= maxQueuedToolEvents {
		return
	}

	if t.refused == nil {
		t.refused = map[string]struct{}{}
	}

	t.refused[id] = struct{}{}
}

// count adds one message to the turn and enforces MaxMessages; it reports
// whether the turn still accepts updates.
func (a *Agent) count(t *turn) bool {
	if t.stopped || t.fail != nil {
		return false
	}

	t.messages++
	if t.messages > MaxMessages {
		t.fail = &Error{Kind: KindFlood, Agent: a.name}
		t.signal()

		return false
	}

	return true
}

func (a *Agent) noteMessage(sessionID string) {
	if t := a.turnFor(sessionID); t != nil {
		t.mu.Lock()
		a.count(t)
		t.mu.Unlock()
	}
}

func (a *Agent) noteActivity(sessionID string) {
	if t := a.turnFor(sessionID); t != nil {
		t.mu.Lock()
		if a.count(t) && !t.firstAt.IsZero() {
			t.lastAt = time.Now()
		}
		t.mu.Unlock()
	}
}

func (a *Agent) noteText(sessionID, text string) {
	t := a.turnFor(sessionID)
	if t == nil {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if !a.count(t) {
		return
	}

	if t.raw.Len()+len(text) > MaxReplyBytes {
		t.fail = &Error{Kind: KindTooLarge, Agent: a.name}
		t.signal()

		return
	}

	now := time.Now()
	if t.firstAt.IsZero() && text != "" {
		t.firstAt = now
	}

	t.lastAt = now
	t.raw.WriteString(text)
	t.signal()
}

func (a *Agent) noteTool(sessionID, toolCallID string) {
	if t := a.turnFor(sessionID); t != nil {
		t.mu.Lock()
		if a.count(t) {
			t.tools++
			t.refuse(toolCallID)
		}
		t.mu.Unlock()
	}

	a.log.Info("acp tool request refused", "agent", a.name, "session", sessionID)
}

func (a *Agent) noteToolEvent(sessionID string, ev ToolEvent, refused bool) {
	if t := a.turnFor(sessionID); t != nil {
		t.mu.Lock()
		t.noteCall(ev)

		_, wasRefused := t.refused[ev.ToolCallID]

		if a.count(t) {
			switch {
			case refused:
				t.tools++
				t.refuse(ev.ToolCallID)
			case wasRefused:
				// An update of a refused call: no progress, no activity.
			default:
				if !t.firstAt.IsZero() {
					t.lastAt = time.Now()
				}

				if len(t.toolEvents) >= maxQueuedToolEvents {
					copy(t.toolEvents, t.toolEvents[1:])
					t.toolEvents = t.toolEvents[:maxQueuedToolEvents-1]
				}

				t.toolEvents = append(t.toolEvents, ev)
				t.signal()
			}
		}
		t.mu.Unlock()
	}

	if refused {
		a.log.Info("acp tool call refused", "agent", a.name, "session", sessionID, "tool", ev.Name, "title", ev.Title)
	}
}

// named fills in the tool and server of a permission request that gives
// only its toolCallId, from the turn's tool_call event with that ID. A
// request with a name, server, title, input, content or locations of its
// own, or a kind other than "execute", stays as it is, and each call
// names at most one request.
func (a *Agent) named(req PermissionRequest) PermissionRequest {
	if req.ToolName != "" || req.ServerName != "" || req.ToolCallID == "" || req.Title != "" ||
		(req.Kind != "" && req.Kind != "execute") ||
		!emptyJSON(req.RawInput) || !emptyJSON(req.Content) || !emptyJSON(req.Locations) {
		return req
	}

	if t := a.turnFor(req.SessionID); t != nil {
		t.mu.Lock()
		id, ok := t.calls[req.ToolCallID]
		delete(t.calls, req.ToolCallID)
		t.mu.Unlock()

		if ok {
			req.ToolName, req.ServerName = id.name, id.server
		}
	}

	return req
}

// emptyJSON reports whether raw holds no value.
func emptyJSON(raw json.RawMessage) bool {
	v := bytes.TrimSpace(raw)

	return len(v) == 0 || string(v) == "null"
}

// noteUnknown counts a message bqui does not understand. Beyond MaxUnknown
// in one turn the stream counts as malformed and the process is stopped.
func (a *Agent) noteUnknown(sessionID, what string) {
	a.log.Debug("acp unknown message", "agent", a.name, "what", what)

	turns := a.unattributed(sessionID)
	if t := a.turnFor(sessionID); t != nil {
		turns = []*turn{t}
	}

	for _, t := range turns {
		t.mu.Lock()
		over := false

		if a.count(t) {
			t.unknown++
			over = t.unknown > MaxUnknown
		}
		t.mu.Unlock()

		if over {
			e := &Error{Kind: KindMalformed, Agent: a.name, Message: fmt.Sprintf("over %d unknown messages", MaxUnknown)}

			t.mu.Lock()
			t.fail = e
			t.signal()
			t.mu.Unlock()

			a.stop(e)

			return
		}
	}
}
