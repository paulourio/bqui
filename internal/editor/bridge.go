package editor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqlang/catalog"
	"github.com/paulourio/bqlang/lsp"
)

// Envelope is one message between the page and Go.
//
//	page → Go: {"t":"lsp","m":<JSON-RPC message>} or {"t":"app","m":"run","p":{...}}
//	Go → page: the same shapes, delivered in batches to window.bqui.recv([...]).
type Envelope struct {
	T string          `json:"t"`
	M json.RawMessage `json:"m"`
	P json.RawMessage `json:"p,omitempty"`
}

// ServerState reports the lifecycle state of the in-process bqpls server.
type ServerState string

// Server lifecycle states.
const (
	ServerStarting ServerState = "starting"
	ServerRunning  ServerState = "running"
	ServerCrashed  ServerState = "crashed"
	ServerStopped  ServerState = "stopped"
)

// Options configures a Bridge.
type Options struct {
	// LSP configures the in-process bqls server.
	LSP lsp.ServerOptions
	// Eval delivers a JavaScript snippet to the page. It is only called from
	// functions passed to Schedule.
	Eval func(js string)
	// Schedule runs fn on the UI thread (objc.MainQueued on macOS) and
	// reports whether fn was queued. On false the bridge keeps the outbox
	// and schedules again with its next message.
	Schedule func(fn func()) bool
	// OnApp receives app-level messages from the page ("ready", "run", ...).
	// It is called on the caller of Receive (the UI thread).
	OnApp func(method string, params json.RawMessage)
	// OnCost receives bqpls/queryCost notifications (background goroutine).
	OnCost func(params json.RawMessage)
	// OnDiagnostics observes textDocument/publishDiagnostics (background goroutine).
	OnDiagnostics func(uri string, count int)
	// OnPartitionFilter observes BQP001 (missing required partition filter)
	// diagnostics per document (background goroutine). messages is empty when
	// none remain on uri.
	OnPartitionFilter func(uri string, messages []string)
	// OnState observes bqpls server lifecycle transitions (any goroutine).
	OnState func(state ServerState, detail string)
	// Stores, when set and LSP.Store is nil, gives the server the default
	// catalog store it shares with the other bridges using Stores.
	Stores *SharedStores
	Logger *slog.Logger
}

// Bridge relays LSP JSON-RPC between Monaco's built-in LSP client and an
// in-process bqls server, and carries app messages both ways.
type Bridge struct {
	opts Options
	log  *slog.Logger
	srv  *lsp.Server
	// releaseStore gives the shared catalog store back (Close; nil: none).
	releaseStore func()

	toServer   *io.PipeWriter
	fromServer *io.PipeReader
	serveDone  chan error

	// Frames for bqls are queued and written by one goroutine: pipe writes
	// block until bqls reads, and callers include the main thread (every
	// keystroke), which must never wait on the language server.
	sendMu    sync.Mutex
	sendQ     []outFrame
	sendBytes int
	sendWake  chan struct{}
	sendDone  chan struct{}

	nextID    atomic.Int64
	pendMu    sync.Mutex
	pending   map[string]chan rpcMessage
	statsWait map[int64]chan json.RawMessage // PageStats callers by id

	outMu     sync.Mutex
	outbox    []queued
	outBytes  int
	scheduled bool
	ready     bool
	closed    atomic.Bool

	stateMu     sync.Mutex
	state       ServerState
	stateDetail string

	stats relayCounter
	diags *diagStore
}

