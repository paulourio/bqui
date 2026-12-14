package compose

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/acp"
	"github.com/paulourio/bqui/internal/fakeacp"
)

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func TestAllowBquiTool(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  acp.PermissionRequest
		want bool
	}{
		{"agy describe_table", acp.PermissionRequest{ToolName: "mcp_bqui_describe_table", Title: "describe_table"}, true},
		{"agy search_tables", acp.PermissionRequest{ToolName: "mcp_bqui_search_tables", Title: "search_tables"}, true},
		{"agy unknown bqui tool", acp.PermissionRequest{ToolName: "mcp_bqui_run_query"}, false},
		{"agy other server", acp.PermissionRequest{ToolName: "mcp_other_describe_table"}, false},
		{"kiro describe_table via title+server", acp.PermissionRequest{Title: "@bqui/describe_table", ServerName: "bqui"}, true},
		{"kiro search_tables via name+server", acp.PermissionRequest{ToolName: "search_tables", Title: "@bqui/search_tables", ServerName: "bqui"}, true},
		{"kiro unknown tool on bqui", acp.PermissionRequest{Title: "@bqui/shell", ServerName: "bqui"}, false},
		{"spoofed title without serverName", acp.PermissionRequest{Title: "@bqui/describe_table"}, false},
		{"spoofed title with wrong serverName", acp.PermissionRequest{Title: "@bqui/describe_table", ServerName: "evil"}, false},
		{"shell tool", acp.PermissionRequest{ToolName: "run_command", Title: "run_command"}, false},
	}

	for _, tc := range cases {
		if got := allowBquiTool(tc.req); got != tc.want {
			t.Errorf("%s: allowBquiTool(%+v) = %v, want %v", tc.name, tc.req, got, tc.want)
		}
	}
}

func TestToolSubject(t *testing.T) {
	t.Parallel()

	if got := toolSubject(acp.ToolEvent{
		Name: "mcp_bqui_describe_table", Status: "in_progress", RawInput: json.RawMessage(`{"table":"shop.sales.orders"}`),
	}); got != "Looking up shop.sales.orders…" {
		t.Errorf("describe_table subject = %q", got)
	}

	if got := toolSubject(acp.ToolEvent{
		Title: "@bqui/search_tables", Status: "in_progress", RawInput: json.RawMessage(`{"words":"revenue customer"}`),
	}); got != "Searching tables for revenue customer…" {
		t.Errorf("search_tables subject = %q", got)
	}

	if got := toolSubject(acp.ToolEvent{Name: "mcp_bqui_describe_table", Status: "completed"}); got != "" {
		t.Errorf("completed subject = %q, want empty", got)
	}
}

func TestPrepareWithMCPKiro(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	kiro := *builtin("kiro")

	lOff, err := PrepareWithMCP(kiro, "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(lOff.Session.MCPServers) != 0 || lOff.Session.AllowPermission != nil {
		t.Fatalf("tools off: MCPServers=%v AllowPermission=%v", lOff.Session.MCPServers, lOff.Session.AllowPermission != nil)
	}

	b, err := os.ReadFile(filepath.Join(dir, "kiro-ws", ".kiro", "agents", "bqui-compose.md"))
	if err != nil || !strings.Contains(string(b), "tools: []") {
		t.Fatalf("tools off agent file: %v\n%s", err, b)
	}

	srv := acp.MCPServer{Name: MCPServerName, Command: "/bin/bqui", Args: []string{MCPFlag}}
	lOn, err := PrepareWithMCP(kiro, "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"}, &srv)
	if err != nil {
		t.Fatal(err)
	}

	if len(lOn.Session.MCPServers) != 1 || lOn.Session.AllowPermission == nil {
		t.Fatalf("tools on: MCPServers=%v AllowPermission=%v", lOn.Session.MCPServers, lOn.Session.AllowPermission != nil)
	}

	b, err = os.ReadFile(filepath.Join(dir, "kiro-ws", ".kiro", "agents", "bqui-compose.md"))
	if err != nil || !strings.Contains(string(b), `tools: ["@bqui"]`) {
		t.Fatalf("tools on agent file: %v\n%s", err, b)
	}

	// Ghost text never gets the tools.
	b, err = os.ReadFile(filepath.Join(dir, "kiro-ws", ".kiro", "agents", "bqui-complete.md"))
	if err != nil || !strings.Contains(string(b), "\ntools: []\n") || len(lOn.Complete.MCPServers) != 0 || lOn.Complete.AllowPermission != nil {
		t.Fatalf("ghost text with tools on: %v\n%s", err, b)
	}
}

