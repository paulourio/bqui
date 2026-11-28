package editor

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/workload"
)

// censusQuiet is how long bqls must stay silent before an insert's
// traffic counts as complete.
const censusQuiet = 300 * time.Millisecond

type censusCase struct {
	name       string
	text       string
	line, char int
	inserts    int
	key        func(i int) string
}

// CensusMethod is one method's traffic per insert.
type CensusMethod struct {
	N     float64 `json:"n"`
	Bytes float64 `json:"bytes"`
}

// CensusResult is what TestRelayCensus writes per document.
type CensusResult struct {
	Name            string                  `json:"name"`
	DocBytes        int                     `json:"doc_bytes"`
	Inserts         int                     `json:"inserts"`
	ServerPerInsert map[string]CensusMethod `json:"server_per_insert"`
	PagePerInsert   map[string]CensusMethod `json:"page_per_insert"`
	RelayedBytes    float64                 `json:"relayed_bytes_per_insert"`
	ServerBytes     float64                 `json:"server_bytes_per_insert"`
	EvalsPerInsert  float64                 `json:"evals_per_insert"`
	MaxEval         int64                   `json:"max_eval_bytes"`
	InsertWall      time.Duration           `json:"insert_wall_avg"`
}

// TestRelayCensus drives the real bqls through the bridge with the
// profile's editor documents and records the traffic per insert: each
// insert is an incremental didChange followed by the requests Monaco
// sends after an edit (documentSymbol and semanticTokens/full/delta, per
// the VM profile's page counts). Every insert waits until bqls is quiet,
// so bqls never coalesces: the counts are the per-change upper bound.
//
//	BQUI_RELAY_CENSUS=1 [BQUI_RELAY_CENSUS_OUT=dir] go test -run TestRelayCensus -v ./internal/editor
func TestRelayCensus(t *testing.T) {
	if os.Getenv("BQUI_RELAY_CENSUS") == "" {
		t.Skip("set BQUI_RELAY_CENSUS=1 to run the relay census")
	}

	typical, line, char := workload.Typical()
	cases := []censusCase{
		{name: "editor", text: workload.Big(), inserts: 20, key: func(int) string { return "x" }},
		{name: "editor-typical", text: typical, line: line, char: char, inserts: 50, key: func(i int) string {
			return string(workload.TypicalInsert[i%len(workload.TypicalInsert)])
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runCensus(t, c) })
	}
}

func runCensus(t *testing.T, c censusCase) {
	t.Helper()

	h := newHarness(t)
	h.initialize(t)
	h.open(t, c.text)

	waitStats(t, h.b, func(s RelayStats) bool { return s.ServerByMethod["textDocument/publishDiagnostics"].N > 0 })

	nextID := 100
	request := func(method string, params map[string]any) rpcMessage {
		nextID++
		id := nextID
		h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))

		return h.page.waitLSP(t, func(m rpcMessage) bool { return m.Method == "" && string(m.ID) == strconv.Itoa(id) })
	}
	doc := map[string]any{"uri": testURI}
	resultID := func(m rpcMessage) string {
		var r struct {
			ResultID string `json:"resultId"`
		}

		_ = json.Unmarshal(m.Result, &r)

		return r.ResultID
	}

	prev := resultID(request("textDocument/semanticTokens/full", map[string]any{"textDocument": doc}))
	waitQuietStats(t, h.b)

	h.page.mu.Lock()
	evals0 := h.page.evals
	h.page.mu.Unlock()

	h.b.ResetStatsMax()
	s0 := h.b.Stats()
	t0 := time.Now()

	for i := range c.inserts {
		d0 := h.b.Stats().ServerByMethod["textDocument/publishDiagnostics"].N
		at := map[string]any{"line": c.line, "character": c.char + i}
		h.b.Receive(lspMsg(t, map[string]any{"jsonrpc": "2.0", "method": "textDocument/didChange", "params": map[string]any{
			"textDocument":   map[string]any{"uri": testURI, "version": i + 2},
			"contentChanges": []any{map[string]any{"range": map[string]any{"start": at, "end": at}, "text": c.key(i)}},
		}}))
		request("textDocument/documentSymbol", map[string]any{"textDocument": doc})

		if id := resultID(request("textDocument/semanticTokens/full/delta", map[string]any{"textDocument": doc, "previousResultId": prev})); id != "" {
			prev = id
		}

		waitStats(t, h.b, func(s RelayStats) bool { return s.ServerByMethod["textDocument/publishDiagnostics"].N > d0 })
		waitQuietStats(t, h.b)
	}

	wall := time.Since(t0)
	d := h.b.Stats().Sub(s0)

	h.page.mu.Lock()
	evals := h.page.evals - evals0
	h.page.mu.Unlock()

	n := float64(c.inserts)
	res := CensusResult{
		Name: c.name, DocBytes: len(c.text), Inserts: c.inserts,
		ServerPerInsert: perInsert(d.ServerByMethod, n), PagePerInsert: perInsert(d.PageByMethod, n),
		RelayedBytes: float64(d.RelayedBytes) / n, ServerBytes: float64(d.ServerBytes) / n,
		EvalsPerInsert: float64(evals) / n, MaxEval: d.MaxEval,
		InsertWall: wall / time.Duration(c.inserts),
	}

	for _, k := range slices.Sorted(maps.Keys(res.ServerPerInsert)) {
		m := res.ServerPerInsert[k]
		t.Logf("%-50s n=%6.2f bytes=%10.0f per insert", k, m.N, m.Bytes)
	}

	t.Logf("relayed %.0f B/insert, server %.0f B/insert, %.2f evals/insert, max eval %d B, %v/insert",
		res.RelayedBytes, res.ServerBytes, res.EvalsPerInsert, res.MaxEval, res.InsertWall.Round(time.Millisecond))

	if dir := os.Getenv("BQUI_RELAY_CENSUS_OUT"); dir != "" {
		b, _ := json.MarshalIndent(res, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("census-%s.json", c.name)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func perInsert(m map[string]MethodStats, n float64) map[string]CensusMethod {
	out := make(map[string]CensusMethod, len(m))
	for k, v := range m {
		out[k] = CensusMethod{N: float64(v.N) / n, Bytes: float64(v.Bytes) / n}
	}

	return out
}

// waitQuietStats waits until bqls has sent nothing for censusQuiet.
func waitQuietStats(t *testing.T, b *Bridge) {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	last, since := b.Stats().ServerFrames, time.Now()

	for time.Now().Before(deadline) {
		time.Sleep(turn)

		if n := b.Stats().ServerFrames; n != last {
			last, since = n, time.Now()
		} else if time.Since(since) >= censusQuiet {
			return
		}
	}

	t.Fatal("bqls never went quiet")
}