// outFrame is one framed message queued for bqls; body is the offset of
// the JSON body, and page marks messages that came from the page.
type outFrame struct {
	frame []byte
	body  int
	page  bool
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ErrClosed is returned after Close.
var ErrClosed = errors.New("editor: bridge closed")

// errQueueFull is returned when sendQ hits its frame or byte cap.
var errQueueFull = errors.New("editor: send queue full")

// maxQueueFrames and maxQueueBytes bound both sendQ (frames queued for
// bqpls) and outbox (envelopes queued for the page) so a stalled server
// or UI thread cannot grow either queue without limit.
const (
	maxQueueFrames = 4096
	maxQueueBytes  = 100 << 20
)

// errRPC wraps JSON-RPC error responses.
var errRPC = errors.New("editor: rpc error")

// RPCError is a JSON-RPC error response to one of the bridge's own
// requests. It wraps errRPC.
type RPCError struct {
	Method  string
	Code    int
	Message string
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("%v: %s: %d %s", errRPC, e.Method, e.Code, e.Message)
}

func (e *RPCError) Unwrap() error { return errRPC }

const ownIDPrefix = "bqui:"

// New starts the bqls server and returns a Bridge.
func New(opts Options) (*Bridge, error) {
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	if opts.LSP.Logger == nil {
		opts.LSP.Logger = log
	}

	opts.LSP.StoreOptions = append(slices.Clip(opts.LSP.StoreOptions), stores.option())

	var release func()

	if opts.Stores != nil && opts.LSP.Store == nil {
		st, rel, err := opts.Stores.acquire(opts.LSP.DefaultLSPOptions)
		if err != nil {
			return nil, err
		}

		opts.LSP.Store, release = st, rel
	}

	srv, err := lsp.NewServer(opts.LSP)
	if err != nil {
		if release != nil {
			release()
		}

		return nil, fmt.Errorf("editor: start bqls: %w", err)
	}

	sr, cw := io.Pipe() // server reads what we write
	cr, sw := io.Pipe() // we read what the server writes

	b := &Bridge{
		opts: opts, log: log, srv: srv, releaseStore: release,
		toServer: cw, fromServer: cr,
		serveDone: make(chan error, 1),
		pending:   make(map[string]chan rpcMessage),
		sendWake:  make(chan struct{}, 1),
		sendDone:  make(chan struct{}),
		state:     ServerStarting,
		diags:     newDiagStore(),
	}

	go b.writeLoop()

	go func() {
		var err error

		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("bqpls panic: %v", r)
				b.log.Error("bqpls panicked", "panic", r, "stack", string(debug.Stack()))
			}

			_ = sr.Close()
			_ = sw.Close()

			if !b.closed.Load() {
				detail := "Language server exited unexpectedly"
				if err != nil {
					detail = err.Error()
				}

				b.setState(ServerCrashed, detail)
			}

			b.serveDone <- err
		}()

		b.setState(ServerRunning, "Running (in-process)")
		err = srv.Serve(context.Background(), sr, sw)
	}()

	go b.readServer()

	return b, nil
}

// Health returns the current bqpls server lifecycle state and detail.
func (b *Bridge) Health() (ServerState, string) {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()

	return b.state, b.stateDetail
}

// Diagnostics returns a copy of the bounded diagnostics bqpls last published
// for uri. Safe to call from any goroutine.
func (b *Bridge) Diagnostics(uri string) DiagnosticList {
	if b == nil || b.diags == nil {
		return DiagnosticList{URI: uri}
	}

	return b.diags.list(uri)
}

func (b *Bridge) setState(state ServerState, detail string) {
	b.stateMu.Lock()
	if b.state == ServerStopped && state != ServerStopped {
		b.stateMu.Unlock()

		return
	}

	changed := b.state != state || b.stateDetail != detail
	b.state, b.stateDetail = state, detail
	b.stateMu.Unlock()

	if changed && b.opts.OnState != nil {
		b.opts.OnState(state, detail)
	}
}

// Close stops the server. It is safe to call more than once. It runs on
// the main thread, so it never waits for readServer: that goroutine may be
// waiting for the main thread itself (a dispatch at objc's queue bound).
// Closing fromServer first makes bqls's remaining writes fail at once, so
// waiting for Serve stays short.
func (b *Bridge) Close() error {
	if b.closed.Swap(true) {
		return nil
	}

	b.setState(ServerStopped, "Closed")

	_ = b.fromServer.Close()

	b.wake()

	var (
		err         error
		serveExited bool
	)

	select {
	case <-b.sendDone:
	case err = <-b.serveDone:
		serveExited = true
		_ = b.toServer.Close()
		<-b.sendDone
	}

	_ = b.toServer.Close()
	if !serveExited {
		err = <-b.serveDone
	}

	if cerr := b.srv.Close(); err == nil {
		err = cerr
	}

	if b.releaseStore != nil {
		b.releaseStore()
	}

	b.failPending()

	return err
}

