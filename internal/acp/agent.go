// Package acp runs an AI coding CLI as an Agent Client Protocol (ACP) agent
// over stdio for Compose (docs/compose.md). It starts the process in its
// own process group, refuses every tool request, bounds everything the
// agent sends, and classifies failures as *Error values whose message is
// the text the Compose box shows. A Supervisor keeps one warm process per
// profile, stops it when idle and limits restarts.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Bounds from docs/compose.md.
const (
	// MaxLineBytes bounds one JSON-RPC line from the agent; a longer line
	// stops the process. The largest line seen, an unisolated Kiro with
	// 1,514 user skills, was 613 KB.
	MaxLineBytes = 2 << 20
	// MaxReplyBytes bounds the text of one turn; the request is cancelled
	// beyond it.
	MaxReplyBytes = 1 << 20
	// MaxMessages bounds the messages received during one turn.
	MaxMessages = 10000
	// MaxUnknown bounds the unknown or unmatched messages in one turn;
	// beyond it the stream counts as malformed.
	MaxUnknown = 100
	// StderrBytes is the size of the stderr ring.
	StderrBytes = 64 << 10
	// CancelGrace is how long a cancelled turn may take to end before the
	// process is stopped.
	CancelGrace = 5 * time.Second
	// TermGrace is the wait between SIGTERM and SIGKILL in Close.
	TermGrace = 2 * time.Second
	// writeTimeout bounds one write to the agent's stdin when the context
	// has no earlier deadline.
	writeTimeout = 10 * time.Second
	// protocolVersion is the ACP version bqui speaks.
	protocolVersion = 1
	maxStderrLine   = 1 << 10
	// stderrDrain bounds the wait for the rest of stderr once the agent
	// has exited: a grandchild that left the process group can hold the
	// pipe open for as long as it runs.
	stderrDrain = time.Second
	// maxQueuedReplies bounds outgoing responses to agent-initiated
	// requests so read never blocks on stdin writes and cannot deadlock
	// if both pipe buffers fill simultaneously.
	maxQueuedReplies = 32
)

// cancelGrace is CancelGrace; tests shorten it.
var cancelGrace = CancelGrace

// Command is how to start an agent. Path should be absolute; an app
// started from Finder has no useful PATH.
type Command struct {
	Path string
	Args []string
	Dir  string   // working directory
	Env  []string // nil inherits bqui's environment
}

// Options configures an Agent.
type Options struct {
	Logger        *slog.Logger // nil discards
	ClientName    string       // sent as clientInfo
	ClientVersion string
}

// Info is what the agent reported in initialize.
type Info struct {
	Name, Version string
	AuthMethods   []AuthMethod
	// SessionCapabilities names the optional session methods, such as
	// "close" or "delete".
	SessionCapabilities []string
	// Meta is the agent's raw _meta capabilities, such as
	// {"antigravity":{"systemPrompt":{"append":true}}}.
	Meta json.RawMessage
}

// Agent is one running ACP agent process. Its methods are safe for
// concurrent use and never run on the caller's main thread by themselves;
// callers keep them off the UI thread.
type Agent struct {
	name   string
	cmd    *exec.Cmd
	stdin  *os.File
	log    *slog.Logger
	stderr *ring
	info   Info

	wmu sync.Mutex // serializes writes

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan *message
	turns   map[string]*turn    // session ID → the running turn
	open    map[string]*Session // session ID → the open session, for config updates
	// newCalls counts session/new calls in flight. While one is, a
	// notification for an unregistered session is held in held (it may be
	// the new session's first update), at most maxHeldUnknown; heldDrop
	// settles them when a call ends.
	newCalls int
	held     []string
	lastUse  time.Time
	active   int  // turns in progress, including cancelled ones still draining
	sessions int  // sessions open or opening
	closing  bool // true once checkIdle commits to stopping the agent
	// onIdle, set by the supervisor, hears that the last session closed.
	onIdle func()
	initOK bool
	fail   *Error // why the reader stopped early, when it chose to

	replyQ     chan *message
	replyDone  chan struct{}
	readerDone chan struct{}
	exitDone   chan struct{}
	stderrDone chan struct{} // closed when stderr is read to its end
	done       chan struct{} // closed when the agent is gone for good
	exitDesc   string
}

// Start runs cmd and completes initialize before ctx ends. A failure
// leaves no process behind.
func Start(ctx context.Context, cmd Command, opts Options) (*Agent, error) {
	a, err := spawn(cmd, opts)
	if err != nil {
		return nil, err
	}

	if err := a.initialize(ctx, opts); err != nil {
		a.kill()
		<-a.done

		return nil, a.startError(ctx, err)
	}

	a.log.InfoContext(ctx, "acp agent started",
		"agent", a.name, "name", a.info.Name, "version", a.info.Version,
		"command", strings.Join(append([]string{cmd.Path}, cmd.Args...), " "))

	return a, nil
}

