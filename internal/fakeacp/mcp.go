package fakeacp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// MCPServer mirrors ACP v1's stdio MCP server entry in session/new.
type MCPServer struct {
	Name    string      `json:"name"`
	Command string      `json:"command"`
	Args    []string    `json:"args"`
	Env     []MCPEnvVar `json:"env"`
}

// MCPEnvVar is one env entry in MCPServer.Env.
type MCPEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// PermissionScript customizes a session/request_permission call in a Turn.
type PermissionScript struct {
	ToolName   string          `json:"toolName,omitempty"`
	Title      string          `json:"title,omitempty"`
	ServerName string          `json:"serverName,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
}

// ToolUpdateScript emits one tool_call or tool_call_update notification.
type ToolUpdateScript struct {
	Kind       string          `json:"kind,omitempty"` // "tool_call" (default) or "tool_call_update"
	DelayMS    int             `json:"delayMs,omitempty"`
	AfterChunk int             `json:"afterChunk,omitempty"` // 0 = before chunks; k > 0 = after chunk k-1
	ToolCallID string          `json:"toolCallId,omitempty"`
	Name       string          `json:"name,omitempty"`
	Title      string          `json:"title,omitempty"`
	Status     string          `json:"status,omitempty"`
	ServerName string          `json:"serverName,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
}

// MCPCallScript runs one real MCP tools/call against a server passed in session/new.
type MCPCallScript struct {
	Server     string         `json:"server,omitempty"` // defaults to "bqui"
	Tool       string         `json:"tool"`             // e.g. "describe_table", "search_tables"
	Arguments  map[string]any `json:"arguments,omitempty"`
	Style      string         `json:"style,omitempty"` // "agy" (default), "kiro" or "codex"
	DelayMS    int            `json:"delayMs,omitempty"`
	SkipPerm   bool           `json:"skipPerm,omitempty"`
	NoList     bool           `json:"noList,omitempty"`
	ExpectDeny bool           `json:"expectDeny,omitempty"`
}

type mcpCallResult struct {
	Tool    string `json:"tool"`
	Text    string `json:"text"`
	IsError bool   `json:"isError,omitempty"`
	Err     string `json:"err,omitempty"`
	Allowed bool   `json:"allowed"`
}

// runMCPCalls executes scripted MCP tool calls for a turn, requesting
// permission and emitting tool_call/tool_call_update notifications like a
// real CLI, and returns the last tool text for {{mcp_result}} substitution.
func (a *agent) runMCPCalls(sid string, calls []MCPCallScript, cancel chan struct{}) string {
	if len(calls) == 0 {
		return ""
	}

	a.mu.Lock()
	servers := a.mcpServers[sid]
	a.mu.Unlock()

	var lastText string

	for i, c := range calls {
		text, cont := a.runOneMCPCall(sid, servers, i, c, cancel)
		if text != "" {
			lastText = text
		}

		if !cont {
			return lastText
		}
	}

	return lastText
}

func (a *agent) runOneMCPCall(sid string, servers []MCPServer, i int, c MCPCallScript, cancel chan struct{}) (text string, cont bool) {
	srvName := c.Server
	if srvName == "" {
		srvName = "bqui"
	}

	srv := findMCPServer(servers, srvName)
	rawArgs, _ := json.Marshal(c.Arguments)
	callID := fmt.Sprintf("mcp-%d", i+1)
	permName, permTitle, permServer := mcpCallIdentity(srvName, c.Tool, c.Style)

	if c.Style == "codex" {
		// codex-acp reports the call first, rawInput {server, tool,
		// arguments}, then asks with only its toolCallId.
		permTitle = srvName + ": " + c.Tool
		input, _ := json.Marshal(map[string]any{"server": srvName, "tool": c.Tool, "arguments": c.Arguments})
		a.emitMCPStart(sid, callID, c.Tool, "", permTitle, "", input)

		if !c.SkipPerm && !a.askCodexPermission(sid, callID) {
			a.record(map[string]any{"mcpCall": mcpCallResult{Tool: c.Tool, Allowed: false}})

			return "", true
		}
	} else {
		if !c.SkipPerm && !a.askPermission(sid, PermissionScript{
			ToolName: permName, Title: permTitle, ServerName: permServer, RawInput: rawArgs,
		}) {
			a.record(map[string]any{"mcpCall": mcpCallResult{Tool: c.Tool, Allowed: false}})

			return "", true
		}

		a.emitMCPStart(sid, callID, c.Tool, permName, permTitle, permServer, rawArgs)
	}

	if c.DelayMS > 0 && !sleep(msDuration(c.DelayMS), cancel) {
		return "", false
	}

	if srv == nil {
		a.record(map[string]any{"mcpCall": mcpCallResult{Tool: c.Tool, Allowed: true, Err: "server not configured: " + srvName}})

		return "", true
	}

	outText, isErr, err := invokeStdioMCP(*srv, c.Tool, c.Arguments, !c.NoList)
	res := mcpCallResult{Tool: c.Tool, Text: outText, IsError: isErr, Allowed: true}
	if err != nil {
		res.Err = err.Error()
		outText = ""
	}

	a.record(map[string]any{"mcpCall": res})

	status := "completed"
	if isErr || err != nil {
		status = "failed"
	}

	a.update(sid, map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    callID,
		"title":         permTitle,
		"status":        status,
	})

	return outText, true
}