// Receive handles one message posted by the page (a JSON Envelope).
func (b *Bridge) Receive(raw string) {
	t0 := time.Now()
	app := ""

	defer func() { b.stats.received(len(raw), app, time.Since(t0)) }()

	var env Envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		b.log.Warn("editor: bad message from page", slog.Any("error", err))

		return
	}

	switch env.T {
	case "lsp":
		if err := b.queueServer(env.M, true); err != nil {
			b.log.Warn("editor: forward to bqls", slog.Any("error", err))
		}
	case "app":
		var method string
		_ = json.Unmarshal(env.M, &method)
		app = method

		if method == "ready" {
			b.markReady()
		}

		if method == "stats" {
			b.pageStatsReply(env.P)

			return
		}

		if b.opts.OnApp != nil {
			b.opts.OnApp(method, env.P)
		}
	default:
		b.log.Warn("editor: unknown envelope type", slog.String("t", env.T))
	}
}

// SendApp queues an app message for the page.
func (b *Bridge) SendApp(method string, params any) error {
	env, err := appEnvelope(method, params)
	if err != nil {
		return err
	}

	return b.push(queued{env: env})
}

// SendAppYield is SendApp for a message after which no other page code
// may run in the same task: the page finishes handling it, with its
// microtasks, before it receives the next envelope. Use it for editor
// model swaps (setPath, setText with a path). Monaco's word highlighter
// keeps its pending occurrence request in a static field shared by every
// model, reads it again after an await, and throws "Unexpected error
// during occurrence request" when a second swap in the same task has
// cleared it.
func (b *Bridge) SendAppYield(method string, params any) error {
	env, err := appEnvelope(method, params)
	if err != nil {
		return err
	}

	return b.push(queued{env: env, yield: true})
}

// The page receives JavaScript through Eval, never an HTML script tag.
// Escaping HTML here could turn a valid 11 MiB query into a 66 MiB frame.
func encodePage(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}

	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}

func appEnvelope(method string, params any) (Envelope, error) {
	m, err := json.Marshal(method)
	if err != nil {
		return Envelope{}, err
	}

	p, err := encodePage(params)
	if err != nil {
		return Envelope{}, fmt.Errorf("editor: marshal %s params: %w", method, err)
	}

	return Envelope{T: "app", M: m, P: p}, nil
}

// Notify sends a JSON-RPC notification to bqls (e.g.
// workspace/didChangeConfiguration). Monaco never sees it.
func (b *Bridge) Notify(method string, params any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("editor: marshal %s: %w", method, err)
	}

	msg, err := json.Marshal(rpcMessage{JSONRPC: "2.0", Method: method, Params: p})
	if err != nil {
		return err
	}

	return b.writeServer(msg)
}

// Statements asks bqls for the statement boundaries of a document. uri must be
// the model URI as Monaco reports it (Monaco's LSP client lowercases URIs).
func (b *Bridge) Statements(ctx context.Context, uri string) ([]lsp.StatementInfo, error) {
	var res lsp.StatementsResult

	err := b.Call(ctx, "bqpls/statements", lsp.StatementsParams{TextDocument: lsp.TextDocumentIdentifier{URI: strings.ToLower(uri)}}, &res)

	return res.Statements, err
}

// RefreshTable makes bqpls refetch the cached metadata of one table, given
// as project.dataset.table, so hover, completion and diagnostics see a
// changed schema before the cache expires. bqpls answers without waiting
// for BigQuery; it fails when the reference is incomplete or its fetch
// queue is full.
func (b *Bridge) RefreshTable(ctx context.Context, ref string) (catalog.RefreshStats, error) {
	var st catalog.RefreshStats

	err := b.Call(ctx, "workspace/executeCommand", map[string]any{"command": lsp.CommandRefreshTable, "arguments": []any{ref}}, &st)

	return st, err
}

