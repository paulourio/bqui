package acp

import (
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

type newSessionParams struct {
	Cwd        string         `json:"cwd"`
	MCPServers []any          `json:"mcpServers"`
	Meta       map[string]any `json:"_meta,omitempty"`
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
	} `json:"update"`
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
	Options   []struct {
		OptionID string `json:"optionId"`
		Kind     string `json:"kind"`
	} `json:"options"`
}

type permissionOutcome struct {
	Outcome struct {
		Outcome  string `json:"outcome"`
		OptionID string `json:"optionId,omitempty"`
	} `json:"outcome"`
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
