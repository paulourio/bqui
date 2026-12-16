package editor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"
)

const (
	testURI     = "file:///bqui/tab-1.sql"
	waitTimeout = 10 * time.Second
)

// fakePage plays the role of the WKWebView page.
type fakePage struct {
	mu    sync.Mutex
	evals int
	recv  []Envelope
	// batches holds each evaluateJavaScript call's envelopes.
	batches [][]Envelope
	notify  chan struct{}
	// onEnvelope, when set, sees each delivered envelope (on the run loop).
	onEnvelope func(Envelope)
}

func newFakePage() *fakePage { return &fakePage{notify: make(chan struct{}, 1024)} }

func (p *fakePage) eval(js string) {
	const prefix, suffix = "window.bqui&&window.bqui.recv(", ");"

	if !strings.HasPrefix(js, prefix) || !strings.HasSuffix(js, suffix) {
		panic("unexpected JS: " + js)
	}

	var batch []Envelope
	if err := json.Unmarshal([]byte(js[len(prefix):len(js)-len(suffix)]), &batch); err != nil {
		panic(err)
	}

	p.mu.Lock()
	p.evals++
	p.recv = append(p.recv, batch...)
	p.batches = append(p.batches, batch)
	hook := p.onEnvelope
	p.mu.Unlock()

	for _, e := range batch {
		if hook != nil {
			hook(e)
		}
	}

	p.notify <- struct{}{}
}

// waitLSP waits for a JSON-RPC message from bqls matching pred.
func (p *fakePage) waitLSP(t *testing.T, pred func(rpcMessage) bool) rpcMessage {
	t.Helper()

	deadline := time.After(waitTimeout)

	for {
		p.mu.Lock()
		for _, e := range p.recv {
			if e.T != "lsp" {
				continue
			}

			var m rpcMessage
			if json.Unmarshal(e.M, &m) == nil && pred(m) {
				p.mu.Unlock()

				return m
			}
		}
		p.mu.Unlock()

		select {
		case <-p.notify:
		case <-deadline:
			t.Fatal("timed out waiting for message from bqls")
		}
	}
}

func lspMsg(t *testing.T, v any) string {
	t.Helper()

	m, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	env, _ := json.Marshal(Envelope{T: "lsp", M: m})

	return string(env)
}

func appMsg(method string, params any) string {
	m, _ := json.Marshal(method)
	p, _ := json.Marshal(params)
	env, _ := json.Marshal(Envelope{T: "app", M: m, P: p})

	return string(env)
}

// runLoop mimics objc.Main: scheduled work runs on later "run-loop turns"
// on a single goroutine, never inline with the producer.
type runLoop struct {
	mu  sync.Mutex
	fns []func()
}

const turn = 5 * time.Millisecond

func newRunLoop(t *testing.T) *runLoop {
	t.Helper()

	l := &runLoop{}
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })

	go func() {
		tick := time.NewTicker(turn)
		defer tick.Stop()

		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}

			l.mu.Lock()
			fns := l.fns
			l.fns = nil
			l.mu.Unlock()

			for _, fn := range fns {
				fn()
			}
		}
	}()

	return l
}

func (l *runLoop) schedule(fn func()) bool {
	l.mu.Lock()
	l.fns = append(l.fns, fn)
	l.mu.Unlock()

	return true
}

type harness struct {
	b     *Bridge
	page  *fakePage
	loop  *runLoop
	mu    sync.Mutex
	apps  []string
	diags map[string]int
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	return newHarnessWithStores(t, nil)
}

// newHarnessWithStores is newHarness with the bridge drawing its catalog
// store from stores (nil: the bridge makes its own).
func newHarnessWithStores(t *testing.T, stores *SharedStores) *harness {
	t.Helper()

	opts := bqconfig.DefaultLSPOptions()
	opts.DefaultProject = "p"
	opts.BigQueryAPIEnabled = false
	opts.CacheDir = t.TempDir()

	h := &harness{page: newFakePage(), loop: newRunLoop(t), diags: make(map[string]int)}

	b, err := New(Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: opts},
		Stores:   stores,
		Eval:     h.page.eval,
		Schedule: h.loop.schedule,
		OnApp: func(method string, _ json.RawMessage) {
			h.mu.Lock()
			h.apps = append(h.apps, method)
			h.mu.Unlock()
		},
		OnDiagnostics: func(uri string, n int) {
			h.mu.Lock()
			h.diags[uri] = n
			h.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = b.Close() })
	h.b = b

	return h
}