// RefreshCatalog marks every table bqpls has cached for a refetch on its
// next lookup.
func (b *Bridge) RefreshCatalog(ctx context.Context) (catalog.RefreshStats, error) {
	var st catalog.RefreshStats

	err := b.Call(ctx, "workspace/executeCommand", map[string]any{"command": lsp.CommandRefreshCatalog, "arguments": []any{}}, &st)

	return st, err
}

// Call sends a request to bqls on the bridge's own ID space and decodes the
// result into out. Monaco never sees these exchanges.
func (b *Bridge) Call(ctx context.Context, method string, params, out any) error {
	if b.closed.Load() {
		return ErrClosed
	}

	id := strconv.Quote(ownIDPrefix + strconv.FormatInt(b.nextID.Add(1), 10))
	ch := make(chan rpcMessage, 1)

	b.pendMu.Lock()
	b.pending[id] = ch
	b.pendMu.Unlock()

	defer func() {
		b.pendMu.Lock()
		delete(b.pending, id)
		b.pendMu.Unlock()
	}()

	p, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("editor: marshal %s: %w", method, err)
	}

	msg, err := json.Marshal(rpcMessage{JSONRPC: "2.0", ID: json.RawMessage(id), Method: method, Params: p})
	if err != nil {
		return err
	}

	if err := b.writeServer(msg); err != nil {
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return ErrClosed
		}

		if resp.Error != nil {
			return &RPCError{Method: method, Code: resp.Error.Code, Message: resp.Error.Message}
		}

		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}

		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stats returns what the bridge relayed since it started.
func (b *Bridge) Stats() RelayStats { return b.stats.snapshot() }

// ResetStatsMax clears the maxima in Stats (largest script, longest
// Receive and flush), so a caller can measure them over an interval.
func (b *Bridge) ResetStatsMax() {
	b.stats.mu.Lock()
	b.stats.s.MaxEval, b.stats.s.ReceiveMax, b.stats.s.FlushMax = 0, 0, 0
	b.stats.mu.Unlock()
}

// writeServer queues one framed message for bqls and returns at once;
// frames are written in order by writeLoop.
func (b *Bridge) writeServer(body []byte) error { return b.queueServer(body, false) }

func (b *Bridge) queueServer(body []byte, page bool) error {
	if b.closed.Load() {
		return ErrClosed
	}

	frame := make([]byte, 0, len(body)+32)
	frame = fmt.Appendf(frame, "Content-Length: %d\r\n\r\n", len(body))
	off := len(frame)
	frame = append(frame, body...)

	b.sendMu.Lock()
	if len(b.sendQ) >= maxQueueFrames || b.sendBytes+len(frame) > maxQueueBytes {
		frames, bytesQueued := len(b.sendQ), b.sendBytes
		b.sendMu.Unlock()
		b.log.Warn("editor: send queue full; dropping frame",
			slog.Int("frames", frames), slog.Int("bytes", bytesQueued),
			slog.Int("frameBytes", len(frame)), slog.Int("maxFrames", maxQueueFrames), slog.Int("maxBytes", maxQueueBytes))

		return errQueueFull
	}

	b.sendQ = append(b.sendQ, outFrame{frame: frame, body: off, page: page})
	b.sendBytes += len(frame)
	b.sendMu.Unlock()
	b.wake()

	return nil
}

// restoreDiagnostics gives a code action request from the page the full
// diagnostics bqpls published (see diagStore). It runs on writeLoop, off
// the main thread.
func (b *Bridge) restoreDiagnostics(f outFrame) outFrame {
	body := f.frame[f.body:]

	out := b.diags.restore(body)
	if len(out) == len(body) && bytes.Equal(out, body) {
		return f
	}

	frame := fmt.Appendf(make([]byte, 0, len(out)+32), "Content-Length: %d\r\n\r\n", len(out))

	return outFrame{frame: append(frame, out...), body: len(frame), page: true}
}

func (b *Bridge) wake() {
	select {
	case b.sendWake <- struct{}{}:
	default:
	}
}