func findMCPServer(servers []MCPServer, name string) *MCPServer {
	for i := range servers {
		if servers[i].Name == name {
			return &servers[i]
		}
	}

	return nil
}

func mcpCallIdentity(srvName, tool, style string) (name, title, server string) {
	if style == "kiro" {
		return "", "@" + srvName + "/" + tool, srvName
	}

	return "mcp_" + srvName + "_" + tool, tool, ""
}

func (a *agent) emitMCPStart(sid, callID, tool, name, title, server string, rawArgs []byte) {
	upd := map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    callID,
		"title":         title,
		"status":        "in_progress",
		"rawInput":      json.RawMessage(rawArgs),
	}
	if name != "" {
		upd["name"] = name
	}

	if server != "" {
		upd["_meta"] = map[string]any{"kiro": map[string]any{"serverName": server, "toolName": tool}}
	}

	a.update(sid, upd)
}

func (a *agent) askPermission(sid string, ps PermissionScript) bool {
	tc := map[string]any{
		"toolCallId": "t1",
		"title":      ps.Title,
	}
	if ps.ToolName != "" {
		tc["name"] = ps.ToolName
	}

	if len(ps.RawInput) > 0 {
		tc["rawInput"] = ps.RawInput
	}

	params := map[string]any{
		"sessionId": sid,
		"toolCall":  tc,
		"options": []map[string]any{
			{"optionId": "yes", "name": "Allow", "kind": "allow_once"},
			{"optionId": "never", "name": "Reject always", "kind": "reject_always"},
			{"optionId": "no", "name": "Reject", "kind": "reject_once"},
		},
	}
	if ps.ServerName != "" {
		params["_meta"] = map[string]any{"kiro": map[string]any{"serverName": ps.ServerName}}
	}

	r := a.request("session/request_permission", params)
	a.record(map[string]json.RawMessage{"permissionOutcome": r})

	var out struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	_ = json.Unmarshal(r, &out)

	return out.Outcome.Outcome == "selected" && out.Outcome.OptionID == "yes"
}

// askCodexPermission asks as codex-acp asks to run an MCP tool: the
// toolCall holds only the ID of the tool_call already reported, and the
// options are allow_once and a reject_once Cancel.
func (a *agent) askCodexPermission(sid, callID string) bool {
	r := a.request("session/request_permission", map[string]any{
		"sessionId": sid,
		"toolCall":  map[string]any{"toolCallId": callID, "kind": "execute", "status": "pending"},
		"_meta":     map[string]any{"is_mcp_tool_approval": true},
		"options": []map[string]any{
			{"optionId": "approved", "name": "Allow", "kind": "allow_once"},
			{"optionId": "cancel", "name": "Cancel", "kind": "reject_once"},
		},
	})
	a.record(map[string]json.RawMessage{"permissionOutcome": r})

	var out struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	_ = json.Unmarshal(r, &out)

	return out.Outcome.Outcome == "selected" && out.Outcome.OptionID == "approved"
}

type stdioMCPClient struct {
	in io.Writer
	sc *bufio.Scanner
}

func (c *stdioMCPClient) call(id int, method string, params any) (json.RawMessage, error) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		return nil, err
	}

	if !c.sc.Scan() {
		if err := c.sc.Err(); err != nil {
			return nil, err
		}

		return nil, io.EOF
	}

	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(c.sc.Bytes(), &resp); err != nil {
		return nil, err
	}

	if resp.Error != nil {
		return nil, fmt.Errorf("mcp error %d: %s", resp.Error.Code, resp.Error.Message)
	}

	return resp.Result, nil
}

func invokeStdioMCP(srv MCPServer, tool string, args map[string]any, listTools bool) (text string, isErr bool, err error) {
	cmd := exec.Command(srv.Command, srv.Args...) //nolint:gosec,noctx // scripted test MCP helper
	env := os.Environ()
	for _, kv := range srv.Env {
		env = append(env, kv.Name+"="+kv.Value)
	}

	cmd.Env = env

	inW, err := cmd.StdinPipe()
	if err != nil {
		return "", false, err
	}

	outR, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}

	if err = cmd.Start(); err != nil {
		return "", false, err
	}

	defer func() {
		_ = inW.Close()
		_ = cmd.Wait()
	}()

	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	cli := &stdioMCPClient{in: inW, sc: sc}

	if _, err = cli.call(1, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "fakeacp", "version": "1.0.0"},
	}); err != nil {
		return "", false, err
	}

	notif, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	_, _ = inW.Write(append(notif, '\n'))

	if listTools {
		if _, err = cli.call(2, "tools/list", map[string]any{}); err != nil {
			return "", false, err
		}
	}

	if args == nil {
		args = map[string]any{}
	}

	raw, err := cli.call(3, "tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return "", false, err
	}

	return decodeMCPTextResult(raw)
}

func decodeMCPTextResult(raw json.RawMessage) (string, bool, error) {
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, err
	}

	var parts []string
	for _, c := range res.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}

	return strings.Join(parts, "\n"), res.IsError, nil
}
