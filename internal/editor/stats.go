package editor

import (
	"encoding/json"
	"maps"
	"sync"
	"time"
)

// MethodStats counts the messages of one kind and their bytes.
type MethodStats struct {
	N     int64 `json:"n"`
	Bytes int64 `json:"bytes"`
}

// RelayStats is a snapshot of what a Bridge relayed since it started.
// Counts and bytes are exact; the durations are main-thread time spent in
// Receive and flush, indicative only.
type RelayStats struct {
	// PageMessages and PageBytes count envelopes posted by the page.
	PageMessages, PageBytes int64
	// ServerFrames and ServerBytes count frame bodies read from bqls.
	ServerFrames, ServerBytes int64
	// Consumed counts bqls frames handled in Go and never relayed
	// (cost notifications, replies to the bridge's own requests).
	Consumed int64
	// Relayed and RelayedBytes count envelopes delivered to the page and
	// the bytes of the scripts that carried them.
	Relayed, RelayedBytes int64
	// Flushes counts evaluateJavaScript calls; MaxEval is the largest
	// script.
	Flushes, MaxEval int64

	ReceiveTime, ReceiveMax time.Duration
	FlushTime, FlushMax     time.Duration

	// DocVersion is the newest document version the page sent (didOpen,
	// didChange) and DiagVersion the version of the newest
	// publishDiagnostics, over all documents: a caller with one document
	// tells diagnostics for its text from stale ones by comparing them.
	DocVersion, DiagVersion int64

	// ServerByMethod keys bqls frames by notification or request method,
	// "response:<request method>" for replies to the page, and
	// "response:bridge" for replies to the bridge's own calls.
	ServerByMethod map[string]MethodStats
	// PageByMethod keys page envelopes by LSP method ("response" for the
	// page's replies to bqls requests) or "app:<method>".
	PageByMethod map[string]MethodStats
}

// Sub returns the change from prev to s. Maxima and versions keep s's
// values.
func (s RelayStats) Sub(prev RelayStats) RelayStats {
	d := s
	d.PageMessages -= prev.PageMessages
	d.PageBytes -= prev.PageBytes
	d.ServerFrames -= prev.ServerFrames
	d.ServerBytes -= prev.ServerBytes
	d.Consumed -= prev.Consumed
	d.Relayed -= prev.Relayed
	d.RelayedBytes -= prev.RelayedBytes
	d.Flushes -= prev.Flushes
	d.ReceiveTime -= prev.ReceiveTime
	d.FlushTime -= prev.FlushTime
	d.ServerByMethod = subMethods(s.ServerByMethod, prev.ServerByMethod)
	d.PageByMethod = subMethods(s.PageByMethod, prev.PageByMethod)

	return d
}

func subMethods(cur, prev map[string]MethodStats) map[string]MethodStats {
	out := make(map[string]MethodStats, len(cur))

	for k, v := range cur {
		p := prev[k]
		if v.N != p.N || v.Bytes != p.Bytes {
			out[k] = MethodStats{N: v.N - p.N, Bytes: v.Bytes - p.Bytes}
		}
	}

	return out
}

// maxPendingMethods bounds the request id → method map; ids that never
// get a reply (cancelled requests) must not grow it without limit.
const maxPendingMethods = 1024

// relayCounter accumulates RelayStats; its methods are safe for
// concurrent use.
type relayCounter struct {
	mu      sync.Mutex
	s       RelayStats
	methods map[string]string // page request id → method
}

func (c *relayCounter) snapshot() RelayStats {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := c.s
	s.ServerByMethod = maps.Clone(c.s.ServerByMethod)
	s.PageByMethod = maps.Clone(c.s.PageByMethod)

	return s
}

func addMethod(m *map[string]MethodStats, key string, n int) {
	if *m == nil {
		*m = map[string]MethodStats{}
	}

	v := (*m)[key]
	v.N++
	v.Bytes += int64(n)
	(*m)[key] = v
}

// received records one page envelope and the main-thread time it took.
// app is the app method, or "" for LSP envelopes (counted off the main
// thread by pageFrame).
func (c *relayCounter) received(n int, app string, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.s.PageMessages++
	c.s.PageBytes += int64(n)
	c.s.ReceiveTime += d
	c.s.ReceiveMax = max(c.s.ReceiveMax, d)

	if app != "" {
		addMethod(&c.s.PageByMethod, "app:"+app, n)
	}
}

// pageFrame records an LSP message from the page by method and remembers
// request ids, so replies from bqls are attributed to their request. It
// runs on the write goroutine.
func (c *relayCounter) pageFrame(body []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			TextDocument struct {
				Version int64 `json:"version"`
			} `json:"textDocument"`
		} `json:"params"`
	}

	_ = json.Unmarshal(body, &m)

	key := m.Method
	if key == "" {
		key = "response"
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	addMethod(&c.s.PageByMethod, key, len(body))

	if m.Method == "textDocument/didOpen" || m.Method == "textDocument/didChange" {
		c.s.DocVersion = m.Params.TextDocument.Version
	}

	if m.Method != "" && len(m.ID) > 0 {
		if c.methods == nil || len(c.methods) >= maxPendingMethods {
			c.methods = map[string]string{}
		}

		c.methods[string(m.ID)] = m.Method
	}
}

// diagnostics records the document version of a publishDiagnostics.
func (c *relayCounter) diagnostics(version int64) {
	c.mu.Lock()
	c.s.DiagVersion = version
	c.mu.Unlock()
}

// serverFrame records one bqls frame. A reply (no method) is keyed by the
// request it answers.
func (c *relayCounter) serverFrame(n int, method string, id json.RawMessage, consumed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.s.ServerFrames++
	c.s.ServerBytes += int64(n)

	if consumed {
		c.s.Consumed++
	}

	key := method

	switch {
	case key != "":
	case consumed:
		key = "response:bridge"
	default:
		req, ok := c.methods[string(id)]
		if !ok {
			req = "unknown"
		}

		delete(c.methods, string(id))
		key = "response:" + req
	}

	addMethod(&c.s.ServerByMethod, key, n)
}

// flushed records one delivery of envelopes in a script of n bytes.
func (c *relayCounter) flushed(envelopes, n int, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.s.Flushes++
	c.s.Relayed += int64(envelopes)
	c.s.RelayedBytes += int64(n)
	c.s.MaxEval = max(c.s.MaxEval, int64(n))
	c.s.FlushTime += d
	c.s.FlushMax = max(c.s.FlushMax, d)
}