// writeLoop writes queued frames to bqls until the bridge closes.
func (b *Bridge) writeLoop() {
	defer close(b.sendDone)

	for range b.sendWake {
		for {
			b.sendMu.Lock()
			q := b.sendQ
			b.sendQ = nil
			b.sendBytes = 0
			b.sendMu.Unlock()

			if len(q) == 0 {
				break
			}

			for _, f := range q {
				if f.page {
					f = b.restoreDiagnostics(f)
					// Counted here, off the main thread, and before bqls
					// can reply, so replies find their request method.
					b.stats.pageFrame(f.frame[f.body:])
				}

				if _, err := b.toServer.Write(f.frame); err != nil {
					b.log.Warn("editor: write to bqls", slog.Any("error", err))

					return
				}
			}
		}

		if b.closed.Load() {
			return
		}
	}
}

// readServer routes every frame bqls writes.
func (b *Bridge) readServer() {
	br := bufio.NewReader(b.fromServer)

	for {
		body, err := readFrame(br)

		if big, ok := errors.AsType[*frameTooLargeError](err); ok {
			if err = b.skipFrame(br, big); err == nil {
				continue
			}
		}

		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				b.log.Warn("editor: read bqls", slog.Any("error", err))
			}

			b.failPending()

			return
		}

		// After Close, drop what the reader still holds: routing it could
		// dispatch to the main thread for a closed editor.
		if !b.closed.Load() {
			b.route(body)
		}
	}
}

func (b *Bridge) route(body []byte) {
	var msg rpcMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		b.log.Warn("editor: bad frame from bqls", slog.Any("error", err))

		return
	}

	if msg.Method == "" && strings.HasPrefix(string(msg.ID), `"`+ownIDPrefix) {
		b.stats.serverFrame(len(body), "", msg.ID, true)

		b.reply(msg)

		return
	}

	switch msg.Method {
	case "bqpls/queryCost":
		if b.opts.OnCost != nil {
			b.opts.OnCost(msg.Params)
		}

		b.stats.serverFrame(len(body), msg.Method, msg.ID, true)

		return // Monaco has no use for it
	case "bqpls/catalogSearch":
		b.stats.serverFrame(len(body), msg.Method, msg.ID, true)
		b.catalogSearch(msg.Params)

		return // Monaco has no use for it
	case "textDocument/publishDiagnostics":
		var p struct {
			URI         string            `json:"uri"`
			Version     *int64            `json:"version"`
			Diagnostics []json.RawMessage `json:"diagnostics"`
		}

		if json.Unmarshal(msg.Params, &p) == nil {
			if p.Version != nil {
				b.stats.diagnostics(*p.Version)
			}

			b.diags.publish(p.URI, p.Diagnostics)

			if b.opts.OnPartitionFilter != nil {
				b.opts.OnPartitionFilter(p.URI, extractPartitionFilterDiagnostics(p.Diagnostics))
			}

			if b.opts.OnDiagnostics != nil {
				b.opts.OnDiagnostics(p.URI, len(p.Diagnostics))
			}
		}
	}

	b.stats.serverFrame(len(body), msg.Method, msg.ID, false)
	b.enqueue(Envelope{T: "lsp", M: body})
}

// reply hands msg to the Call waiting for its ID. Lookup, delete and send
// all happen under pendMu: failPending closes channels under the same lock,
// so a closed channel is never reachable here, and a duplicate or late
// reply finds no entry and is ignored.
func (b *Bridge) reply(msg rpcMessage) {
	b.pendMu.Lock()
	defer b.pendMu.Unlock()

	ch := b.pending[string(msg.ID)]
	if ch == nil {
		return
	}

	delete(b.pending, string(msg.ID))

	select { // never blocks: one reply per entry, cap 1
	case ch <- msg:
	default:
	}
}

func (b *Bridge) failPending() {
	b.pendMu.Lock()
	defer b.pendMu.Unlock()

	for id, ch := range b.pending {
		close(ch)
		delete(b.pending, id)
	}

	for id, ch := range b.statsWait {
		close(ch)
		delete(b.statsWait, id)
	}
}

// queued is an outbox entry. yield ends the delivery chunk after env, so
// the page handles env in its own task.
type queued struct {
	env   Envelope
	yield bool
}