func spawn(cmd Command, opts Options) (*Agent, error) {
	name := filepath.Base(cmd.Path)
	log := opts.Logger

	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, &Error{Kind: KindDied, Agent: name, Err: err}
	}

	outR, outW, err := os.Pipe()
	if err != nil {
		closeAll(inR, inW)

		return nil, &Error{Kind: KindDied, Agent: name, Err: err}
	}

	errR, errW, err := os.Pipe()
	if err != nil {
		closeAll(inR, inW, outR, outW)

		return nil, &Error{Kind: KindDied, Agent: name, Err: err}
	}

	c := exec.Command(cmd.Path, cmd.Args...) //nolint:gosec,noctx // the user's own configured agent; its lifetime is managed by kill, not a context
	c.Dir = cmd.Dir
	c.Env = cmd.Env
	c.Stdin, c.Stdout, c.Stderr = inR, outW, errW
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := c.Start(); err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)

		return nil, &Error{Kind: KindNotFound, Agent: name, Err: err}
	}

	closeAll(inR, outW, errW) // the child holds its own copies

	a := &Agent{
		name: name, cmd: c, stdin: inW, log: log, stderr: newRing(StderrBytes),
		pending: map[int64]chan *message{}, turns: map[string]*turn{}, open: map[string]*Session{},
		lastUse: time.Now(), replyQ: make(chan *message, maxQueuedReplies),
		replyDone: make(chan struct{}), readerDone: make(chan struct{}),
		exitDone: make(chan struct{}), stderrDone: make(chan struct{}), done: make(chan struct{}),
	}

	go a.copyStderr(errR)
	go a.writeReplies()
	go a.read(outR)
	go a.wait()
	go func() {
		<-a.readerDone
		close(a.replyQ)
		<-a.replyDone
		<-a.exitDone
		// Errors built after done quote the stderr tail: let the copy
		// reach the lines the agent wrote before it exited.
		t := time.NewTimer(stderrDrain)
		select {
		case <-a.stderrDone:
		case <-t.C:
			a.log.Warn("acp stderr still open after exit", "agent", a.name, "waited", stderrDrain)
			_ = errR.Close() // ends the copy's read
		}
		t.Stop()
		a.failPending()
		close(a.done)
	}()

	return a, nil
}

func closeAll(fs ...*os.File) {
	for _, f := range fs {
		_ = f.Close()
	}
}

func (a *Agent) initialize(ctx context.Context, opts Options) error {
	params := initializeParams{ProtocolVersion: protocolVersion}
	if opts.ClientName != "" {
		params.ClientInfo = &implementation{Name: opts.ClientName, Version: opts.ClientVersion}
	}

	var res initializeResult
	if err := a.call(ctx, "initialize", params, &res); err != nil {
		return err
	}

	if res.ProtocolVersion != protocolVersion {
		return &Error{
			Kind: KindNotACP, Agent: a.name,
			Message: fmt.Sprintf("protocol version %d, want %d", res.ProtocolVersion, protocolVersion),
		}
	}

	info := Info{AuthMethods: res.AuthMethods, Meta: res.AgentCapabilities.Meta}
	if res.AgentInfo != nil {
		info.Name, info.Version = res.AgentInfo.Name, res.AgentInfo.Version
	}

	for k := range res.AgentCapabilities.SessionCapabilities {
		info.SessionCapabilities = append(info.SessionCapabilities, k)
	}

	a.mu.Lock()
	a.info = info
	a.initOK = true
	a.mu.Unlock()

	return nil
}

// startError turns a failed initialize into the start failure the box
// shows: an exit, a timeout, or what the reader saw.
func (a *Agent) startError(ctx context.Context, err error) error {
	var e *Error
	if errors.As(err, &e) && e.Kind != KindDied && e.Kind != KindCanceled {
		return e
	}

	a.mu.Lock()
	fail := a.fail
	a.mu.Unlock()

	switch {
	case fail != nil:
		return fail
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &Error{Kind: KindStartTimeout, Agent: a.name, Err: ctx.Err()}
	case ctx.Err() != nil:
		return &Error{Kind: KindCanceled, Agent: a.name, Err: ctx.Err()}
	default:
		return &Error{Kind: KindExited, Agent: a.name, Exit: a.exitDesc, Stderr: a.stderr.tail(stderrTailLines)}
	}
}

