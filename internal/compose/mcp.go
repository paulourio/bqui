package compose

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

// MCP transport constants (docs/compose.md, Agent tools).
const (
	MCPServerName = "bqui"
	MCPFlag       = "--compose-mcp"
	EnvMCPSock    = "BQUI_COMPOSE_SOCK"
	EnvMCPToken   = "BQUI_COMPOSE_TOKEN" //nolint:gosec // environment variable name, not a credential

	mcpDefaultProtocol = "2024-11-05"
	maxMCPLineBytes    = 256 << 10
	maxIPCLineBytes    = 64 << 10
	ipcDialTimeout     = 5 * time.Second
	ipcIOTimeout       = 10 * time.Second
)

type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type ipcRequest struct {
	Token     string          `json:"token"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type ipcResponse struct {
	Text    string `json:"text"`
	IsError bool   `json:"isError,omitempty"`
}

// RunMCP runs the stdio MCP helper process (`bqui --compose-mcp`). It speaks
// MCP JSON-RPC 2.0 over stdin/stdout and forwards tools/call requests to the
// parent bqui process over the authenticated Unix socket named in
// BQUI_COMPOSE_SOCK / BQUI_COMPOSE_TOKEN.
func RunMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compose-mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	sockFlag := fs.String("sock", os.Getenv(EnvMCPSock), "bqui compose tool socket path")
	tokenFlag := fs.String("token", os.Getenv(EnvMCPToken), "bqui compose tool auth token")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	sock, token := strings.TrimSpace(*sockFlag), strings.TrimSpace(*tokenFlag)
	if sock == "" || token == "" {
		fmt.Fprintln(stderr, "compose-mcp: missing socket or token")

		return 2
	}

	sc := bufio.NewScanner(stdin)
	sc.Buffer(make([]byte, 0, 16<<10), maxMCPLineBytes)

	writeMsg := func(m mcpMessage) bool {
		m.JSONRPC = "2.0"

		b, err := json.Marshal(m)
		if err != nil {
			return false
		}

		_, err = stdout.Write(append(b, '\n'))

		return err == nil
	}

	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}

		var m mcpMessage
		if err := json.Unmarshal(line, &m); err != nil {
			if !writeMsg(mcpMessage{Error: &mcpRPCError{Code: -32700, Message: "parse error"}}) {
				return 1
			}

			continue
		}

		if len(m.ID) == 0 {
			continue // notifications (notifications/initialized, notifications/cancelled, etc.)
		}

		resp := handleMCPRequest(sock, token, m)
		resp.ID = m.ID

		if !writeMsg(resp) {
			return 1
		}
	}

	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			err = fmt.Errorf("a message is over the %d KiB limit: %w", maxMCPLineBytes>>10, err)
		}

		fmt.Fprintln(stderr, "compose-mcp:", err)

		return 1
	}

	return 0
}

func handleMCPRequest(sock, token string, m mcpMessage) mcpMessage {
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)

		pv := p.ProtocolVersion
		if pv == "" {
			pv = mcpDefaultProtocol
		}

		return mcpMessage{Result: map[string]any{
			"protocolVersion": pv,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": MCPServerName, "version": "1"},
		}}
	case "ping":
		return mcpMessage{Result: map[string]any{}}
	case "tools/list":
		return mcpMessage{Result: map[string]any{"tools": mcpToolDefinitions()}}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
			return mcpMessage{Error: &mcpRPCError{Code: -32602, Message: "invalid tools/call params"}}
		}

		res, err := callToolSocket(sock, ipcRequest{Token: token, Name: p.Name, Arguments: p.Arguments})
		if err != nil {
			return mcpMessage{Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": "tool error: " + err.Error()}},
				"isError": true,
			}}
		}

		return mcpMessage{Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": res.Text}},
			"isError": res.IsError,
		}}
	default:
		return mcpMessage{Error: &mcpRPCError{Code: -32601, Message: "method not found: " + m.Method}}
	}
}

func mcpToolDefinitions() []map[string]any {
	ro := map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   false,
	}

	return []map[string]any{
		{
			"name":        "describe_table",
			"description": "Return a BigQuery table or view's schema, partitioning, clustering, and column descriptions in DDL-like text. Read-only; does not run a query.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"table": map[string]any{
						"type":        "string",
						"description": "Dotted table path (project.dataset.table or dataset.table).",
					},
				},
				"required": []string{"table"},
			},
			"annotations": ro,
		},
		{
			"name":        "search_tables",
			"description": "Search tables and cached column names already in bqui's local catalog cache and loaded Explorer datasets. Read-only; returns up to 30 matches without remote listing calls.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"words": map[string]any{
						"type":        "string",
						"description": "Space-separated words to match against table paths and cached column names.",
					},
				},
				"required": []string{"words"},
			},
			"annotations": ro,
		},
	}
}

func callToolSocket(sock string, req ipcRequest) (ipcResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ipcDialTimeout)
	defer cancel()

	var d net.Dialer

	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return ipcResponse{}, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(ipcIOTimeout))

	b, err := json.Marshal(req)
	if err != nil {
		return ipcResponse{}, err
	}

	if _, err := conn.Write(append(b, '\n')); err != nil {
		return ipcResponse{}, err
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 16<<10), maxIPCLineBytes)

	if !sc.Scan() {
		if errors.Is(sc.Err(), bufio.ErrTooLong) {
			return ipcResponse{}, fmt.Errorf("the reply is over the %d KiB limit: %w", maxIPCLineBytes>>10, sc.Err())
		}

		if sc.Err() != nil {
			return ipcResponse{}, sc.Err()
		}

		return ipcResponse{}, errors.New("connection closed")
	}

	var resp ipcResponse
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return ipcResponse{}, err
	}

	return resp, nil
}
