package acp

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// message is one JSON-RPC 2.0 line in either direction.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// JSON-RPC and ACP error codes.
const (
	codeMethodNotFound = -32601
	codeAuthRequired   = -32000
)

func (m *message) isResponse() bool {
	return m.Method == "" && len(m.ID) > 0 && (m.Result != nil || m.Error != nil)
}

func (m *message) isRequest() bool { return m.Method != "" && len(m.ID) > 0 }

// ourID parses a response ID as one of the integers bqui sends.
func ourID(raw json.RawMessage) (int64, bool) {
	id, err := strconv.ParseInt(string(raw), 10, 64)

	return id, err == nil
}

// ContentBlock is one part of a prompt.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

// Text returns a text content block.
func Text(s string) ContentBlock { return ContentBlock{Type: "text", Text: s} }

type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
	ClientInfo         *implementation    `json:"clientInfo,omitempty"`
}

type clientCapabilities struct {
	FS       fsCapabilities `json:"fs"`
	Terminal bool           `json:"terminal"`
}

type fsCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type initializeResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities"`
		Meta                json.RawMessage            `json:"_meta"`
	} `json:"agentCapabilities"`
	AgentInfo   *implementation `json:"agentInfo"`
	AuthMethods []AuthMethod    `json:"authMethods"`
}

// AuthMethod is a login method the agent describes in initialize.
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// MCPServer is a stdio MCP server advertised to the agent in session/new.
type MCPServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []EnvVar `json:"env"`
}

// EnvVar is one environment variable in MCPServer.Env (ACP v1).
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type newSessionParams struct {
	Cwd          string         `json:"cwd"`
	MCPServers   []MCPServer    `json:"mcpServers"`
	SystemPrompt *systemPrompt  `json:"systemPrompt,omitempty"`
	Meta         map[string]any `json:"_meta,omitempty"`
}

// systemPrompt is session/new's systemPrompt, which the agent appends to
// its own instructions. Only an agent that advertises the systemPrompt
// session capability gets one (codex-acp 2.13).
type systemPrompt struct {
	Mode    string         `json:"mode"` // always "append"
	Content []ContentBlock `json:"content"`
}

type newSessionResult struct {
	SessionID string `json:"sessionId"`
	Models    *struct {
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name"`
		} `json:"availableModels"`
		CurrentModelID string `json:"currentModelId"`
	} `json:"models"`
	ConfigOptions []configOption `json:"configOptions"`
}

// configOption is a session setting the agent offers. Options holds plain
// values or groups of them.
type configOption struct {
	ID           string           `json:"id"`
	Category     string           `json:"category"`
	CurrentValue json.RawMessage  `json:"currentValue"`
	Options      []configOptValue `json:"options"`
}

type configOptValue struct {
	Value   json.RawMessage  `json:"value"`
	Name    string           `json:"name"`
	Options []configOptValue `json:"options"` // a group
	// Meta is Kiro's description of a model choice (kiro-cli 3.8.2,
	// buildModelConfigOption): the effort levels the model accepts and
	// its default one.
	Meta struct {
		Kiro struct {
			EffortLevels       []string `json:"effortLevels"`
			DefaultEffortLevel string   `json:"defaultEffortLevel"`
		} `json:"kiro"`
	} `json:"_meta"`
}

func (o configOption) values() []Model {
	var out []Model

	var walk func([]configOptValue)

	walk = func(vs []configOptValue) {
		for _, v := range vs {
			if len(v.Options) > 0 {
				walk(v.Options)

				continue
			}

			var s string
			if json.Unmarshal(v.Value, &s) == nil {
				k := v.Meta.Kiro
				out = append(out, Model{ID: s, Name: v.Name, Efforts: k.EffortLevels, DefaultEffort: k.DefaultEffortLevel})
			}
		}
	}
	walk(o.Options)

	return out
}

type promptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

type promptResult struct {
	StopReason string `json:"stopReason"`
	Usage      *Usage `json:"usage"`
}

// Usage is the token count an agent reports for a turn; Kiro reports none.
type Usage struct {
	InputTokens      int `json:"inputTokens"`
	OutputTokens     int `json:"outputTokens"`
	CachedReadTokens int `json:"cachedReadTokens"`
	TotalTokens      int `json:"totalTokens"`
}

type toolMeta struct {
	Kiro struct {
		ServerName string `json:"serverName"`
		ToolName   string `json:"toolName"`
	} `json:"kiro"`
}

// ToolEvent describes a tool_call or tool_call_update notification during a turn.
type ToolEvent struct {
	Kind       string // "tool_call" or "tool_call_update"
	ToolCallID string
	Name       string
	Title      string
	Status     string // "pending", "in_progress", "completed", "failed"
	ServerName string
	RawInput   json.RawMessage
}

// PermissionRequest describes a session/request_permission call from the agent.
type PermissionRequest struct {
	SessionID  string
	ToolCallID string
	ToolName   string // toolCall.name (e.g. "mcp_bqui_describe_table") or _meta.kiro.toolName
	Title      string // toolCall.title (e.g. "@bqui/describe_table")
	ServerName string // _meta.kiro.serverName
	RawInput   json.RawMessage
	// Kind, Content and Locations are toolCall's own: what the request
	// would do, beyond the call its toolCallId names.
	Kind      string
	Content   json.RawMessage
	Locations json.RawMessage
}

