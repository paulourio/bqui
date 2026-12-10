// Package fakeacp is a scripted ACP agent for tests and the VM smoke
// (docs/compose.md, Testing). It replays a JSON Script: delays, chunked
// text, tool requests, errors, floods, oversized lines, hangs and exits,
// and records every message it receives.
package fakeacp

import (
	"bufio"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Script drives one fake agent process.
type Script struct {
	// ExitBeforeInit, when nonzero, writes Stderr and exits with this
	// status before answering initialize.
	ExitBeforeInit int      `json:"exitBeforeInit,omitempty"`
	Stderr         []string `json:"stderr,omitempty"`
	// Garbage prints a non-JSON line instead of the initialize reply.
	Garbage bool `json:"garbage,omitempty"`
	// ProtocolVersion answers initialize; 0 means 1.
	ProtocolVersion int  `json:"protocolVersion,omitempty"`
	HangInit        bool `json:"hangInit,omitempty"`
	HangNewSession  bool `json:"hangNewSession,omitempty"`
	// AuthRequired fails session/new with -32000, as a logged-out Kiro.
	AuthRequired bool `json:"authRequired,omitempty"`
	// ModelStyle "kiro" offers models only as the "model" config option
	// and fails session/set_model with -32603; "kiro38" does the same but
	// leaves the option out of session/new and sends it only in
	// set_config_option replies, as Kiro 3.8.0 does; "codex" lists them
	// once per effort level as model[effort], as codex-acp does; anything
	// else also lists them under "models", as Antigravity does.
	ModelStyle string `json:"modelStyle,omitempty"`
	// CatalogDelayMS, with a Kiro style, lists only the current model
	// until this long after session/new, then sends the whole catalog as
	// a config_option_update, as a cold Kiro 3.8 does.
	CatalogDelayMS int `json:"catalogDelayMs,omitempty"`
	// SessionCaps are advertised session capabilities, such as "delete".
	SessionCaps []string `json:"sessionCaps,omitempty"`
	// SpawnChild starts a sleeping child process in the same group and
	// writes its PID to the record as {"child":pid}.
	SpawnChild bool `json:"spawnChild,omitempty"`
	// EscapeChild starts a sleeping child in a session of its own that
	// keeps the agent's stderr open after the agent exits, and records its
	// PID as SpawnChild does.
	EscapeChild bool `json:"escapeChild,omitempty"`
	// Turns answer session/prompt in order; the last one repeats.
	Turns []Turn `json:"turns,omitempty"`
}

// Turn is the scripted answer to one session/prompt.
type Turn struct {
	DelayMS       int                `json:"delayMs,omitempty"` // before the first update
	Thought       bool               `json:"thought,omitempty"` // one thought chunk first
	Permission    bool               `json:"permission,omitempty"`
	PermissionReq *PermissionScript  `json:"permissionReq,omitempty"`
	ToolUpdates   []ToolUpdateScript `json:"toolUpdates,omitempty"`
	MCPCalls      []MCPCallScript    `json:"mcpCalls,omitempty"`
	FSRead        bool               `json:"fsRead,omitempty"`
	ToolCall      bool               `json:"toolCall,omitempty"`
	Extension     int                `json:"extension,omitempty"` // _fake/* notifications
	Unknown       int                `json:"unknown,omitempty"`   // unknown notifications
	Flood         int                `json:"flood,omitempty"`     // known no-op updates
	BigLine       int                `json:"bigLine,omitempty"`   // one update of about this many bytes
	Chunks        []string           `json:"chunks,omitempty"`
	ChunkDelayMS  int                `json:"chunkDelayMs,omitempty"`
	TextBytes     int                `json:"textBytes,omitempty"` // extra text of 'x' in 64 KiB chunks
	CRLF          bool               `json:"crlf,omitempty"`      // send chunks with CRLF and a NUL
	// Error answers the prompt with this JSON-RPC error after the chunks.
	Error *RPCError `json:"error,omitempty"`
	// Exit, when nonzero, exits with this status after the chunks without
	// answering.
	Exit int `json:"exit,omitempty"`
	// Hang never answers; IgnoreCancel also ignores session/cancel.
	Hang         bool   `json:"hang,omitempty"`
	IgnoreCancel bool   `json:"ignoreCancel,omitempty"`
	StopReason   string `json:"stopReason,omitempty"`
}

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type agent struct {
	script Script
	out    io.Writer
	wmu    sync.Mutex
	rec    *os.File
	recMu  sync.Mutex
	turnN  int

	mu          sync.Mutex
	cancels     map[string]map[string]chan struct{} // sessionId → requestId → cancel chan
	mcpServers  map[string][]MCPServer              // sessionId → mcpServers from session/new
	replies     map[string]chan json.RawMessage
	nextID      int
	nextSession int
	exitCode    chan int
	model       string // the model config option's value; "" is "auto"
	effort      string // the effortLevel option's value; "" is the model's default
	cold        bool   // the catalog has not loaded yet (Script.CatalogDelayMS)
}

// Run runs the fake agent and returns its exit status. Flags: -script
// <file> (JSON Script), -record <file> (JSON lines of received
// messages), -sleep (sleep for a minute; used for SpawnChild).
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fakeacp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	scriptPath := fs.String("script", "", "JSON script file")
	recordPath := fs.String("record", "", "file to append received messages to")
	sleep := fs.Bool("sleep", false, "sleep for a minute and exit")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *sleep {
		time.Sleep(time.Minute)

		return 0
	}

	a := &agent{
		out:        stdout,
		cancels:    map[string]map[string]chan struct{}{},
		mcpServers: map[string][]MCPServer{},
		replies:    map[string]chan json.RawMessage{},
		exitCode:   make(chan int, 1),
	}

	if *scriptPath != "" {
		b, err := os.ReadFile(*scriptPath)
		if err == nil {
			err = json.Unmarshal(b, &a.script)
		}

		if err != nil {
			fmt.Fprintln(stderr, "fakeacp:", err)

			return 2
		}
	}

	if *recordPath != "" {
		f, err := os.OpenFile(*recordPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(stderr, "fakeacp:", err)

			return 2
		}
		defer f.Close()

		a.rec = f
	}

	if a.script.SpawnChild {
		a.spawnChild(stderr, nil)
	}

	if a.script.EscapeChild {
		a.spawnChild(stderr, &syscall.SysProcAttr{Setsid: true})
	}

	if s := a.script; s.ExitBeforeInit != 0 {
		for _, l := range s.Stderr {
			fmt.Fprintln(stderr, l)
		}

		return s.ExitBeforeInit
	}

	for _, l := range a.script.Stderr {
		fmt.Fprintln(stderr, l)
	}

	go a.readLoop(stdin)

	return <-a.exitCode
}