// initialize performs the handshake Monaco's LSP client does.
func (h *harness) initialize(t *testing.T) rpcMessage {
	t.Helper()

	return h.initializeWith(t, map[string]any{})
}

// initializeWith performs the handshake with the given client capabilities.
func (h *harness) initializeWith(t *testing.T, caps map[string]any) rpcMessage {
	t.Helper()

	h.b.Receive(lspMsg(t, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"processId": nil, "rootUri": nil, "capabilities": caps},
	}))

	// Responses are held back until the page says it is ready.
	time.Sleep(50 * time.Millisecond)

	h.page.mu.Lock()
	early := len(h.page.recv)
	h.page.mu.Unlock()

	if early != 0 {
		t.Fatalf("%d messages delivered before ready", early)
	}

	h.b.Receive(appMsg("ready", map[string]string{"monaco": "test"}))

	init := h.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == "1" })
	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}}))

	return init
}

func (h *harness) open(t *testing.T, text string) {
	t.Helper()

	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": testURI, "languageId": "sql", "version": 1, "text": text},
	}}))
}

func TestBridgeHandshakeAndCapabilities(t *testing.T) {
	h := newHarness(t)
	init := h.initialize(t)

	var res struct {
		Capabilities struct {
			Experimental struct {
				Statements bool `json:"bqplsStatements"`
			} `json:"experimental"`
			SemanticTokens json.RawMessage `json:"semanticTokensProvider"`
			Completion     json.RawMessage `json:"completionProvider"`
		} `json:"capabilities"`
	}

	if err := json.Unmarshal(init.Result, &res); err != nil {
		t.Fatal(err)
	}

	if !res.Capabilities.Experimental.Statements || len(res.Capabilities.SemanticTokens) == 0 || len(res.Capabilities.Completion) == 0 {
		t.Fatalf("capabilities = %s", init.Result)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if len(h.apps) != 1 || h.apps[0] != "ready" {
		t.Errorf("app messages = %v", h.apps)
	}
}

func TestBridgeDiagnosticsCompletionAndStatements(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)

	h.open(t, "SELECT 1 AS a;\nSELEC broken;\nCREATE TABLE d.t (x INT64)")

	diag := h.page.waitLSP(t, func(m rpcMessage) bool { return m.Method == "textDocument/publishDiagnostics" })
	if !strings.Contains(string(diag.Params), testURI) {
		t.Errorf("diagnostics for wrong uri: %s", diag.Params)
	}

	h.mu.Lock()
	n := h.diags[testURI]
	h.mu.Unlock()

	if n == 0 {
		t.Error("OnDiagnostics did not observe the syntax error")
	}

	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "textDocument/completion", "params": map[string]any{
		"textDocument": map[string]any{"uri": testURI}, "position": map[string]any{"line": 0, "character": 7},
	}}))

	comp := h.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == "2" })
	if comp.Error != nil || len(comp.Result) < 10 {
		t.Errorf("completion = %+v / %s", comp.Error, comp.Result)
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	sts, err := h.b.Statements(ctx, "FILE:///bqui/TAB-1.sql") // Monaco lowercases; so do we
	if err != nil {
		t.Fatal(err)
	}

	var kinds []string
	for _, s := range sts {
		kinds = append(kinds, string(s.Kind))
	}

	if len(sts) != 3 || kinds[0] != "QUERY" || kinds[2] != "DDL" {
		t.Fatalf("statements = %v", kinds)
	}

	// The bridge's own exchange must never reach the page.
	h.page.mu.Lock()
	defer h.page.mu.Unlock()

	for _, e := range h.page.recv {
		if strings.Contains(string(e.M), ownIDPrefix) {
			t.Fatalf("private response leaked to page: %s", e.M)
		}
	}
}