// Name is the program's base name, such as kiro-cli.
func (a *Agent) Name() string { return a.name }

// Info returns what the agent reported in initialize.
func (a *Agent) Info() Info {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.info
}

// Done is closed once the process has exited and its output is read.
func (a *Agent) Done() <-chan struct{} { return a.done }

// Alive reports whether the process is still running.
func (a *Agent) Alive() bool {
	select {
	case <-a.done:
		return false
	default:
		return true
	}
}

// StderrTail returns the last lines the agent wrote to stderr.
func (a *Agent) StderrTail() []string { return a.stderr.tail(stderrTailLines) }

// Close stops the process group: SIGTERM, then SIGKILL after TermGrace.
func (a *Agent) Close() {
	if !a.Alive() {
		return
	}

	_ = syscall.Kill(-a.cmd.Process.Pid, syscall.SIGTERM)

	t := time.NewTimer(TermGrace)
	defer t.Stop()

	select {
	case <-a.exitDone:
		a.kill() // children that ignored SIGTERM
	case <-t.C:
		a.kill()
	}

	<-a.done
}

// kill sends SIGKILL to the whole process group.
func (a *Agent) kill() {
	if a.cmd != nil && a.cmd.Process != nil {
		_ = syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL)
	}

	if a.stdin != nil {
		_ = a.stdin.Close()
	}
}

// stop records why the agent is being stopped and kills it.
func (a *Agent) stop(e *Error) {
	a.mu.Lock()
	first := a.fail == nil
	if first {
		a.fail = e
	}
	a.mu.Unlock()

	if first {
		a.log.Warn("acp agent stopped", "agent", a.name, "reason", e.Error())
	}

	a.kill()
}

func (a *Agent) hasFailed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.fail != nil
}

func (a *Agent) wait() {
	err := a.cmd.Wait()

	var ee *exec.ExitError

	switch {
	case err == nil:
		a.exitDesc = "status 0"
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			a.exitDesc = "signal " + ws.Signal().String()
		} else {
			a.exitDesc = fmt.Sprintf("status %d", ee.ExitCode())
		}
	default:
		a.exitDesc = err.Error()
	}

	close(a.exitDone)
	// Children may still hold stdout open; they go with the group.
	_ = syscall.Kill(-a.cmd.Process.Pid, syscall.SIGKILL)
}

func (a *Agent) copyStderr(r *os.File) {
	defer close(a.stderrDone)
	defer func() { _ = r.Close() }()

	sc := bufio.NewScanner(io.TeeReader(r, a.stderr))
	sc.Buffer(make([]byte, 0, 4096), maxStderrLine)

	for {
		for sc.Scan() {
			a.log.Debug("acp stderr", "agent", a.name, "line", cleanText(sc.Text()))
		}

		if !errors.Is(sc.Err(), bufio.ErrTooLong) {
			return
		}

		// Keep teeing into the ring after an over-long line.
		sc = bufio.NewScanner(io.TeeReader(r, a.stderr))
		sc.Buffer(make([]byte, 0, 4096), maxStderrLine)
	}
}

// read parses the agent's stdout until it closes or misbehaves.
func (a *Agent) read(r *os.File) {
	defer close(a.readerDone)
	defer func() { _ = r.Close() }()

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), MaxLineBytes)

	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}

		var m message
		if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
			a.stop(a.badOutput(line))

			return
		}

		a.dispatch(&m)

		if a.hasFailed() {
			return
		}
	}

	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		a.stop(&Error{
			Kind: KindMalformed, Agent: a.name,
			Message: fmt.Sprintf("a line over %d MiB", MaxLineBytes>>20),
		})
	}
}

func (a *Agent) badOutput(line []byte) *Error {
	a.mu.Lock()
	started := a.initOK
	a.mu.Unlock()

	sample := cutMessage(string(line[:min(len(line), 80)]))
	if !started {
		return &Error{Kind: KindNotACP, Agent: a.name, Message: fmt.Sprintf("it printed %q", sample)}
	}

	return &Error{Kind: KindMalformed, Agent: a.name, Message: fmt.Sprintf("not JSON-RPC: %q", sample)}
}

func (a *Agent) dispatch(m *message) {
	switch {
	case m.isResponse():
		id, ok := ourID(m.ID)

		a.mu.Lock()
		ch := a.pending[id]
		delete(a.pending, id)
		a.mu.Unlock()

		if !ok || ch == nil {
			a.noteUnknown("", "response to unknown id "+string(m.ID))

			return
		}

		ch <- m
	case m.isRequest():
		a.handleRequest(m)
	case m.Method != "":
		a.handleNotification(m)
	default:
		a.noteUnknown("", "message with no method or id")
	}
}