// spawnChild starts a sleeping child. With attr set (EscapeChild) it
// leaves the process group and inherits the agent's stderr.
func (a *agent) spawnChild(stderr io.Writer, attr *syscall.SysProcAttr) {
	self, err := os.Executable()
	if err != nil {
		return
	}

	c := exec.Command(self, "-sleep") //nolint:noctx // a SpawnChild dies with the process group; tests kill an EscapeChild
	c.Env = os.Environ()

	if attr != nil {
		c.SysProcAttr = attr
		c.Stderr = os.Stderr
	}

	if err := c.Start(); err != nil {
		fmt.Fprintln(stderr, "fakeacp: child:", err)

		return
	}

	a.record(map[string]int{"child": c.Process.Pid})
}

func (a *agent) record(v any) {
	if a.rec == nil {
		return
	}

	b, _ := json.Marshal(v)

	a.recMu.Lock()
	_, _ = a.rec.Write(append(b, '\n'))
	a.recMu.Unlock()
}

func (a *agent) exit(code int) {
	select {
	case a.exitCode <- code:
	default:
	}
}

func (a *agent) readLoop(stdin io.Reader) {
	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)

	for sc.Scan() {
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}

		a.record(m)
		a.handle(&m)
	}

	if err := sc.Err(); err != nil {
		a.cancelAll()
		a.exit(4)
	}

	a.cancelAll()
	a.exit(0)
}