func TestBridgeBatchesBursts(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)

	h.page.mu.Lock()
	before := h.page.evals
	h.page.mu.Unlock()

	for range 20 {
		if err := h.b.SendApp("setText", map[string]string{"text": "x"}); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.After(waitTimeout)

	for {
		h.page.mu.Lock()
		got := 0

		for _, e := range h.page.recv {
			if e.T == "app" {
				got++
			}
		}

		evals := h.page.evals - before
		h.page.mu.Unlock()

		if got == 20 {
			if evals > 3 {
				t.Errorf("20 messages took %d evaluateJavaScript calls", evals)
			}

			return
		}

		select {
		case <-h.page.notify:
		case <-deadline:
			t.Fatalf("got %d of 20 app messages", got)
		}
	}
}

func TestChunks(t *testing.T) {
	env := func(m string) Envelope { return Envelope{T: "app", M: json.RawMessage(`"` + m + `"`)} }
	q := func(m string) queued { return queued{env: env(m)} }
	y := func(m string) queued { return queued{env: env(m), yield: true} }
	names := func(cs [][]Envelope) [][]string {
		out := [][]string{}
		for _, c := range cs {
			var n []string
			for _, e := range c {
				n = append(n, strings.Trim(string(e.M), `"`))
			}

			out = append(out, n)
		}

		return out
	}

	for _, tc := range []struct {
		name  string
		batch []queued
		want  string
	}{
		{"empty", nil, "[]"},
		{"no yield", []queued{q("a"), q("b"), q("c")}, "[[a b c]]"},
		{"trailing yield", []queued{q("a"), y("Y")}, "[[a Y]]"},
		{"mixed", []queued{q("a"), y("Y1"), q("b"), q("c"), y("Y2"), y("Y3"), q("d")}, "[[a Y1] [b c Y2] [Y3] [d]]"},
	} {
		if got := fmt.Sprint(names(chunks(tc.batch))); got != tc.want {
			t.Errorf("%s: chunks = %s, want %s", tc.name, got, tc.want)
		}
	}
}

// TestBridgeYieldEndsEval checks that a yield message ends its
// evaluateJavaScript call when one flush takes the whole burst, and that
// the same burst without yields stays one call.
func TestBridgeYieldEndsEval(t *testing.T) {
	for _, tc := range []struct {
		name  string
		yield bool
		want  string
	}{
		{"yield", true, "[[a swap1] [b swap2]]"},
		{"control", false, "[[a swap1 b swap2]]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.initialize(t)

			h.page.mu.Lock()
			before := len(h.page.batches)
			h.page.mu.Unlock()

			swap := h.b.SendApp
			if tc.yield {
				swap = h.b.SendAppYield
			}

			// One run-loop turn queues all four, so one flush takes them.
			h.loop.schedule(func() {
				for _, send := range []func() error{
					func() error { return h.b.SendApp("a", nil) },
					func() error { return swap("swap1", nil) },
					func() error { return h.b.SendApp("b", nil) },
					func() error { return swap("swap2", nil) },
				} {
					if err := send(); err != nil {
						t.Error(err)
					}
				}
			})

			deadline := time.After(waitTimeout)

			for {
				h.page.mu.Lock()
				var apps [][]string

				n := 0

				for _, batch := range h.page.batches[before:] {
					var m []string

					for _, e := range batch {
						if e.T == "app" {
							var name string
							_ = json.Unmarshal(e.M, &name)
							m = append(m, name)
						}
					}

					if len(m) > 0 {
						apps = append(apps, m)
						n += len(m)
					}
				}
				h.page.mu.Unlock()

				if n == 4 {
					if got := fmt.Sprint(apps); got != tc.want {
						t.Errorf("evaluateJavaScript calls = %s, want %s", got, tc.want)
					}

					return
				}

				select {
				case <-h.page.notify:
				case <-deadline:
					t.Fatalf("got %d of 4 app messages", n)
				}
			}
		})
	}
}

