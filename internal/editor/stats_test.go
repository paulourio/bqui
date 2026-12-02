package editor

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// waitStats polls the bridge until cond holds for its stats.
func waitStats(t *testing.T, b *Bridge, cond func(RelayStats) bool) RelayStats {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)

	for {
		s := b.Stats()
		if cond(s) {
			return s
		}

		if time.Now().After(deadline) {
			t.Fatalf("stats never matched: %+v", s)
		}

		time.Sleep(turn)
	}
}

func TestBridgeStatsCountsByMethod(t *testing.T) {
	h := newHarness(t)
	// Versioned diagnostics, as Monaco's client declares (bqls since
	// bqlang v1.14.0 sends a version only to clients that declare it).
	h.initializeWith(t, map[string]any{"textDocument": map[string]any{
		"publishDiagnostics": map[string]any{"versionSupport": true},
	}})
	h.open(t, "SELECT 1 AS a;\nSELEC broken;")
	h.page.waitLSP(t, func(m rpcMessage) bool { return m.Method == "textDocument/publishDiagnostics" })

	h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "textDocument/completion", "params": map[string]any{
		"textDocument": map[string]any{"uri": testURI}, "position": map[string]any{"line": 0, "character": 7},
	}}))
	h.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == "2" })

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	if _, err := h.b.Statements(ctx, testURI); err != nil {
		t.Fatal(err)
	}

	h.b.Receive(appMsg("gutter", map[string]int{"errorLines": 1}))

	s := waitStats(t, h.b, func(s RelayStats) bool {
		return s.ServerByMethod["response:textDocument/completion"].N == 1 && s.PageByMethod["app:gutter"].N == 1
	})

	page := map[string]int64{
		"initialize": 1, "initialized": 1, "textDocument/didOpen": 1, "textDocument/completion": 1,
		"app:ready": 1, "app:gutter": 1,
	}
	for k, want := range page {
		if got := s.PageByMethod[k]; got.N != want || got.Bytes <= 0 {
			t.Errorf("PageByMethod[%q] = %+v, want n=%d", k, got, want)
		}
	}

	if len(s.PageByMethod) != len(page) {
		t.Errorf("PageByMethod = %v", s.PageByMethod)
	}

	if s.PageMessages != 6 {
		t.Errorf("PageMessages = %d, want 6", s.PageMessages)
	}

	server := map[string]int64{"response:initialize": 1, "response:textDocument/completion": 1, "response:bridge": 1}
	for k, want := range server {
		if got := s.ServerByMethod[k].N; got != want {
			t.Errorf("ServerByMethod[%q].N = %d, want %d", k, got, want)
		}
	}

	if s.ServerByMethod["textDocument/publishDiagnostics"].N < 1 {
		t.Errorf("no publishDiagnostics counted: %v", s.ServerByMethod)
	}

	if s.DocVersion != 1 || s.DiagVersion != 1 {
		t.Errorf("versions: doc %d, diagnostics %d, want 1 and 1", s.DocVersion, s.DiagVersion)
	}

	if s.ServerByMethod["response:unknown"].N != 0 {
		t.Errorf("unattributed replies: %v", s.ServerByMethod)
	}

	var frames, bytes int64
	for _, v := range s.ServerByMethod {
		frames += v.N
		bytes += v.Bytes
	}

	if frames != s.ServerFrames || bytes != s.ServerBytes {
		t.Errorf("by-method totals %d/%d, frames %d/%d", frames, bytes, s.ServerFrames, s.ServerBytes)
	}

	// Everything bqls sent reached the page except the bridge's own reply
	// (and cost notifications, which the default options do not send).
	s = waitStats(t, h.b, func(s RelayStats) bool { return s.Relayed == s.ServerFrames-s.Consumed })

	h.page.mu.Lock()
	evals, recv := h.page.evals, len(h.page.recv)
	h.page.mu.Unlock()

	if s.Flushes != int64(evals) || s.Relayed != int64(recv) || s.Consumed < 1 {
		t.Errorf("flushes %d (page %d), relayed %d (page %d), consumed %d", s.Flushes, evals, s.Relayed, recv, s.Consumed)
	}

	if s.MaxEval <= 0 || s.RelayedBytes < s.MaxEval {
		t.Errorf("MaxEval %d, RelayedBytes %d", s.MaxEval, s.RelayedBytes)
	}
}