func (a *agent) send(m any) {
	b, _ := json.Marshal(m)

	a.wmu.Lock()
	defer a.wmu.Unlock()

	_, _ = a.out.Write(append(b, '\n'))
}

func (a *agent) reply(id json.RawMessage, result any) {
	b, _ := json.Marshal(result)
	a.send(msg{JSONRPC: "2.0", ID: id, Result: b})
}

func (a *agent) fail(id json.RawMessage, code int, message string) {
	a.send(msg{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: message}})
}

func (a *agent) notify(method string, params any) {
	b, _ := json.Marshal(params)
	a.send(msg{JSONRPC: "2.0", Method: method, Params: b})
}

func (a *agent) update(sessionID string, update map[string]any) {
	a.notify("session/update", map[string]any{"sessionId": sessionID, "update": update})
}

func (a *agent) cancelSession(sessionID, reqID string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if sessionID == "" {
		a.cancelAllLocked()

		return
	}

	reqs := a.cancels[sessionID]
	if len(reqs) == 0 {
		return
	}

	if reqID != "" {
		if ch, ok := reqs[reqID]; ok {
			close(ch)
			delete(reqs, reqID)

			if len(reqs) == 0 {
				delete(a.cancels, sessionID)
			}
		}

		return
	}

	for id, ch := range reqs {
		close(ch)
		delete(reqs, id)
	}

	delete(a.cancels, sessionID)
}

func (a *agent) cancelAll() {
	a.mu.Lock()
	a.cancelAllLocked()
	a.mu.Unlock()
}

func (a *agent) cancelAllLocked() {
	for sid, reqs := range a.cancels {
		for id, ch := range reqs {
			close(ch)
			delete(reqs, id)
		}

		delete(a.cancels, sid)
	}
}