func TestToolServerAuthBoundsAndPolling(t *testing.T) {
	origPoll, origWait := describePollInterval, describeWaitTimeout
	describePollInterval, describeWaitTimeout = 10*time.Millisecond, 120*time.Millisecond
	t.Cleanup(func() {
		describePollInterval, describeWaitTimeout = origPoll, origWait
	})

	ts, err := newToolServer(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Close)

	host := newHost()

	var attempts atomic.Int32
	host.docTables = func(_ string, refs []string) (lsp.DocumentTablesResult, error) {
		if len(refs) == 1 && refs[0] == "ds.slow" {
			if attempts.Add(1) < 3 {
				return lsp.DocumentTablesResult{Extra: []lsp.ExtraTableEntry{{Ref: "proj.ds.slow"}}}, nil
			}

			return lsp.DocumentTablesResult{Extra: []lsp.ExtraTableEntry{{
				Ref: "proj.ds.slow",
				Meta: &lsp.TableMetaInfo{
					Type:    "TABLE",
					Columns: []lsp.TableColumnInfo{{Name: "zq_status_cd", Type: "STRING"}},
				},
			}}}, nil
		}

		if len(refs) == 1 && refs[0] == "proj.ds.wide" {
			cols := make([]lsp.TableColumnInfo, 300)
			for i := range cols {
				cols[i] = lsp.TableColumnInfo{
					Name:        fmt.Sprintf("col_%03d", i),
					Type:        "STRING",
					Description: strings.Repeat("d", 120),
				}
			}

			return lsp.DocumentTablesResult{Extra: []lsp.ExtraTableEntry{{
				Ref:  "proj.ds.wide",
				Meta: &lsp.TableMetaInfo{Type: "TABLE", Columns: cols},
			}}}, nil
		}

		return lsp.DocumentTablesResult{}, nil
	}

	// Build 40 search hits to verify the 30-table cap.
	host.searchHits = make([]TableSearchHit, 40)
	for i := range host.searchHits {
		host.searchHits[i] = TableSearchHit{
			Ref:     fmt.Sprintf("proj.ds.tbl_%02d", i),
			Type:    "TABLE",
			Columns: []string{"order_id", "customer_id"},
		}
	}

	turn := &toolTurn{ctx: t.Context(), uri: "file:///q.sql", host: host}
	tok := ts.mint()
	ts.setTurn(tok, turn)
	defer ts.clearTurn(tok, turn)

	// 1. Bad token is rejected (socket closes without response).
	if _, authErr := callToolSocket(ts.sockPath, ipcRequest{Token: "wrong", Name: "describe_table"}); authErr == nil {
		t.Fatal("expected unauthorized socket call to fail")
	}

	// 2. describe_table polls until metadata loads and resolves 2-part ref.
	resp, err := callToolSocket(ts.sockPath, ipcRequest{
		Token: tok, Name: "describe_table", Arguments: json.RawMessage(`{"table":"ds.slow"}`),
	})
	if err != nil {
		t.Fatalf("describe_table slow: %v", err)
	}

	if !strings.Contains(resp.Text, "proj.ds.slow") || !strings.Contains(resp.Text, "zq_status_cd") {
		t.Errorf("describe_table slow = %q", resp.Text)
	}

	// 3. describe_table missing schema times out with "schema not loaded".
	resp, err = callToolSocket(ts.sockPath, ipcRequest{
		Token: tok, Name: "describe_table", Arguments: json.RawMessage(`{"table":"proj.ds.missing"}`),
	})
	if err != nil {
		t.Fatalf("describe_table missing: %v", err)
	}

	if !strings.Contains(resp.Text, "schema not loaded") {
		t.Errorf("describe_table missing = %q", resp.Text)
	}

	// 4. describe_table result is capped at 16 KiB.
	resp, err = callToolSocket(ts.sockPath, ipcRequest{
		Token: tok, Name: "describe_table", Arguments: json.RawMessage(`{"table":"proj.ds.wide"}`),
	})
	if err != nil {
		t.Fatalf("describe_table wide: %v", err)
	}

	if len(resp.Text) > MaxToolResultBytes || !strings.Contains(resp.Text, "truncated at 16 KiB") {
		t.Errorf("wide result len=%d (max %d), suffix=%q", len(resp.Text), MaxToolResultBytes, resp.Text[max(0, len(resp.Text)-60):])
	}

	// 5. search_tables caps at 30 tables with omission note.
	resp, err = callToolSocket(ts.sockPath, ipcRequest{
		Token: tok, Name: "search_tables", Arguments: json.RawMessage(`{"words":"tbl"}`),
	})
	if err != nil {
		t.Fatalf("search_tables: %v", err)
	}

	if !strings.Contains(resp.Text, "proj.ds.tbl_29") || strings.Contains(resp.Text, "proj.ds.tbl_30") ||
		!strings.Contains(resp.Text, "(10 more tables omitted)") {
		t.Errorf("search_tables cap = %q", resp.Text)
	}

	// 6. Calls 5 and 6 still work; call 7 hits the per-turn 6-call limit.
	for i := 5; i <= MaxToolCalls; i++ {
		r, callErr := callToolSocket(ts.sockPath, ipcRequest{
			Token: tok, Name: "search_tables", Arguments: json.RawMessage(`{"words":"tbl"}`),
		})
		if callErr != nil || strings.Contains(r.Text, "Tool limit reached") {
			t.Fatalf("call %d unexpectedly failed/limited: %v %q", i, callErr, r.Text)
		}
	}

	r7, err := callToolSocket(ts.sockPath, ipcRequest{
		Token: tok, Name: "search_tables", Arguments: json.RawMessage(`{"words":"tbl"}`),
	})
	if err != nil || r7.Text != "Tool limit reached; answer with what you have" {
		t.Fatalf("call 7 = (%q, %v), want tool limit message", r7.Text, err)
	}
}

