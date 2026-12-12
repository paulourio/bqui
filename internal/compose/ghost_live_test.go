//go:build live

package compose

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"
)

// TestLiveGhost sends ghost-text requests through the real Compose agent
// on this machine and logs each suggestion with its latency:
//
//	go test -tags live -run TestLiveGhost -v ./internal/compose/
//
// BQUI_LIVE_AGENT picks the profile (kiro by default) and
// BQUI_LIVE_EFFORT overrides its effort level. Each request spends
// agent credits.
func TestLiveGhost(t *testing.T) {
	agent := os.Getenv("BQUI_LIVE_AGENT")
	if agent == "" {
		agent = "kiro"
	}

	set := DefaultSettings()
	set.Agent = agent

	if e := os.Getenv("BQUI_LIVE_EFFORT"); e != "" {
		set.Agents = map[string]AgentSettings{agent: {Effort: e}}
	}

	// BQUI_LIVE_DIR reuses a folder that holds the agent's login, such as
	// the app's own ~/Library/Caches/bqui/compose.
	dir := os.Getenv("BQUI_LIVE_DIR")
	if dir == "" {
		dir = filepath.Join(t.TempDir(), "compose")
	}
	// Debug logs each raw reply ("compose: ghost reply").
	svc := NewService(ServiceOptions{Dir: dir, Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	svc.Configure(set, "")
	t.Cleanup(svc.Stop)

	if _, _, err := svc.Resolve(t.Context(), ""); err != nil {
		t.Skipf("no %s here: %v", agent, err)
	}

	tables := RenderTables(lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
		{Ref: "proj.shop.orders", Role: "read", Statement: 0, Meta: &lsp.TableMetaInfo{
			Type:         "TABLE",
			Partitioning: &lsp.TablePartitioningInfo{Kind: "time", Type: "DAY", Field: "order_ts"}, RequirePartitionFilter: true,
			Columns: []lsp.TableColumnInfo{
				{Name: "order_id", Type: "STRING", Mode: "REQUIRED"},
				{Name: "customer_id", Type: "STRING"},
				{Name: "order_ts", Type: "TIMESTAMP", Mode: "REQUIRED"},
				{Name: "store_id", Type: "INT64"},
				{Name: "net_amt", Type: "NUMERIC", Description: "order total after discounts"},
			},
		}},
		{Ref: "proj.shop.customers", Role: "read", Statement: 0, Meta: &lsp.TableMetaInfo{
			Type: "TABLE",
			Columns: []lsp.TableColumnInfo{
				{Name: "customer_id", Type: "STRING", Mode: "REQUIRED"},
				{Name: "customer_nm", Type: "STRING"},
				{Name: "country_cd", Type: "STRING"},
			},
		}},
	}}, 0, nil)

	cases := []struct {
		name string
		r    GhostRequest
	}{
		{"select list", GhostRequest{Before: "SELECT o.order_id, ", After: "\n", Tables: tables}},
		{"join at line end", GhostRequest{
			Before: "SELECT o.order_id, c.customer_nm\n  FROM `proj.shop.orders` AS o", After: "\n WHERE o.order_ts >= '2026-03-01';\n", Tables: tables,
		}},
		{"empty line after GROUP BY", GhostRequest{
			Before: "SELECT o.customer_id, COUNT(*) AS order_qty\n  FROM `proj.shop.orders` AS o\n WHERE o.order_ts >= '2026-03-01'\n GROUP BY o.customer_id\n",
			After:  "", Tables: tables,
		}},
		{"temp table", GhostRequest{
			Before: "SELECT s.", After: "\n  FROM stage AS s;\n", Tables: tables,
			Temps: "CREATE TEMP TABLE stage AS\nSELECT customer_id, SUM(net_amt) AS total_net_amt, COUNT(*) AS order_qty\n  FROM `proj.shop.orders`\n WHERE order_ts >= '2026-03-01'\n GROUP BY customer_id;\n",
		}},
		{"open CASE", GhostRequest{
			Before: "SELECT o.order_id,\n       CASE WHEN o.net_amt > 100 THEN 'high'\n", After: "\n  FROM `proj.shop.orders` AS o\n WHERE o.order_ts >= '2026-03-01';\n", Tables: tables,
		}},
	}

	g := NewGhost(svc)

	for i, c := range cases {
		limit := GhostTimeout
		if i == 0 {
			limit = 90 * time.Second // the CLI starts cold
		}

		// As ⌃\ asks: for alternatives.
		c.r.Alternatives = GhostAlternatives

		ctx, cancel := context.WithTimeout(t.Context(), limit)
		start := time.Now()
		got := g.Complete(ctx, c.r, true)

		cancel()

		t.Logf("%s: %s, problem %q, %d suggestions:\n%s", c.name, time.Since(start).Round(time.Millisecond), got.Problem,
			len(got.Texts), strings.Join(got.Texts, "\n-----\n"))

		if got.Problem != "" {
			t.Errorf("%s: %s", c.name, got.Problem)
		}

		if len(got.Texts) == 0 {
			t.Errorf("%s: no suggestions", c.name)
		}
	}

	// A keystroke cancels a request; the next one waits for Kiro to end
	// the cancelled turn.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan GhostResult, 1)

	go func() { done <- g.Complete(ctx, GhostRequest{Before: "SELECT o.store_id, ", Tables: tables}, true) }()

	time.Sleep(500 * time.Millisecond)
	cancel()
	<-done

	start := time.Now()
	got := g.Complete(t.Context(), GhostRequest{Before: "SELECT o.customer_id, ", After: "\n", Tables: tables}, true)
	t.Logf("after a cancel: %s, problem %q, suggestion:\n%s", time.Since(start).Round(time.Millisecond), got.Problem, first(got))

	if strings.TrimSpace(first(got)) == "" {
		t.Error("no suggestion after a cancel")
	}
}