func envBytes(e Envelope) int { return len(e.T) + len(e.M) + len(e.P) }

// enqueue adds env to the outbox and schedules one flush per burst.
func (b *Bridge) enqueue(env Envelope) { _ = b.push(queued{env: env}) }

// push adds q to the outbox and schedules one flush per burst. The outbox
// is bounded to maxQueueFrames frames and maxQueueBytes bytes, dropping
// the oldest queued envelopes when full so a stalled page cannot grow
// memory without limit.
func (b *Bridge) push(q queued) error {
	sz := envBytes(q.env)
	if sz > maxQueueBytes {
		b.log.Warn("editor: outbox envelope exceeds byte cap; dropping",
			slog.Int("bytes", sz), slog.Int("limit", maxQueueBytes))

		return fmt.Errorf("editor: message exceeds %d MiB outbox limit", maxQueueBytes>>20)
	}

	b.outMu.Lock()
	b.outbox = append(b.outbox, q)
	b.outBytes += sz

	dropped, rejected := b.trimOutbox()
	schedule := b.ready && !b.scheduled
	b.scheduled = b.scheduled || schedule
	b.outMu.Unlock()

	if dropped > 0 {
		b.log.Warn("editor: outbox full; dropped oldest envelopes",
			slog.Int("dropped", dropped), slog.Int("maxFrames", maxQueueFrames), slog.Int("maxBytes", maxQueueBytes))
	}

	if schedule {
		b.schedule()
	}
	if rejected {
		return errQueueFull
	}

	return nil
}

// trimOutbox keeps the latest document and any document-state mutations queued
// after it even when later traffic fills the queue. Dropping them would leave
// the previous file visible, unlocked, or on its old URI after a switch.
// Caller holds outMu. Report whether even the incoming frame was dropped.
func (b *Bridge) trimOutbox() (int, bool) {
	if len(b.outbox) <= maxQueueFrames && b.outBytes <= maxQueueBytes {
		return 0, false
	}

	keep := b.latestSetTextIndex()
	dropped, rejected := b.compactOutbox(func(i int, q queued) bool {
		return i == keep || (i > keep && isProtectedPostSetText(q.env))
	})

	if len(b.outbox) > maxQueueFrames || b.outBytes > maxQueueBytes {
		keep = b.latestSetTextIndex()
		lastLock := b.latestMethodAfter(keep, `"setLock"`)
		lastPath := b.latestMethodAfter(keep, `"setPath"`)
		d2, r2 := b.compactOutbox(func(i int, q queued) bool {
			return i == keep || i == lastLock || i == lastPath || (i > keep && isEssentialFlushControl(q.env))
		})
		dropped += d2
		rejected = rejected || r2
	}

	if len(b.outbox) > maxQueueFrames || b.outBytes > maxQueueBytes {
		keep = b.latestSetTextIndex()
		d3, r3 := b.compactOutbox(func(i int, _ queued) bool {
			return i == keep
		})
		dropped += d3
		rejected = rejected || r3
	}

	return dropped, rejected
}

func (b *Bridge) latestSetTextIndex() int {
	return b.latestMethodAfter(-1, `"setText"`)
}

func (b *Bridge) latestMethodAfter(after int, quotedMethod string) int {
	for i := len(b.outbox) - 1; i > after; i-- {
		e := b.outbox[i].env
		if e.T == "app" && string(e.M) == quotedMethod {
			return i
		}
	}

	return -1
}

func isProtectedPostSetText(e Envelope) bool {
	if e.T != "app" {
		return false
	}

	switch string(e.M) {
	case `"setLock"`, `"setPath"`, `"flush"`, `"trimTrailingWhitespace"`, `"setOptions"`, `"resendText"`:
		return true
	default:
		return false
	}
}

func isEssentialFlushControl(e Envelope) bool {
	if e.T != "app" {
		return false
	}

	switch string(e.M) {
	case `"flush"`, `"trimTrailingWhitespace"`:
		return true
	default:
		return false
	}
}