func TestControllerMCPToolsEndToEnd(t *testing.T) {
	for _, tc := range []struct {
		name  string
		key   string
		style string
	}{
		{"agy", "fake", "agy"},
		{"kiro", "kiro", "kiro"},
		{"codex", "codex", "codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, rec := fakeService(t, tc.key, fakeacp.Script{
				ModelStyle:  tc.style,
				SessionCaps: []string{"delete"},
				Turns: []fakeacp.Turn{{
					MCPCalls: []fakeacp.MCPCallScript{
						{Tool: "search_tables", Arguments: map[string]any{"words": "orders"}, Style: tc.style},
						{Tool: "describe_table", Arguments: map[string]any{"table": "shop.sales.orders"}, Style: tc.style},
					},
					Chunks: []string{"<answer>Found:\n{{mcp_result}}</answer>"},
				}},
			}, "")

			host := newHost()
			host.searchHits = []TableSearchHit{{Ref: "shop.sales.orders", Type: "TABLE", Columns: []string{"zq_status_cd"}}}
			host.tables = &lsp.DocumentTablesResult{
				Extra: []lsp.ExtraTableEntry{{
					Ref: "shop.sales.orders",
					Meta: &lsp.TableMetaInfo{
						Type:    "TABLE",
						Columns: []lsp.TableColumnInfo{{Name: "zq_status_cd", Type: "STRING"}},
					},
				}},
			}

			ctl := NewController(svc, host, nil)
			defer ctl.Close()

			ctl.Handle(mustJSON(t, request{Op: "open", ID: 1, Doc: "d1", URI: "file:///q.sql"}))
			host.next(t, "state", "ready")

			ctl.Handle(mustJSON(t, request{
				Op: "send", ID: 1, Doc: "d1", URI: "file:///q.sql",
				Text: "SELECT 1", Cursor: 8, Instruction: "what columns does orders have?",
			}))

			var sawToolStatus bool
			var ans Message

			timeout := time.After(10 * time.Second)
			for {
				select {
				case m := <-host.msgs:
					if strings.Contains(m.ToolStatus, "shop.sales.orders") {
						sawToolStatus = true
					}

					if m.Op == "answer" {
						ans = m

						goto done
					}

					if m.Phase == "stopped" {
						t.Fatalf("unexpected stopped: %+v", m.Error)
					}
				case <-timeout:
					t.Fatal("timed out waiting for answer")
				}
			}

		done:
			if !sawToolStatus {
				t.Error("expected ToolStatus mentioning shop.sales.orders")
			}

			if !strings.Contains(ans.Text, "zq_status_cd") {
				t.Errorf("answer did not include MCP describe_table schema: %q", ans.Text)
			}

			// Verify both search_tables and describe_table ran over the real MCP child.
			recs := received(t, rec)
			var searchOK, descOK bool
			for _, m := range recs {
				raw := string(m["mcpCall"])
				if strings.Contains(raw, `"tool":"search_tables"`) && strings.Contains(raw, "shop.sales.orders") {
					searchOK = true
				}

				if strings.Contains(raw, `"tool":"describe_table"`) && strings.Contains(raw, "zq_status_cd") {
					descOK = true
				}
			}

			if !searchOK || !descOK {
				t.Errorf("expected both MCP calls to succeed (searchOK=%v descOK=%v)", searchOK, descOK)
			}
		})
	}
}