func TestBridgePageStats(t *testing.T) {
	h := newHarness(t)
	h.initialize(t)

	var profile []string

	h.page.mu.Lock()
	h.page.onEnvelope = func(e Envelope) {
		var method string
		if e.T != "app" || json.Unmarshal(e.M, &method) != nil {
			return
		}

		switch method {
		case "profile":
			h.page.mu.Lock()
			profile = append(profile, string(e.P))
			h.page.mu.Unlock()
		case "stats":
			var p struct {
				ID int64 `json:"id"`
			}

			_ = json.Unmarshal(e.P, &p)
			h.b.Receive(appMsg("stats", map[string]any{"id": p.ID, "stats": map[string]any{
				"recvEnvelopes": 7,
				"postsByKind":   map[string]any{"lsp:textDocument/didOpen": map[string]any{"n": 1, "chars": 40}},
				"lag":           map[string]any{"samples": 3, "maxMs": 1.5},
			}}))
		}
	}
	h.page.mu.Unlock()

	if err := h.b.SetPageProfiling(true); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()

	ps, err := h.b.PageStats(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if ps.RecvEnvelopes != 7 || ps.PostsByKind["lsp:textDocument/didOpen"] != (PageCount{N: 1, Chars: 40}) || ps.Lag.Samples != 3 {
		t.Errorf("PageStats = %+v", ps)
	}

	h.page.mu.Lock()
	gotProfile := slices.Clone(profile)
	h.page.mu.Unlock()

	if len(gotProfile) != 1 || gotProfile[0] != `{"on":true}` {
		t.Errorf("profile messages = %v", gotProfile)
	}

	// The reply is the bridge's own; the app never sees it.
	h.mu.Lock()
	defer h.mu.Unlock()

	if slices.Contains(h.apps, "stats") {
		t.Errorf("stats reply reached OnApp: %v", h.apps)
	}
}

func TestRelayStatsSub(t *testing.T) {
	prev := RelayStats{
		PageMessages: 2, Relayed: 5, Flushes: 1, MaxEval: 10,
		PageByMethod:   map[string]MethodStats{"a": {N: 1, Bytes: 4}, "b": {N: 2, Bytes: 8}},
		ServerByMethod: map[string]MethodStats{"x": {N: 1, Bytes: 1}},
	}
	cur := RelayStats{
		PageMessages: 5, Relayed: 9, Flushes: 3, MaxEval: 30,
		PageByMethod:   map[string]MethodStats{"a": {N: 1, Bytes: 4}, "b": {N: 5, Bytes: 20}, "c": {N: 1, Bytes: 3}},
		ServerByMethod: map[string]MethodStats{"x": {N: 4, Bytes: 9}},
	}

	d := cur.Sub(prev)

	if d.PageMessages != 3 || d.Relayed != 4 || d.Flushes != 2 || d.MaxEval != 30 {
		t.Errorf("Sub = %+v", d)
	}

	if _, ok := d.PageByMethod["a"]; ok || d.PageByMethod["b"] != (MethodStats{N: 3, Bytes: 12}) || d.PageByMethod["c"] != (MethodStats{N: 1, Bytes: 3}) {
		t.Errorf("PageByMethod = %v", d.PageByMethod)
	}

	if d.ServerByMethod["x"] != (MethodStats{N: 3, Bytes: 8}) {
		t.Errorf("ServerByMethod = %v", d.ServerByMethod)
	}
}
