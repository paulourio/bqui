package editor

import (
	"encoding/json"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/workload"
)

// TestPublishCostProbe measures what one full republish costs bqui's Go
// side on the 3000-statement adversarial buffer (workload.Big): the bridge
// routing a textDocument/publishDiagnostics frame (decode, partition-filter
// scan, relay to the page) and the decode of a bqpls/queryCost
// notification into the fields app.DocCost reads. The page's share
// (JSON.parse, markers) comes from the editor profile phase in the VM
// (js_recv.lsp:textDocument/publishDiagnostics). It asserts nothing; it
// feeds bqlang's decision on a delta protocol (bqlang docs/TODO.md).
//
//	BQUI_PUBLISH_PROBE=1 go test ./internal/editor -run PublishCostProbe -v
func TestPublishCostProbe(t *testing.T) {
	if os.Getenv("BQUI_PUBLISH_PROBE") == "" {
		t.Skip("set BQUI_PUBLISH_PROBE=1 to time a full republish")
	}

	opts := bqconfig.DefaultLSPOptions()
	opts.DefaultProject = "p"
	opts.BigQueryAPIEnabled = false
	opts.CacheDir = t.TempDir()

	text := workload.Big()

	if dir := os.Getenv("BQUI_PUBLISH_CORPUS"); dir != "" {
		schemaDir := t.TempDir()

		var err error
		if text, err = workload.Corpus(dir, workload.BigStatements, schemaDir); err != nil {
			t.Fatal(err)
		}

		opts.SchemaDirs = append(opts.SchemaDirs, schemaDir)
		opts.DefaultProject, opts.DefaultDataset = "corp-prod", ""
	}

	var (
		mu       sync.Mutex
		cost     json.RawMessage
		costs    int
		diagMsgs int
		lastDiag int
	)

	page := newFakePage()

	b, err := New(Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: opts},
		Eval:     page.eval,
		Schedule: newRunLoop(t).schedule,
		OnCost: func(p json.RawMessage) {
			mu.Lock()
			cost, costs = slices.Clone(p), costs+1
			mu.Unlock()
		},
		OnDiagnostics: func(_ string, n int) {
			mu.Lock()
			diagMsgs, lastDiag = diagMsgs+1, n
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = b.Close() })

	h := &harness{b: b, page: page, diags: map[string]int{}}
	h.initialize(t)
	h.open(t, text)

	// Wait for the first diagnostics, then until bqpls stops publishing
	// for two seconds.
	deadline := time.Now().Add(3 * time.Minute)
	last, quiet := -1, time.Now()

	for time.Now().Before(deadline) {
		mu.Lock()
		n, seen := diagMsgs+costs, diagMsgs > 0
		mu.Unlock()

		if n != last {
			last, quiet = n, time.Now()
		}

		if seen && time.Since(quiet) >= 2*time.Second {
			break
		}

		time.Sleep(50 * time.Millisecond)
	}

	// The page keeps each frame as bqls sent it.
	var frame []byte

	page.mu.Lock()
	for _, e := range page.recv {
		var m rpcMessage
		if e.T == "lsp" && json.Unmarshal(e.M, &m) == nil && m.Method == "textDocument/publishDiagnostics" {
			frame = e.M
		}
	}
	page.mu.Unlock()

	if frame == nil {
		t.Fatal("no publishDiagnostics")
	}

	mu.Lock()
	t.Logf("buffer: %d bytes; %d diagnostics frames, %d queryCost frames", len(text), diagMsgs, costs)
	t.Logf("last publishDiagnostics: %d diagnostics, %d KiB", lastDiag, len(frame)>>10)
	t.Logf("last queryCost: %d KiB", len(cost)>>10)
	costCopy := cost
	mu.Unlock()

	const trials = 21

	route := make([]time.Duration, 0, trials)

	for range trials {
		start := time.Now()
		b.route(frame)
		route = append(route, time.Since(start))
	}

	t.Logf("Bridge.route(publishDiagnostics): median %v, max %v", medianDur(route), slices.Max(route))

	if len(costCopy) == 0 {
		return
	}

	// The fields app.DocCost reads (app imports this package, so the
	// struct is repeated here).
	type costStatement struct {
		Label             string `json:"label"`
		Source            string `json:"source"`
		BytesProcessed    int64  `json:"bytesProcessed"`
		FormattedBytes    string `json:"formattedBytes"`
		PartitionFiltered bool   `json:"partitionFiltered"`
	}

	type costError struct {
		Line    int    `json:"line"`
		Column  int    `json:"column"`
		Source  string `json:"source"`
		Message string `json:"message"`
	}

	type docCost struct {
		URI                 string          `json:"uri"`
		Version             int             `json:"version"`
		Summary             string          `json:"summary"`
		Status              string          `json:"status"`
		TotalBytesProcessed int64           `json:"totalBytesProcessed"`
		TotalBytesBilled    int64           `json:"totalBytesBilled"`
		FormattedBytes      string          `json:"formattedBytes"`
		FormattedCost       string          `json:"formattedCost"`
		Source              string          `json:"source"`
		ExceedsThreshold    bool            `json:"exceedsThreshold"`
		ErrorCount          int             `json:"errorCount"`
		Errors              []costError     `json:"errors"`
		Statements          []costStatement `json:"statements"`
	}

	decode := make([]time.Duration, 0, trials)

	var c docCost

	for range trials {
		start := time.Now()

		if err := json.Unmarshal(costCopy, &c); err != nil {
			t.Fatal(err)
		}

		decode = append(decode, time.Since(start))
	}

	t.Logf("queryCost decode: %d statements, %d errors; median %v, max %v",
		len(c.Statements), len(c.Errors), medianDur(decode), slices.Max(decode))
}

func medianDur(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)

	return s[len(s)/2]
}
