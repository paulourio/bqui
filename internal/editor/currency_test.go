package editor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/lsp"
)

// costTableJSON is a 1 TiB table: bqls prices it offline at the default
// 6.25 per TiB.
const costTableJSON = `{
	"tableReference": {"projectId": "p", "datasetId": "d", "tableId": "big"},
	"type": "TABLE", "numRows": "5000000", "numBytes": "1099511627776",
	"schema": {"fields": [{"name": "id", "type": "INT64", "mode": "REQUIRED"}]}
}`

// The currency symbol bqui sends in workspace/didChangeConfiguration labels
// bqls' estimates, and a later change relabels the open document without
// reopening it.
func TestBridgeCostCurrencySymbol(t *testing.T) {
	schemas := t.TempDir()
	if err := os.WriteFile(filepath.Join(schemas, "p.d.big.json"), []byte(costTableJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := bqconfig.DefaultLSPOptions()
	opts.DefaultProject = "p"
	opts.BigQueryAPIEnabled = false
	opts.CacheDir = t.TempDir()
	opts.SchemaDirs = []string{schemas}

	costs := make(chan string, 64)
	h := &harness{page: newFakePage(), diags: make(map[string]int)}

	b, err := New(Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: opts},
		Eval:     h.page.eval,
		Schedule: newRunLoop(t).schedule,
		OnCost: func(params json.RawMessage) {
			var c struct {
				FormattedCost string `json:"formattedCost"`
			}

			if json.Unmarshal(params, &c) == nil && c.FormattedCost != "" {
				costs <- c.FormattedCost
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = b.Close() })
	h.b = b

	h.initialize(t)
	h.open(t, "SELECT id FROM `p.d.big`;\n")
	waitCost(t, costs, "$6.25")

	// The settings EditorPane.ConfigureLSP sends.
	configure := func(symbol string) {
		settings := map[string]any{"default_project": "p", "bigquery_api_enabled": false, "cost_currency_symbol": symbol}
		if err := b.Notify("workspace/didChangeConfiguration", map[string]any{"settings": map[string]any{"bqpls": settings}}); err != nil {
			t.Fatal(err)
		}
	}

	configure("R$")
	waitCost(t, costs, "R$6.25")

	configure("$")
	waitCost(t, costs, "$6.25")
}

// waitCost waits for bqls to publish the document estimate want.
func waitCost(t *testing.T, costs <-chan string, want string) {
	t.Helper()

	deadline := time.After(waitTimeout)

	var seen []string

	for {
		select {
		case c := <-costs:
			if c == want {
				return
			}

			seen = append(seen, c)
		case <-deadline:
			t.Fatalf("no estimate %q; saw %q", want, seen)
		}
	}
}