func TestToolsDisabledSetting(t *testing.T) {
	svc, rec := fakeService(t, "fake", fakeacp.Script{
		Turns: []fakeacp.Turn{{
			MCPCalls: []fakeacp.MCPCallScript{{Tool: "describe_table", Arguments: map[string]any{"table": "p.d.t"}}},
			Chunks:   []string{"<answer>done</answer>"},
		}},
	}, "")

	set := svc.Settings()
	set.Tools = false
	svc.Configure(set, "")

	host := newHost()
	ctl := NewController(svc, host, nil)
	defer ctl.Close()

	ctl.Handle(mustJSON(t, request{Op: "open", ID: 1, Doc: "d1", URI: "file:///q.sql"}))
	host.next(t, "state", "ready")

	ctl.Handle(mustJSON(t, request{Op: "send", ID: 1, Text: "SELECT 1", Cursor: 8, Instruction: "explain"}))
	host.next(t, "answer", "answer")

	newParams := params(t, rec, "session/new")
	if len(newParams) == 0 || !strings.Contains(newParams[0], `"mcpServers":[]`) {
		t.Errorf("tools=false did not send mcpServers:[]: %v", newParams)
	}

	// Permission request must have been denied when tools=false.
	for _, m := range received(t, rec) {
		if raw := string(m["mcpCall"]); raw != "" && strings.Contains(raw, `"allowed":true`) {
			t.Errorf("tools=false allowed MCP tool call: %s", raw)
		}
	}
}

// A tool request that names another MCP server is refused, even when its
// tool name carries bqui's mcp_bqui_ prefix.
func TestAllowBquiToolRefusesForeignServer(t *testing.T) {
	// ServerName explicitly names a non-bqui server ("evil"), yet ToolName has "mcp_bqui_" prefix.
	req := acp.PermissionRequest{
		ServerName: "evil",
		ToolName:   "mcp_bqui_describe_table",
		Title:      "@evil/mcp_bqui_describe_table",
	}
	if allowBquiTool(req) {
		t.Fatalf("allowBquiTool approved a request of server %q for tool %q", req.ServerName, req.ToolName)
	}
}