func (a *agent) handle(m *msg) {
	if m.Method == "" { // a reply to one of our requests
		a.mu.Lock()
		ch := a.replies[string(m.ID)]
		a.mu.Unlock()

		if ch != nil {
			ch <- m.Result
		}

		return
	}

	switch m.Method {
	case "initialize":
		a.initialize(m)
	case "session/new":
		a.newSession(m)
	case "session/set_model":
		if a.kiroStyle() {
			a.fail(m.ID, -32603, "Internal error")
		} else {
			a.reply(m.ID, map[string]any{})
		}
	case "session/set_config_option":
		var p struct {
			ConfigID string `json:"configId"`
			Value    string `json:"value"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			a.mu.Lock()
			switch p.ConfigID {
			case "model":
				a.model, a.effort = p.Value, ""
			case "effortLevel":
				a.effort = p.Value
			}
			a.mu.Unlock()
		}

		a.reply(m.ID, map[string]any{"configOptions": a.configOptions()})
	case "session/prompt":
		a.startPrompt(m)
	case "session/cancel":
		var p struct {
			SessionID string          `json:"sessionId"`
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		a.cancelSession(p.SessionID, string(p.RequestID))
	case "session/delete", "session/close":
		a.reply(m.ID, map[string]any{})
	default:
		if len(m.ID) > 0 {
			a.fail(m.ID, -32601, "Method not found: "+m.Method)
		}
	}
}

func (a *agent) initialize(m *msg) {
	s := a.script

	switch {
	case s.HangInit:
		return
	case s.Garbage:
		a.wmu.Lock()
		_, _ = io.WriteString(a.out, "Welcome to fake-cli! Type /help\n")
		a.wmu.Unlock()

		return
	}

	pv := s.ProtocolVersion
	if pv == 0 {
		pv = 1
	}

	caps := map[string]any{}
	for _, c := range s.SessionCaps {
		caps[c] = map[string]any{}
	}

	a.reply(m.ID, map[string]any{
		"protocolVersion": pv,
		"agentCapabilities": map[string]any{
			"sessionCapabilities": caps,
			"_meta":               map[string]any{"fake": map[string]any{"systemPrompt": map[string]any{"append": true}}},
		},
		"agentInfo":   map[string]any{"name": "Fake ACP", "version": "1.0.0"},
		"authMethods": []map[string]any{{"id": "fake-login", "name": "Fake login", "description": "Run 'fake login'"}},
	})
}

func (a *agent) kiroStyle() bool {
	return a.script.ModelStyle == "kiro" || a.script.ModelStyle == "kiro38"
}

// configOptions are the session's options as Kiro 3.8.2 sends them: the
// model choices, with think-1's effort levels in _meta.kiro, and the
// effortLevel option while think-1 is the model.
func (a *agent) configOptions() []map[string]any {
	a.mu.Lock()
	cur, effort, cold := cmp.Or(a.model, "auto"), cmp.Or(a.effort, "medium"), a.cold
	a.mu.Unlock()

	if cold {
		// Kiro's pinnedModelConfigOption: only the current model.
		return []map[string]any{{
			"id": "model", "category": "model", "type": "select", "currentValue": cur,
			"options": []map[string]any{{"value": cur, "name": cur}},
		}}
	}

	opts := []map[string]any{{
		"id": "model", "category": "model", "type": "select", "currentValue": cur,
		"options": []map[string]any{
			{"value": "auto", "name": "auto"},
			{"group": "fast", "name": "Fast", "options": []map[string]any{{"value": "fast-1", "name": "Fast 1"}}},
			{"value": "think-1", "name": "Think 1", "_meta": map[string]any{"kiro": map[string]any{
				"hasEffort": true, "effortLevels": []string{"low", "medium", "high"}, "defaultEffortLevel": "medium",
			}}},
		},
	}}

	if cur == "think-1" {
		opts = append(opts, map[string]any{
			"id": "effortLevel", "name": "Effort", "category": "thought_level", "type": "select", "currentValue": effort,
			"options": []map[string]any{{"value": "low", "name": "Low"}, {"value": "medium", "name": "Medium"}, {"value": "high", "name": "High"}},
		})
	}

	return opts
}

func (a *agent) newSession(m *msg) {
	s := a.script

	switch {
	case s.HangNewSession:
		return
	case s.AuthRequired:
		a.fail(m.ID, -32000, "Authentication required. Not logged in. Run `fake login` first.")

		return
	}

	var np struct {
		MCPServers []MCPServer `json:"mcpServers"`
	}
	_ = json.Unmarshal(m.Params, &np)

	a.mu.Lock()
	a.nextSession++
	sid := fmt.Sprintf("fake-session-%d", a.nextSession)
	if len(np.MCPServers) > 0 {
		a.mcpServers[sid] = np.MCPServers
	}

	if s.CatalogDelayMS > 0 {
		a.cold = true
	}
	a.mu.Unlock()

	if s.CatalogDelayMS > 0 {
		go func() {
			time.Sleep(time.Duration(s.CatalogDelayMS) * time.Millisecond)

			a.mu.Lock()
			a.cold = false
			a.mu.Unlock()

			a.notify("session/update", map[string]any{"sessionId": sid, "update": map[string]any{
				"sessionUpdate": "config_option_update", "configOptions": a.configOptions(),
			}})
		}()
	}

	res := map[string]any{"sessionId": sid, "configOptions": a.configOptions()}
	if s.ModelStyle == "kiro38" {
		res["configOptions"] = []map[string]any{}
	}

	switch {
	case s.ModelStyle == "codex":
		// codex-acp 2.13 (createModelState): each model once per effort
		// level as model[effort], and the model and reasoning_effort
		// config options beside them.
		res["models"] = map[string]any{
			"availableModels": []map[string]any{
				{"modelId": "big-1[medium]", "name": "Big 1 (medium)"},
				{"modelId": "deep-1[minimal]", "name": "Deep 1 (minimal)"},
				{"modelId": "deep-1[low]", "name": "Deep 1 (low)"},
				{"modelId": "deep-1[high]", "name": "Deep 1 (high)"},
			},
			"currentModelId": "big-1[medium]",
		}
		res["configOptions"] = []map[string]any{
			{
				"id": "model", "category": "model", "type": "select", "currentValue": "big-1",
				"options": []map[string]any{{"value": "big-1", "name": "Big 1"}, {"value": "deep-1", "name": "Deep 1"}},
			},
			{
				"id": "reasoning_effort", "category": "thought_level", "type": "select", "currentValue": "medium",
				"options": []map[string]any{{"value": "medium", "name": "Medium"}},
			},
		}
	case !a.kiroStyle():
		res["models"] = map[string]any{
			// deep-1 is listed per effort level, as Antigravity lists its
			// models.
			"availableModels": []map[string]any{
				{"modelId": "big-1", "name": "Big 1"},
				{"modelId": "small-1", "name": "Small 1"},
				{"modelId": "deep-1-high", "name": "Deep 1 (High)"},
				{"modelId": "deep-1-low", "name": "Deep 1 (Low)"},
			},
			"currentModelId": "big-1",
		}
	}

	a.notify("_fake/sessions/changed", map[string]any{"sessionId": sid})
	a.reply(m.ID, res)
}

func (a *agent) nextTurn() Turn {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.script.Turns) == 0 {
		return Turn{Chunks: []string{"ok"}}
	}

	t := a.script.Turns[min(a.turnN, len(a.script.Turns)-1)]
	a.turnN++

	return t
}

// request sends a request to the client and waits up to 10 s for its
// result.
func (a *agent) request(method string, params any) json.RawMessage {
	a.mu.Lock()
	a.nextID++
	id := fmt.Sprintf("%q", fmt.Sprintf("fake-%d", a.nextID))
	ch := make(chan json.RawMessage, 1)
	a.replies[id] = ch
	a.mu.Unlock()

	b, _ := json.Marshal(params)
	a.send(msg{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: b})

	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		return nil
	}
}

// startPrompt claims the next scripted turn and registers the cancellation
// channel synchronously on readLoop so turn assignment is ordered by
// arrival and an immediate session/cancel cannot race prompt startup.
func (a *agent) startPrompt(m *msg) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(m.Params, &p)

	sid := p.SessionID
	if sid == "" {
		sid = "fake-session-1"
	}

	reqID := string(m.ID)
	t := a.nextTurn()
	cancel := make(chan struct{})

	a.mu.Lock()
	if a.cancels[sid] == nil {
		a.cancels[sid] = map[string]chan struct{}{}
	}

	a.cancels[sid][reqID] = cancel
	a.mu.Unlock()

	go a.prompt(m, sid, reqID, t, cancel)
}

func (a *agent) prompt(m *msg, sid, reqID string, t Turn, cancel chan struct{}) {
	defer func() {
		a.mu.Lock()
		if reqs := a.cancels[sid]; reqs != nil {
			if reqs[reqID] == cancel {
				delete(reqs, reqID)
			}

			if len(reqs) == 0 {
				delete(a.cancels, sid)
			}
		}
		a.mu.Unlock()
	}()

	if t.IgnoreCancel {
		cancel = make(chan struct{})
	}

	if !sleep(time.Duration(t.DelayMS)*time.Millisecond, cancel) {
		a.reply(m.ID, map[string]any{"stopReason": "cancelled"})

		return
	}

	a.preamble(sid, t, cancel)

	mcpText := a.runMCPCalls(sid, t.MCPCalls, cancel)

	if !a.stream(sid, t, mcpText, cancel) {
		a.reply(m.ID, map[string]any{"stopReason": "cancelled"})

		return
	}

	switch {
	case t.Exit != 0:
		a.exit(t.Exit)
	case t.Hang:
		<-cancel
		a.reply(m.ID, map[string]any{"stopReason": "cancelled"})
	case t.Error != nil:
		a.fail(m.ID, t.Error.Code, t.Error.Message)
	default:
		reason := t.StopReason
		if reason == "" {
			reason = "end_turn"
		}

		a.reply(m.ID, map[string]any{
			"stopReason": reason,
			"usage":      map[string]int{"inputTokens": 10, "outputTokens": 2, "totalTokens": 12},
		})
	}
}

// preamble sends the turn's non-text messages.
func (a *agent) preamble(sid string, t Turn, cancel chan struct{}) {
	for range t.Extension {
		a.notify("_fake/status", map[string]any{"sessionId": sid})
	}

	for range t.Unknown {
		a.notify("fake/whatever", map[string]any{"sessionId": sid})
	}

	for range t.Flood {
		a.update(sid, map[string]any{"sessionUpdate": "usage_update", "used": 1, "size": 2})
	}

	if t.BigLine > 0 {
		a.update(sid, map[string]any{
			"sessionUpdate":     "available_commands_update",
			"availableCommands": []map[string]any{{"name": strings.Repeat("c", t.BigLine)}},
		})
	}

	if t.Thought {
		a.update(sid, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "hmm"}})
	}

	if t.ToolCall {
		a.update(sid, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "run_command"})
	}

	for _, tu := range t.ToolUpdates {
		if tu.AfterChunk == 0 {
			a.emitToolUpdate(sid, tu, cancel)
		}
	}

	if t.Permission {
		a.askPermission(sid, PermissionScript{Title: "run_command"})
	}

	if t.PermissionReq != nil {
		a.askPermission(sid, *t.PermissionReq)
	}

	if t.FSRead {
		r := a.request("fs/read_text_file", map[string]any{"sessionId": sid, "path": "/etc/hosts"})
		a.record(map[string]json.RawMessage{"fsResult": r})
	}
}

func (a *agent) emitToolUpdate(sid string, tu ToolUpdateScript, cancel chan struct{}) {
	if tu.DelayMS > 0 && !sleep(msDuration(tu.DelayMS), cancel) {
		return
	}

	kind := tu.Kind
	if kind == "" {
		kind = "tool_call"
	}

	upd := map[string]any{
		"sessionUpdate": kind,
		"toolCallId":    cmp.Or(tu.ToolCallID, "t1"),
		"title":         tu.Title,
	}
	if tu.Name != "" {
		upd["name"] = tu.Name
	}

	if tu.Status != "" {
		upd["status"] = tu.Status
	}

	if len(tu.RawInput) > 0 {
		upd["rawInput"] = tu.RawInput
	}

	if tu.ServerName != "" {
		upd["_meta"] = map[string]any{"kiro": map[string]any{"serverName": tu.ServerName, "toolName": tu.Name}}
	}

	a.update(sid, upd)
}

func (a *agent) stream(sid string, t Turn, mcpText string, cancel chan struct{}) bool {
	chunks := make([]string, 0, len(t.Chunks)+1)
	for _, c := range t.Chunks {
		if mcpText != "" {
			c = strings.ReplaceAll(c, "{{mcp_result}}", mcpText)
		}

		chunks = append(chunks, c)
	}

	for n := t.TextBytes; n > 0; n -= 64 << 10 {
		chunks = append(chunks, strings.Repeat("x", min(n, 64<<10)))
	}

	for i, c := range chunks {
		if i > 0 && !sleep(time.Duration(t.ChunkDelayMS)*time.Millisecond, cancel) {
			return false
		}

		if t.CRLF {
			c = strings.ReplaceAll(c, "\n", "\r\n") + "\x00"
		}

		a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": c}})

		for _, tu := range t.ToolUpdates {
			if tu.AfterChunk == i+1 {
				a.emitToolUpdate(sid, tu, cancel)
			}
		}
	}

	return true
}

func msDuration(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }

// sleep waits d unless cancel closes first; it reports whether the full
// wait elapsed.
func sleep(d time.Duration, cancel chan struct{}) bool {
	if d <= 0 {
		select {
		case <-cancel:
			return false
		default:
			return true
		}
	}

	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-t.C:
		return true
	case <-cancel:
		return false
	}
}