func TestBridgeClose(t *testing.T) {
	h := newHarness(t)

	if err := h.b.Close(); err != nil {
		t.Fatal(err)
	}

	if err := h.b.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	if _, err := h.b.Statements(context.Background(), testURI); !errors.Is(err, ErrClosed) {
		t.Fatalf("Statements after Close: %v", err)
	}

	h.b.Receive("not json") // must not panic
}

func TestOpenAssets(t *testing.T) {
	a, err := Open("/")
	if err != nil || !strings.Contains(string(a.Body), "bqui-editor.js") || !strings.HasPrefix(a.ContentType, "text/html") {
		t.Fatalf("index: %v %q", err, a.ContentType)
	}

	if _, terr := Open("/../../etc/passwd"); !errors.Is(terr, ErrNotFound) {
		t.Errorf("traversal: %v", terr)
	}

	if MonacoVersion() == "" || FontVersion() == "" {
		t.Fatal("vendored assets missing under internal/editor/web (see make update-assets)")
	}

	for _, name := range []string{"/monaco/LICENSE", "/fonts/LICENSE"} {
		if lic, lerr := Open(name); lerr != nil || len(lic.Body) < 500 {
			t.Errorf("license %s missing: %v", name, lerr)
		}
	}

	// index.html names both faces; Fira Code has no italic.
	for _, name := range []string{"/fonts/FiraCode-Regular.woff2", "/fonts/FiraCode-Bold.woff2"} {
		font, ferr := Open(name)
		if ferr != nil || font.ContentType != "font/woff2" || len(font.Body) < 50<<10 || string(font.Body[:4]) != "wOF2" {
			t.Fatalf("font %s: %v %q %d", name, ferr, font.ContentType, len(font.Body))
		}
	}

	loader, err := Open("/monaco/vs/loader.js")
	if err != nil || len(loader.Body) < 1000 || !strings.HasPrefix(loader.ContentType, "text/javascript") {
		t.Fatalf("loader: %v %d %q", err, len(loader.Body), loader.ContentType)
	}
}

// TestBridgeQueueBounds verifies P3-02: sendQ rejects frames once
// maxQueueFrames or maxQueueBytes is reached, and outbox drops oldest
// envelopes to remain within both caps.
func TestBridgeQueueBounds(t *testing.T) {
	b := &Bridge{
		log:      slogDiscard(),
		sendWake: make(chan struct{}, 1),
		opts:     Options{Schedule: func(func()) bool { return true }},
	}

	// sendQ frame cap: maxQueueFrames fits, next fails with errQueueFull.
	body := []byte(`{"jsonrpc":"2.0","method":"noop"}`)
	for i := range maxQueueFrames {
		if err := b.queueServer(body, false); err != nil {
			t.Fatalf("queueServer %d: %v", i, err)
		}
	}

	if err := b.queueServer(body, false); !errors.Is(err, errQueueFull) {
		t.Fatalf("over frame cap: err = %v, want errQueueFull", err)
	}

	// sendQ byte cap: a single frame larger than maxQueueBytes is rejected.
	b.sendQ, b.sendBytes = nil, 0

	if err := b.queueServer(make([]byte, maxQueueBytes+1), false); !errors.Is(err, errQueueFull) {
		t.Fatalf("over byte cap: err = %v, want errQueueFull", err)
	}

	// outbox frame cap: pushing maxQueueFrames+10 keeps the newest maxQueueFrames.
	for i := range maxQueueFrames + 10 {
		m, _ := json.Marshal(fmt.Sprintf("m-%d", i))
		b.enqueue(Envelope{T: "app", M: m})
	}

	if len(b.outbox) != maxQueueFrames {
		t.Fatalf("outbox len = %d, want %d", len(b.outbox), maxQueueFrames)
	}

	if got := string(b.outbox[0].env.M); got != `"m-10"` {
		t.Fatalf("outbox oldest = %s, want \"m-10\"", got)
	}

	// outbox byte cap: envelopes stay <= maxQueueBytes and oversized single envelope is dropped.
	b.outbox, b.outBytes = nil, 0

	b.enqueue(Envelope{T: "app", M: make(json.RawMessage, maxQueueBytes+1)})
	if len(b.outbox) != 0 || b.outBytes != 0 {
		t.Fatalf("oversized envelope queued: len=%d bytes=%d", len(b.outbox), b.outBytes)
	}

	big := make(json.RawMessage, maxQueueBytes/2)
	b.enqueue(Envelope{T: "app", M: big})
	b.enqueue(Envelope{T: "app", M: big})

	if len(b.outbox) != 1 || b.outBytes > maxQueueBytes {
		t.Fatalf("outbox byte bound violated: len=%d bytes=%d", len(b.outbox), b.outBytes)
	}
}

