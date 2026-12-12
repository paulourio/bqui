package editor

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"
)

func TestExtractPartitionFilterDiagnostics(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"code":"BQP002","message":"optional partition filter"}`),
		json.RawMessage(`{"code":"` + bqconfig.RuleCodeBQP001 + `","message":"Table p.d.t requires a filter on dt"}`),
		json.RawMessage(`{"code":123,"message":"numeric code"}`),
	}

	got := extractPartitionFilterDiagnostics(raw)
	if len(got) != 1 || got[0] != "Table p.d.t requires a filter on dt" {
		t.Fatalf("got %q, want 1 BQP001 message", got)
	}

	// Bound: at most maxPartitionFilterMsgs messages, each capped at maxPartitionFilterRunes.
	var many []json.RawMessage
	longMsg := strings.Repeat("a", maxPartitionFilterRunes+50)
	entry, _ := json.Marshal(map[string]any{"code": bqconfig.RuleCodeBQP001, "message": longMsg})

	for range maxPartitionFilterMsgs + 5 {
		many = append(many, entry)
	}

	got = extractPartitionFilterDiagnostics(many)
	if len(got) != maxPartitionFilterMsgs {
		t.Fatalf("len = %d, want %d", len(got), maxPartitionFilterMsgs)
	}

	if len([]rune(got[0])) > maxPartitionFilterRunes || !strings.HasSuffix(got[0], "…") {
		t.Errorf("message not truncated: len=%d", len([]rune(got[0])))
	}
}

func TestBridgeHealthLifecycle(t *testing.T) {
	var (
		mu     sync.Mutex
		states []ServerState
	)

	b, err := New(Options{
		LSP:      lsp.ServerOptions{},
		Schedule: func(fn func()) bool { fn(); return true },
		OnState: func(st ServerState, _ string) {
			mu.Lock()
			states = append(states, st)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	st, _ := b.Health()
	if st != ServerStopped {
		t.Fatalf("after Close, Health() = %q, want %q", st, ServerStopped)
	}

	mu.Lock()
	gotStates := append([]ServerState(nil), states...)
	mu.Unlock()

	if len(gotStates) == 0 || gotStates[len(gotStates)-1] != ServerStopped {
		t.Errorf("observed states = %v, want trailing %q", gotStates, ServerStopped)
	}
}