type sessionNotification struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		SessionUpdate string `json:"sessionUpdate"`
		Content       struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		// ConfigOptions are the session's options in a config_option_update.
		ConfigOptions json.RawMessage `json:"configOptions"`
		// Tool call fields for tool_call and tool_call_update.
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		Status     string          `json:"status"`
		RawInput   json.RawMessage `json:"rawInput"`
		Meta       toolMeta        `json:"_meta"`
	} `json:"update"`
}

func (n sessionNotification) toolEvent() ToolEvent {
	u := n.Update
	name, server, input := u.Name, u.Meta.Kiro.ServerName, u.RawInput
	if name == "" {
		name = u.Meta.Kiro.ToolName
	}

	if name == "" && server == "" {
		if s, tool, args, ok := mcpCall(u.Title, u.RawInput); ok {
			server, name, input = s, tool, args
		}
	}

	return ToolEvent{
		Kind:       u.SessionUpdate,
		ToolCallID: u.ToolCallID,
		Name:       name,
		Title:      u.Title,
		Status:     u.Status,
		ServerName: server,
		RawInput:   input,
	}
}

// mcpCall reads an MCP tool call as codex-acp reports it: rawInput
// {"server":"bqui","tool":"describe_table","arguments":{...}} under the
// title "bqui: describe_table". The two must agree, and rawInput holds
// only the keys server, tool and arguments: a tool's own input with
// server and tool added (a shell command's, say) is not an MCP call. args
// are the tool's own arguments, as other agents give them in rawInput.
func mcpCall(title string, raw json.RawMessage) (server, tool string, args json.RawMessage, ok bool) {
	var in struct {
		Server    string          `json:"server"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	if dec.Decode(&in) != nil || dec.More() || in.Server == "" || in.Tool == "" || title != in.Server+": "+in.Tool {
		return "", "", nil, false
	}

	return in.Server, in.Tool, in.Arguments, true
}

func (e ToolEvent) permissionRequest(sessionID string) PermissionRequest {
	return PermissionRequest{
		SessionID:  sessionID,
		ToolCallID: e.ToolCallID,
		ToolName:   e.Name,
		Title:      e.Title,
		ServerName: e.ServerName,
		RawInput:   e.RawInput,
	}
}

// sessionUpdateKinds are the session/update kinds of ACP v1 and the ones
// the probed CLIs send. Any other kind counts as an unknown message.
var sessionUpdateKinds = map[string]bool{
	"user_message_chunk":        true,
	"agent_message_chunk":       true,
	"agent_thought_chunk":       true,
	"tool_call":                 true,
	"tool_call_update":          true,
	"plan":                      true,
	"available_commands_update": true,
	"current_mode_update":       true,
	"config_option_update":      true,
	"session_info_update":       true,
	"usage_update":              true,
}

type permissionParams struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string          `json:"toolCallId"`
		Name       string          `json:"name"`
		Title      string          `json:"title"`
		RawInput   json.RawMessage `json:"rawInput"`
		Kind       string          `json:"kind"`
		Content    json.RawMessage `json:"content"`
		Locations  json.RawMessage `json:"locations"`
		Meta       toolMeta        `json:"_meta"`
	} `json:"toolCall"`
	Meta    toolMeta `json:"_meta"`
	Options []struct {
		OptionID string `json:"optionId"`
		Kind     string `json:"kind"`
	} `json:"options"`
}

func (p permissionParams) request() PermissionRequest {
	name := p.ToolCall.Name
	if name == "" {
		name = p.ToolCall.Meta.Kiro.ToolName
	}

	if name == "" {
		name = p.Meta.Kiro.ToolName
	}

	server := p.ToolCall.Meta.Kiro.ServerName
	if server == "" {
		server = p.Meta.Kiro.ServerName
	}

	return PermissionRequest{
		SessionID:  p.SessionID,
		ToolCallID: p.ToolCall.ToolCallID,
		ToolName:   name,
		Title:      p.ToolCall.Title,
		ServerName: server,
		RawInput:   p.ToolCall.RawInput,
		Kind:       p.ToolCall.Kind,
		Content:    p.ToolCall.Content,
		Locations:  p.ToolCall.Locations,
	}
}

type permissionOutcome struct {
	Outcome struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId,omitempty"`
	} `json:"outcome"`
}

// approval picks the allow_once option; when the agent did not offer one,
// ok is false and the caller refuses instead of widening to allow_always.
func approval(p permissionParams) (permissionOutcome, bool) {
	for _, o := range p.Options {
		if o.Kind == "allow_once" {
			var out permissionOutcome

			out.Outcome.Outcome = "selected"
			out.Outcome.OptionID = o.OptionID

			return out, true
		}
	}

	return refusal(p), false
}

// refusal picks the reject_once option, else reject_always, else the
// cancelled outcome, which every agent must accept.
func refusal(p permissionParams) permissionOutcome {
	var out permissionOutcome

	out.Outcome.Outcome = "cancelled"

	for _, kind := range []string{"reject_once", "reject_always"} {
		for _, o := range p.Options {
			if o.Kind == kind {
				out.Outcome.Outcome = "selected"
				out.Outcome.OptionID = o.OptionID

				return out
			}
		}
	}

	return out
}