// permissionAllowed checks the open session's AllowPermission policy.
func (a *Agent) permissionAllowed(sessionID string, req PermissionRequest) bool {
	a.mu.Lock()
	s := a.open[sessionID]
	a.mu.Unlock()

	return s != nil && s.allowPerm != nil && s.allowPerm(req)
}

// handleRequest answers the agent's own requests. bqui advertises no fs or
// terminal capability and refuses every permission unless the session's
// AllowPermission policy explicitly permits it.
func (a *Agent) handleRequest(m *message) {
	var sid struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(m.Params, &sid)

	switch {
	case m.Method == "session/request_permission":
		var p permissionParams
		_ = json.Unmarshal(m.Params, &p)

		req := a.named(p.request())
		if a.permissionAllowed(p.SessionID, req) {
			if out, ok := approval(p); ok {
				a.noteActivity(p.SessionID)
				a.log.Info("acp tool request allowed", "agent", a.name, "session", p.SessionID,
					"tool", req.ToolName, "server", req.ServerName)
				a.respond(m.ID, out, nil)

				return
			}
		}

		a.noteTool(p.SessionID, p.ToolCall.ToolCallID)
		a.respond(m.ID, refusal(p), nil)
	case strings.HasPrefix(m.Method, "fs/"), strings.HasPrefix(m.Method, "terminal/"):
		a.noteTool(sid.SessionID, "")
		a.respond(m.ID, nil, &rpcError{Code: codeMethodNotFound, Message: "bqui does not offer " + m.Method})
	default:
		if !strings.HasPrefix(m.Method, "_") {
			a.noteUnknown(sid.SessionID, "request "+m.Method)
		} else {
			a.noteMessage(sid.SessionID)
		}

		a.respond(m.ID, nil, &rpcError{Code: codeMethodNotFound, Message: "method not found: " + m.Method})
	}
}

func (a *Agent) handleNotification(m *message) {
	var n sessionNotification
	_ = json.Unmarshal(m.Params, &n)

	// A session bqui never opened gets nothing; its messages count
	// against the running turns' bounds.
	if n.SessionID != "" && !a.isOpen(n.SessionID) {
		if !a.hold(n.SessionID) {
			a.noteUnknown(n.SessionID, "notification for unknown session")
		}

		return
	}

	switch {
	case m.Method == "session/update":
		kind := n.Update.SessionUpdate
		switch {
		case kind == "agent_message_chunk" && n.Update.Content.Type == "text":
			a.noteText(n.SessionID, n.Update.Content.Text)
		case kind == "agent_thought_chunk":
			a.noteActivity(n.SessionID)
		case kind == "tool_call":
			ev := n.toolEvent()
			refused := !a.permissionAllowed(n.SessionID, ev.permissionRequest(n.SessionID))
			a.noteToolEvent(n.SessionID, ev, refused)
		case kind == "tool_call_update":
			a.noteToolEvent(n.SessionID, n.toolEvent(), false)
		case kind == "config_option_update":
			a.noteMessage(n.SessionID)
			a.noteConfigUpdate(n.SessionID, n.Update.ConfigOptions)
		case sessionUpdateKinds[kind]:
			a.noteMessage(n.SessionID)
		default:
			a.noteUnknown(n.SessionID, "update "+kind)
		}
	case strings.HasPrefix(m.Method, "_"):
		a.noteMessage(n.SessionID) // an ACP extension, such as _kiro/*
	default:
		a.noteUnknown(n.SessionID, "notification "+m.Method)
	}
}

// noteConfigUpdate hands a config_option_update to its open session;
// options bqui cannot read are ignored.
func (a *Agent) noteConfigUpdate(sessionID string, raw json.RawMessage) {
	a.mu.Lock()
	s := a.open[sessionID]
	a.mu.Unlock()

	var opts []configOption
	if s != nil && json.Unmarshal(raw, &opts) == nil {
		s.noteConfigUpdate(opts)
	}
}

func (a *Agent) respond(id json.RawMessage, result any, rerr *rpcError) {
	m := &message{JSONRPC: "2.0", ID: id, Error: rerr}

	if rerr == nil {
		b, err := json.Marshal(result)
		if err != nil {
			return
		}

		m.Result = b
	}

	select {
	case a.replyQ <- m:
	default:
		a.stop(&Error{
			Kind:    KindMalformed,
			Agent:   a.name,
			Message: fmt.Sprintf("over %d unacknowledged requests", maxQueuedReplies),
		})
	}
}

