package editor

import (
	"encoding/json"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/workload"
)

// openBigDocument starts a bridge, opens the 3000-line workload document
// and waits for its diagnostics, as an editor window does.
func openBigDocument(t *testing.T) *Bridge {
	t.Helper()

	b, err := New(Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: bqconfig.DefaultLSPOptions()},
		Eval:     func(string) {},
		Schedule: func(fn func()) bool { fn(); return true },
	})
	if err != nil {
		t.Fatal(err)
	}

	send := func(msg map[string]any) {
		m, _ := json.Marshal(msg)
		env, _ := json.Marshal(Envelope{T: "lsp", M: m})
		b.Receive(string(env))
	}

	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"capabilities": map[string]any{
		// Versioned diagnostics, as Monaco's client declares (bqls since
		// bqlang v1.14.0 sends a version only to clients that declare it).
		"textDocument": map[string]any{"publishDiagnostics": map[string]any{"versionSupport": true}},
	}}})
	send(map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}})
	b.markReady()
	send(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": "file:///tmp/big.sql", "languageId": "sql", "version": 1, "text": workload.Big()},
	}})

	deadline := time.Now().Add(60 * time.Second)
	for b.Stats().DiagVersion < 1 {
		if time.Now().After(deadline) {
			t.Fatal("no diagnostics for the document")
		}

		time.Sleep(20 * time.Millisecond)
	}

	return b
}

// liveHeap is the Go heap in use after a collection, in bytes.
func liveHeap() int64 {
	runtime.GC()

	var m runtime.MemStats

	runtime.ReadMemStats(&m)

	return int64(m.HeapAlloc)
}

func collected[T any](w weak.Pointer[T]) bool {
	for range 5 {
		runtime.GC()

		if w.Value() == nil {
			return true
		}

		time.Sleep(20 * time.Millisecond)
	}

	return false
}

// TestClosedBridgeIsCollected closes a bridge that analysed a large
// document: the bridge and its bqls server must become garbage, so a
// closed window returns that memory. The open bridge (the control) stays.
func TestClosedBridgeIsCollected(t *testing.T) {
	open := openBigDocument(t)
	defer open.Close()

	before := liveHeap()
	closed := openBigDocument(t)
	wb, ws := weak.Make(closed), weak.Make(closed.srv)
	withSecond := liveHeap()

	// closed is dead after Close, so the collector may free the bridge.
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}

	if !collected(wb) {
		t.Error("the closed Bridge is still reachable")
	}

	if !collected(ws) {
		t.Error("the closed bridge's lsp.Server is still reachable")
	}

	// The document's analysis lives in the Go heap: it must go with the
	// server, back to within a quarter of what the second bridge added.
	after := liveHeap()
	added := withSecond - before
	t.Logf("live heap: %d MiB before, %d MiB with the second bridge, %d MiB after closing it",
		before>>20, withSecond>>20, after>>20)

	if added <= 0 || after > before+added/4 {
		t.Errorf("closing kept %d of the %d MiB the second bridge added", (after-before)>>20, added>>20)
	}

	if w := weak.Make(open.srv); collected(w) {
		t.Error("control: the open bridge's server was collected")
	}
}