func (b *Bridge) compactOutbox(protect func(i int, q queued) bool) (dropped int, droppedLast bool) {
	last := len(b.outbox) - 1
	for i, q := range b.outbox {
		over := len(b.outbox)-dropped > maxQueueFrames || b.outBytes > maxQueueBytes
		if over && !protect(i, q) {
			b.outBytes -= envBytes(q.env)
			dropped++
			if i == last {
				droppedLast = true
			}

			continue
		}

		b.outbox[i-dropped] = q
	}

	n := len(b.outbox) - dropped
	clear(b.outbox[n:])
	b.outbox = b.outbox[:n]

	return dropped, droppedLast
}

func (b *Bridge) markReady() {
	b.outMu.Lock()
	b.ready = true
	schedule := len(b.outbox) > 0 && !b.scheduled
	b.scheduled = b.scheduled || schedule
	b.outMu.Unlock()

	if schedule {
		b.schedule()
	}
}

// schedule queues a flush on the UI thread. When the UI thread refuses it,
// the scheduled latch is cleared so the next message schedules again
// instead of leaving the outbox stranded.
func (b *Bridge) schedule() {
	if b.opts.Schedule(b.flush) {
		return
	}

	b.outMu.Lock()
	b.scheduled = false
	b.outMu.Unlock()

	b.log.Warn("editor: UI thread refused the outbox flush; retrying with the next message")
}

// flush runs on the UI thread and delivers the outbox in one
// evaluateJavaScript call per chunk (see chunks). WebCore runs a microtask
// checkpoint at the end of each outermost script evaluation, so each call
// ends with one: the microtasks a yield envelope's handling queued (Monaco
// resumes its word highlighter in one) run before the next chunk starts.
// TestSwapsInOneTurnLogNoConsoleError (internal/ui) guards this on WebKit.
// A flush makes at most 1 + (yield envelopes) calls, so the outbox
// bounds it. A chunk that fails to marshal is dropped alone.
func (b *Bridge) flush() {
	b.outMu.Lock()
	batch := b.outbox
	b.outbox = nil
	b.outBytes = 0
	b.scheduled = false
	b.outMu.Unlock()

	// A flush queued before Close must not reach the page: its web view
	// may already be gone.
	if len(batch) == 0 || b.closed.Load() {
		return
	}

	for _, chunk := range chunks(batch) {
		t0 := time.Now()

		data, err := encodePage(chunk)
		if err != nil {
			b.log.Warn("editor: marshal batch", slog.Any("error", err))

			continue
		}

		js := "window.bqui&&window.bqui.recv(" + string(data) + ");"
		b.opts.Eval(js)
		b.stats.flushed(len(chunk), len(js), time.Since(t0))
	}
}

// chunks splits batch into the envelope lists flush delivers, in order:
// a yield entry ends its chunk, and the rest forms the last one.
func chunks(batch []queued) [][]Envelope {
	var out [][]Envelope

	var cur []Envelope

	for _, q := range batch {
		cur = append(cur, q.env)

		if q.yield {
			out = append(out, cur)
			cur = nil
		}
	}

	if len(cur) > 0 {
		out = append(out, cur)
	}

	return out
}

// maxFrame bounds one frame from bqls. A longer frame is skipped without
// being held in memory, and the message it carries fails (skipFrame).
const maxFrame = 64 << 20

// maxSkip bounds a frame the reader will skip. A longer Content-Length
// can only come from a corrupt stream, so it stops the read loop.
const maxSkip = 1 << 30

// frameHead is how much of a skipped frame is kept to find its id.
const frameHead = 4 << 10

// codeRequestFailed is LSP's RequestFailed error code.
const codeRequestFailed = -32803

var errFrame = errors.New("editor: bad LSP frame")

// frameTooLargeError reports a frame longer than maxFrame. readFrame has
// read only its first bytes (head); skipFrame consumes the rest.
type frameTooLargeError struct {
	length int
	head   []byte
}

func (e *frameTooLargeError) Error() string {
	return fmt.Sprintf("editor: bqls message of %d bytes exceeds the %d MiB frame limit", e.length, maxFrame>>20)
}