// writeReplies drains outgoing responses to agent-initiated requests on a
// dedicated goroutine so read never blocks on stdin pipe writes.
func (a *Agent) writeReplies() {
	defer close(a.replyDone)

	for m := range a.replyQ {
		if !a.Alive() {
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		err := a.write(ctx, m)
		cancel()

		if err != nil {
			return
		}
	}
}

// write sends one message, bounded by ctx's deadline or writeTimeout. A
// write that times out means the agent stopped reading; the process is
// stopped.
func (a *Agent) write(ctx context.Context, m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("acp: encode %s: %w", m.Method, err)
	}

	dl := time.Now().Add(writeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}

	a.wmu.Lock()
	defer a.wmu.Unlock()

	_ = a.stdin.SetWriteDeadline(dl)

	if _, err := a.stdin.Write(append(b, '\n')); err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			a.stop(&Error{Kind: KindMalformed, Agent: a.name, Message: "it stopped reading its input"})
		}

		return a.diedError(err)
	}

	return nil
}

func (a *Agent) diedError(err error) *Error {
	a.mu.Lock()
	fail := a.fail
	a.mu.Unlock()

	if fail != nil {
		return fail
	}

	exit := ""

	select {
	case <-a.exitDone:
		exit = a.exitDesc
	default:
	}

	return &Error{Kind: KindDied, Agent: a.name, Exit: exit, Stderr: a.stderr.tail(stderrTailLines), Err: err}
}

// call sends a request and waits for its response, ctx's end, or the
// agent's exit. out may be nil.
func (a *Agent) call(ctx context.Context, method string, params, out any) error {
	ch, id, err := a.send(ctx, method, params)
	if err != nil {
		return err
	}

	select {
	case m := <-ch:
		return a.decode(method, m, out)
	case <-ctx.Done():
		a.forget(id)

		return &Error{Kind: KindCanceled, Agent: a.name, Err: ctx.Err()}
	case <-a.done:
		select {
		case m := <-ch: // answered just before exiting
			return a.decode(method, m, out)
		default:
			return a.diedError(nil)
		}
	}
}

func (a *Agent) send(ctx context.Context, method string, params any) (ch chan *message, id int64, err error) {
	b, err := json.Marshal(params)
	if err != nil {
		return nil, 0, fmt.Errorf("acp: encode %s: %w", method, err)
	}

	ch = make(chan *message, 1)

	a.mu.Lock()
	a.nextID++
	id = a.nextID
	a.pending[id] = ch
	a.lastUse = time.Now()
	a.mu.Unlock()

	if !a.Alive() {
		a.forget(id)

		return nil, 0, a.diedError(nil)
	}

	if err := a.write(ctx, &message{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: b}); err != nil {
		a.forget(id)

		return nil, 0, err
	}

	return ch, id, nil
}

func (a *Agent) forget(id int64) {
	a.mu.Lock()
	delete(a.pending, id)
	a.mu.Unlock()
}

// failPending wakes callers whose responses can no longer arrive.
func (a *Agent) failPending() {
	a.mu.Lock()
	defer a.mu.Unlock()

	for id := range a.pending {
		delete(a.pending, id)
	}
}

func (a *Agent) decode(method string, m *message, out any) error {
	if m.Error != nil {
		return a.rpcFailure(m.Error)
	}

	if out == nil {
		return nil
	}

	if err := json.Unmarshal(m.Result, out); err != nil {
		return &Error{Kind: KindMalformed, Agent: a.name, Message: "bad " + method + " result", Err: err}
	}

	return nil
}

// rpcFailure classifies an error response. Auth errors stop the process:
// its capabilities belong to the login state, and Kiro asks the client to
// reconnect after a login.
func (a *Agent) rpcFailure(e *rpcError) *Error {
	msg := cutMessage(e.Message)

	var data struct {
		Details string `json:"details"`
	}

	if json.Unmarshal(e.Data, &data) == nil && data.Details != "" && len(msg) < maxAgentMessage {
		msg = cutMessage(msg + ": " + data.Details)
	}

	if e.Code == codeAuthRequired {
		a.kill()

		return &Error{Kind: KindAuth, Agent: a.name, Code: e.Code, Message: msg}
	}

	return &Error{Kind: KindAgent, Agent: a.name, Code: e.Code, Message: msg}
}

// notify sends a notification.
func (a *Agent) notify(ctx context.Context, method string, params any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("acp: encode %s: %w", method, err)
	}

	return a.write(ctx, &message{JSONRPC: "2.0", Method: method, Params: b})
}