// TestBridgePageStatsUnblocksOnClose verifies P3-12: closing the bridge
// (or failing pending requests when bqpls stops) closes b.statsWait so
// in-flight PageStats callers return ErrClosed promptly instead of waiting
// for context timeout.
func TestBridgePageStatsUnblocksOnClose(t *testing.T) {
	h := newHarness(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := h.b.PageStats(ctx)
		errCh <- err
	}()

	// Wait until PageStats has registered its waiter.
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.b.pendMu.Lock()
		n := len(h.b.statsWait)
		h.b.pendMu.Unlock()

		if n == 1 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("PageStats did not register waiter")
		}

		time.Sleep(time.Millisecond)
	}

	if err := h.b.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("PageStats err = %v, want ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("PageStats remained blocked after Bridge.Close")
	}
}

// TestBridgeDuplicateReplyDoesNotBlockReader guards route against a second
// reply with the same ID: the first is delivered and removes the entry, so
// the second is ignored instead of blocking readServer on the full channel.
func TestBridgeDuplicateReplyDoesNotBlockReader(t *testing.T) {
	b := &Bridge{log: slogDiscard(), pending: make(map[string]chan rpcMessage)}
	ch := make(chan rpcMessage, 1)
	b.pending[`"bqui:1"`] = ch

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.route([]byte(`{"jsonrpc":"2.0","id":"bqui:1","result":{"first":true}}`))
		b.route([]byte(`{"jsonrpc":"2.0","id":"bqui:1","result":{"second":true}}`))
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		<-ch // unblock the reader so the goroutine ends
		t.Fatal("a duplicate reply blocked route")
	}

	if got := string((<-ch).Result); got != `{"first":true}` {
		t.Fatalf("delivered reply = %s, want the first", got)
	}

	if len(b.pending) != 0 {
		t.Fatalf("pending = %v, want the entry removed", b.pending)
	}
}

// TestBridgeCloseDuringRepliesDoesNotPanic closes a Bridge while readServer
// still routes replies its reader has buffered. route used to send outside
// pendMu on a channel failPending had just closed ("send on closed
// channel"); about half of plain runs and every -race run crashed.
func TestBridgeCloseDuringRepliesDoesNotPanic(t *testing.T) {
	srv, err := lsp.NewServer(lsp.ServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	const nCalls = 32

	var batch strings.Builder

	for id := 1; id <= nCalls; id++ {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":"bqui:%d","result":{}}`, id)
		fmt.Fprintf(&batch, "Content-Length: %d\r\n\r\n%s", len(body), body)
	}

	replies := []byte(batch.String())

	for range 500 {
		pr, pw := io.Pipe()
		tr, tw := io.Pipe()
		b := &Bridge{
			log:        slogDiscard(),
			srv:        srv,
			fromServer: pr,
			toServer:   tw,
			serveDone:  make(chan error, 1),
			sendWake:   make(chan struct{}, 1),
			sendDone:   make(chan struct{}),
			pending:    make(map[string]chan rpcMessage),
			diags:      newDiagStore(),
		}
		b.serveDone <- nil

		go b.writeLoop()
		go b.readServer()
		go func() { _, _ = io.Copy(io.Discard, tr) }()

		errs := make(chan error, nCalls)

		for range nCalls {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()

				var out any

				errs <- b.Call(ctx, "bqui/documentTables", map[string]any{"uri": testURI}, &out)
			}()
		}

		// Let some Calls register, then hand readServer every reply in one
		// write (under its 4 KiB buffer) and close while it routes them.
		deadline := time.Now().Add(10 * time.Millisecond)
		for time.Now().Before(deadline) {
			b.pendMu.Lock()
			n := len(b.pending)
			b.pendMu.Unlock()

			if n >= nCalls/2 {
				break
			}

			runtime.Gosched()
		}

		_, _ = pw.Write(replies)
		_ = b.Close()
		_ = pw.Close()
		_ = tr.Close()

		timeout := time.After(waitTimeout)

		for range nCalls {
			select {
			case err := <-errs:
				if err != nil && !errors.Is(err, ErrClosed) && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("Call: %v, want nil, ErrClosed or a deadline", err)
				}
			case <-timeout:
				t.Fatal("a Call did not return after Close")
			}
		}
	}
}