// skipFrame logs an oversized frame, consumes the rest of its body and
// fails the one message it carried: a reply is replaced by an error for
// the request it answers, and a request from bqls gets an error reply.
// It returns an error only when the stream ends inside the body.
func (b *Bridge) skipFrame(br *bufio.Reader, big *frameTooLargeError) error {
	id, request := frameID(big.head)

	b.log.Warn("editor: skipping oversized bqls frame",
		slog.Int("bytes", big.length), slog.Int("limit", maxFrame),
		slog.String("id", string(id)), slog.Bool("request", request))

	if _, err := br.Discard(big.length - len(big.head)); err != nil {
		return bodyErr(err)
	}

	if id == nil {
		return nil // a notification: nothing waits for it
	}

	// id came from a JSON decoder, so this cannot fail.
	resp, _ := json.Marshal(rpcMessage{
		JSONRPC: "2.0", ID: id,
		Error: &rpcError{Code: codeRequestFailed, Message: big.Error()},
	})

	if request {
		_ = b.writeServer(resp) // only fails once the bridge is closed
	} else {
		b.route(resp)
	}

	return nil
}

// frameID finds the id of the JSON-RPC message that head starts, and
// whether it is a request (it has a method). bqls writes the id right
// after "jsonrpc", before the method, result or error.
func frameID(head []byte) (id json.RawMessage, request bool) {
	dec := json.NewDecoder(bytes.NewReader(head))

	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}

	for dec.More() {
		t, err := dec.Token()

		key, ok := t.(string)
		if err != nil || !ok {
			break
		}

		var v json.RawMessage
		if dec.Decode(&v) != nil {
			break // a value cut at the end of head
		}

		switch key {
		case "id":
			id = v
		case "method":
			request = true
		}
	}

	return id, request
}

// bodyErr reports the stream ending inside a frame body as
// io.ErrUnexpectedEOF, so readServer logs it instead of taking it for a
// clean shutdown.
func bodyErr(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}

	return err
}

// readFrame reads one Content-Length frame. For a frame longer than
// maxFrame it reads only the first frameHead bytes and returns
// *frameTooLargeError; the caller must skip the rest (skipFrame).
func readFrame(br *bufio.Reader) ([]byte, error) {
	length := -1

	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}

		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}

		if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%w: content length %q", errFrame, v)
			}

			length = n
		}
	}

	if length < 0 {
		return nil, fmt.Errorf("%w: missing Content-Length", errFrame)
	}

	if length > maxSkip {
		return nil, fmt.Errorf("%w: content length %d exceeds the %d GiB skip limit", errFrame, length, maxSkip>>30)
	}

	if length > maxFrame {
		head := make([]byte, frameHead)
		if _, err := io.ReadFull(br, head); err != nil {
			return nil, bodyErr(err)
		}

		return nil, &frameTooLargeError{length: length, head: head}
	}

	body := make([]byte, length)
	if _, err := io.ReadFull(br, body); err != nil {
		return nil, bodyErr(err)
	}

	return body, nil
}

// catalogSearch has the page ask again for the table completion bqls
// answered incomplete, once a live catalog search for it finished with hits
// (a bqpls/catalogSearch notification; see catalogSearchDone).
func (b *Bridge) catalogSearch(params json.RawMessage) {
	uri, ok := catalogSearchDone(params)
	if !ok {
		return
	}

	if err := b.SendApp("catalogSearchDone", map[string]string{"uri": uri}); err != nil {
		b.log.Warn("editor: catalog search done", slog.Any("error", err))
	}
}

// catalogSearchDone reads a bqpls/catalogSearch notification and reports
// the document whose live table search finished with hits: its "done"
// phase with matches. Any other phase, no hits or a malformed payload
// report false.
func catalogSearchDone(params json.RawMessage) (string, bool) {
	var p struct {
		URI     string `json:"uri"`
		Phase   string `json:"phase"`
		Matches int    `json:"matches"`
	}

	if json.Unmarshal(params, &p) != nil || p.Phase != "done" || p.Matches <= 0 {
		return "", false
	}

	return p.URI, true
}