// TestBridgeRetriesFlushAfterDroppedSchedule refuses one scheduled flush,
// as objc.MainQueued does at its stall limit. The bridge used to keep its
// scheduled latch set, so nothing reached the page again; now the next
// message schedules a flush that delivers the stranded one too.
func TestBridgeRetriesFlushAfterDroppedSchedule(t *testing.T) {
	var (
		mu       sync.Mutex
		queue    []func()
		dropNext bool
		evals    []string
	)

	schedule := func(fn func()) bool {
		mu.Lock()
		defer mu.Unlock()

		if dropNext {
			dropNext = false

			return false
		}

		queue = append(queue, fn)

		return true
	}

	drain := func() {
		for {
			mu.Lock()
			if len(queue) == 0 {
				mu.Unlock()

				return
			}

			fn := queue[0]
			queue = queue[1:]
			mu.Unlock()
			fn()
		}
	}

	b, err := New(Options{
		Logger:   slogDiscard(),
		Schedule: schedule,
		Eval: func(js string) {
			mu.Lock()
			evals = append(evals, js)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = b.Close() }()

	b.Receive(appMsg("ready", nil))
	drain()

	send := func(seq int) {
		t.Helper()

		if err := b.SendApp("tick", map[string]int{"seq": seq}); err != nil {
			t.Fatal(err)
		}
	}

	// Control: a message before the drop is delivered.
	send(1)
	drain()

	mu.Lock()
	before := len(evals)
	dropNext = true
	mu.Unlock()

	if before != 1 {
		t.Fatalf("evals before the drop = %d, want 1", before)
	}

	send(2) // its flush is refused
	drain()

	for seq := 3; seq <= 7; seq++ {
		send(seq)
	}

	drain()

	mu.Lock()
	defer mu.Unlock()

	var got []int

	for _, js := range evals[before:] {
		for _, part := range strings.Split(js, `"seq":`)[1:] {
			var n int
			if _, err := fmt.Sscanf(part, "%d", &n); err == nil {
				got = append(got, n)
			}
		}
	}

	if want := []int{2, 3, 4, 5, 6, 7}; !slices.Equal(got, want) {
		t.Fatalf("seq delivered after the drop = %v, want %v", got, want)
	}
}

// closeTime closes a Bridge while bqls still writes diagnostics
// frames and returns how long Close took. sched and onDiag model the
// main-thread dispatches readServer makes for each frame.
func closeTime(t *testing.T, frames int, sched func(func()) bool, onDiag func(string, int)) time.Duration {
	t.Helper()

	srv, err := lsp.NewServer(lsp.ServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	pr, pw := io.Pipe()
	tr, tw := io.Pipe()

	b := &Bridge{
		opts:       Options{Schedule: sched, Eval: func(string) {}, OnDiagnostics: onDiag},
		log:        slogDiscard(),
		srv:        srv,
		fromServer: pr,
		toServer:   tw,
		serveDone:  make(chan error, 1),
		sendWake:   make(chan struct{}, 1),
		sendDone:   make(chan struct{}),
		pending:    make(map[string]chan rpcMessage),
		diags:      newDiagStore(),
		ready:      true,
	}

	go b.writeLoop()
	go b.readServer()
	go func() { _, _ = io.Copy(io.Discard, tr) }()

	// Serve: on its way out it still writes the diagnostics it queued,
	// and returns only when they are written.
	go func() {
		for i := range frames {
			body := fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{"uri":"file:///q%d.sql","diagnostics":[]}}`, i)
			_, _ = fmt.Fprintf(pw, "Content-Length: %d\r\n\r\n%s", len(body), body)
		}

		b.serveDone <- nil
	}()

	t0 := time.Now()
	_ = b.Close()
	d := time.Since(t0)

	_ = pw.Close()

	return d
}

// TestBridgeCloseDoesNotWaitForStalledDispatch closes a Bridge whose
// readServer dispatches each frame to a main thread that does not answer,
// as objc.MainQueued waits at its queue bound while the main thread is in
// Close. Close used to wait for Serve, which waited for readServer to take
// each frame, so it took about frames x stall.
func TestBridgeCloseDoesNotWaitForStalledDispatch(t *testing.T) {
	const (
		stall  = 200 * time.Millisecond
		frames = 8
	)

	refuse := func(func()) bool { time.Sleep(stall); return false }
	accept := func(func()) bool { return true }
	post := func(string, int) { time.Sleep(stall) }

	if d := closeTime(t, frames, accept, nil); d > stall {
		t.Fatalf("control: Close took %v with a responsive main thread", d)
	}

	if d := closeTime(t, frames, refuse, post); d > 2*stall {
		t.Fatalf("Close took %v with dispatches stalled %v each (%d frames), want at most %v", d, stall, frames, 2*stall)
	}
}

func slogDiscard() *slog.Logger { return slog.New(slog.DiscardHandler) }

// Close returns promptly after the language server exited (here on an LSP
// exit notification) with a message still queued for it.
func TestBridgeCloseAfterServerExit(t *testing.T) {
	b, err := New(Options{
		Eval:     func(string) {},
		Schedule: func(fn func()) bool { fn(); return true },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// The page sends an LSP exit notification, as bqls exiting for any reason would end it.
	b.Receive(`{"t":"lsp","m":{"jsonrpc":"2.0","method":"exit"}}`)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := b.Health()
		if st == ServerCrashed {
			break
		}

		time.Sleep(5 * time.Millisecond)
	}

	// One more message is queued before Close.
	b.Receive(`{"t":"lsp","m":{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":1}}}`)
	time.Sleep(20 * time.Millisecond)

	closed := make(chan error, 1)

	go func() {
		closed <- b.Close()
	}()

	select {
	case <-closed:
	case <-time.After(1500 * time.Millisecond):
		_ = b.toServer.Close()
		<-closed
		t.Fatal("Close still waiting after 1.5 s: the write loop is blocked on the exited server")
	}
}

func TestBridgePreservesDocument(t *testing.T) {
	b := &Bridge{log: slogDiscard()}
	if err := b.SendAppYield("setText", map[string]string{"doc": "next", "text": strings.Repeat(">", 11<<20)}); err != nil {
		t.Fatal(err)
	}
	if b.outBytes > 12<<20 {
		t.Fatalf("HTML escaping expanded document to %d bytes", b.outBytes)
	}
	for range maxQueueFrames {
		if err := b.SendApp("tick", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(b.outbox) != maxQueueFrames || !b.outbox[0].yield || string(b.outbox[0].env.M) != `"setText"` {
		t.Fatal("queued document was evicted")
	}

	// Control: worst-case 16 MiB query (all control bytes -> 96 MiB JSON) fits within maxQueueBytes.
	bMax := &Bridge{log: slogDiscard()}
	if err := bMax.SendAppYield("setText", map[string]string{"doc": "ctrl16m", "text": strings.Repeat("\x01", 16<<20)}); err != nil {
		t.Fatalf("valid 16 MiB control-byte document rejected: %v", err)
	}

	if err := b.SendAppYield("setText", strings.Repeat("\x00", maxQueueBytes/6+1024)); err == nil {
		t.Fatal("oversized envelope was silently dropped")
	}
}

func TestTrimOutboxPreservesPostSetTextMutations(t *testing.T) {
	b := &Bridge{log: slogDiscard()}

	if err := b.SendAppYield("setText", map[string]any{
		"doc": "doc-1", "path": "/tmp/old.sql", "text": "SELECT 1;\n", "locked": false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.SendApp("setLock", map[string]any{
		"doc": "doc-1", "locked": true, "message": "old.sql is read-only",
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.SendAppYield("setPath", map[string]any{
		"path": "/tmp/renamed.sql",
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.SendApp("flush", map[string]any{"id": 1}); err != nil {
		t.Fatal(err)
	}

	for range maxQueueFrames {
		if err := b.SendApp("tick", nil); err != nil {
			t.Fatal(err)
		}
	}

	hasLock, hasPath, hasFlush := false, false, false
	for _, q := range b.outbox {
		switch string(q.env.M) {
		case `"setLock"`:
			hasLock = true
		case `"setPath"`:
			hasPath = true
		case `"flush"`:
			hasFlush = true
		}
	}
	if !hasLock || !hasPath || !hasFlush {
		t.Fatalf("trimOutbox evicted post-setText mutations: lock=%v path=%v flush=%v", hasLock, hasPath, hasFlush)
	}

	// Pass 2 regression A: a 4,096-frame setOptions flood must coalesce older
	// setOptions without evicting the latest post-setText setLock, setPath, or flush.
	for i := range maxQueueFrames {
		if err := b.SendApp("setOptions", map[string]int{"tabSize": i}); err != nil {
			t.Fatal(err)
		}
	}

	hasLock, hasPath, hasFlush = false, false, false
	for _, q := range b.outbox {
		switch string(q.env.M) {
		case `"setLock"`:
			hasLock = true
		case `"setPath"`:
			hasPath = true
		case `"flush"`:
			hasFlush = true
		}
	}
	if !hasLock || !hasPath || !hasFlush {
		t.Fatalf("setOptions flood evicted post-setText control frames: lock=%v path=%v flush=%v",
			hasLock, hasPath, hasFlush)
	}

	// Pass 1/2 byte-cap regression B: a large replaceText pushing outbox past
	// maxQueueBytes must be rejected without evicting setLock, setPath, or flush.
	bBytes := &Bridge{log: slogDiscard()}
	if err := bBytes.SendAppYield("setText", map[string]any{
		"doc": "doc-big", "path": "/tmp/old.sql",
		"text": strings.Repeat("\x01", 16<<20), "locked": false,
	}); err != nil {
		t.Fatal(err)
	}
	if err := bBytes.SendApp("setLock", map[string]any{
		"doc": "doc-big", "locked": true, "message": "read-only",
	}); err != nil {
		t.Fatal(err)
	}
	if err := bBytes.SendAppYield("setPath", map[string]any{
		"path": "/tmp/new.sql",
	}); err != nil {
		t.Fatal(err)
	}
	if err := bBytes.SendApp("flush", map[string]any{"id": 99}); err != nil {
		t.Fatal(err)
	}

	// 96 MiB setText + 6 MiB replaceText exceeds 100 MiB maxQueueBytes:
	// replaceText must be rejected while setText, setLock, setPath, and flush remain.
	if err := bBytes.SendApp("replaceText", map[string]any{
		"doc": "doc-big", "text": strings.Repeat("x", 6<<20),
	}); !errors.Is(err, errQueueFull) {
		t.Fatalf("expected replaceText over byte budget to return errQueueFull, got %v", err)
	}

	hasSetText, hasLock, hasPath, hasFlush := false, false, false, false
	for _, q := range bBytes.outbox {
		switch string(q.env.M) {
		case `"setText"`:
			hasSetText = true
		case `"setLock"`:
			hasLock = true
		case `"setPath"`:
			hasPath = true
		case `"flush"`:
			hasFlush = true
		}
	}
	if !hasSetText || !hasLock || !hasPath || !hasFlush {
		t.Fatalf("byte-cap trimOutbox evicted essential frames: setText=%v lock=%v path=%v flush=%v",
			hasSetText, hasLock, hasPath, hasFlush)
	}
}
