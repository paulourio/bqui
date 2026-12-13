package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fakeacp"
)

func TestMCPServersSent(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{"ok"}}}})

	a, err := Start(t.Context(), f.cmd, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)

	// Empty MCPServers encodes as [].
	s0, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil {
		t.Fatal(err)
	}
	defer s0.Close(context.WithoutCancel(t.Context()))

	// Configured MCPServers encodes name, command, args and env.
	s1, err := a.NewSession(t.Context(), SessionParams{
		Cwd: f.cmd.Dir,
		MCPServers: []MCPServer{{
			Name:    "bqui",
			Command: "/usr/local/bin/bqui",
			Args:    []string{"--compose-mcp"},
			Env:     []EnvVar{{Name: "BQUI_COMPOSE_TOKEN", Value: "tok"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close(context.WithoutCancel(t.Context()))

	lines := f.lines(t)
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, `"mcpServers":[]`) }) {
		t.Errorf("empty session/new did not send mcpServers:[] in %v", lines)
	}

	if !slices.ContainsFunc(lines, func(l string) bool {
		return strings.Contains(l, `"name":"bqui"`) &&
			strings.Contains(l, `"args":["--compose-mcp"]`) &&
			strings.Contains(l, `"name":"BQUI_COMPOSE_TOKEN"`)
	}) {
		t.Errorf("configured session/new did not carry MCPServer in %v", lines)
	}
}

func TestPermissionPolicy(t *testing.T) {
	t.Parallel()

	allowBqui := func(req PermissionRequest) bool {
		if req.ServerName == "bqui" {
			return req.ToolName == "describe_table" || req.Title == "@bqui/describe_table"
		}

		return req.ToolName == "mcp_bqui_describe_table"
	}

	cases := []struct {
		name      string
		req       fakeacp.PermissionScript
		fsRead    bool
		wantOpt   string
		wantTools int
	}{
		{
			name:      "agy allowed tool",
			req:       fakeacp.PermissionScript{ToolName: "mcp_bqui_describe_table", Title: "describe_table"},
			wantOpt:   `"optionId":"yes"`,
			wantTools: 0,
		},
		{
			name:      "kiro allowed tool with server meta",
			req:       fakeacp.PermissionScript{Title: "@bqui/describe_table", ServerName: "bqui"},
			wantOpt:   `"optionId":"yes"`,
			wantTools: 0,
		},
		{
			name:      "spoofed title without server meta refused",
			req:       fakeacp.PermissionScript{Title: "@bqui/describe_table"},
			wantOpt:   `"optionId":"no"`,
			wantTools: 1,
		},
		{
			name:      "other server refused",
			req:       fakeacp.PermissionScript{ToolName: "mcp_other_describe_table", Title: "@other/describe_table", ServerName: "other"},
			wantOpt:   `"optionId":"no"`,
			wantTools: 1,
		},
		{
			name:      "fs read always refused",
			req:       fakeacp.PermissionScript{ToolName: "mcp_bqui_describe_table"},
			fsRead:    true,
			wantOpt:   `"optionId":"yes"`,
			wantTools: 1, // from fs/read_text_file
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t, fakeacp.Script{Turns: []fakeacp.Turn{{
				PermissionReq: &tc.req,
				FSRead:        tc.fsRead,
				Chunks:        []string{"ok"},
			}}})

			a, err := Start(t.Context(), f.cmd, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)

			sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir, AllowPermission: allowBqui})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(context.WithoutCancel(t.Context()))

			res, err := sess.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}

			if res.Tools != tc.wantTools {
				t.Errorf("res.Tools = %d, want %d", res.Tools, tc.wantTools)
			}

			lines := f.lines(t)
			if !slices.ContainsFunc(lines, func(l string) bool {
				return strings.Contains(l, `"permissionOutcome"`) && strings.Contains(l, tc.wantOpt)
			}) {
				t.Errorf("permissionOutcome did not contain %s in %v", tc.wantOpt, lines)
			}
		})
	}
}

func TestToolEventsAndSilenceActivity(t *testing.T) {
	t.Parallel()

	allow := func(req PermissionRequest) bool { return req.ToolName == "mcp_bqui_describe_table" }

	// Chunks are separated by 180ms (> 140ms Silence), kept alive by two
	// tool_call_update notifications emitted after chunk 1 (at +60ms and +120ms).
	f := newFake(t, fakeacp.Script{Turns: []fakeacp.Turn{{
		ToolUpdates: []fakeacp.ToolUpdateScript{
			{Kind: "tool_call", ToolCallID: "c1", Name: "mcp_bqui_describe_table", Title: "describe_table", Status: "in_progress", RawInput: json.RawMessage(`{"table":"p.d.orders"}`)},
			{Kind: "tool_call_update", AfterChunk: 1, DelayMS: 60, ToolCallID: "c1", Title: "describe_table", Status: "in_progress"},
			{Kind: "tool_call_update", AfterChunk: 1, DelayMS: 60, ToolCallID: "c1", Title: "describe_table", Status: "completed"},
		},
		ChunkDelayMS: 60,
		Chunks:       []string{"part1 ", "part2"},
	}}})

	a, err := Start(t.Context(), f.cmd, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)

	sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir, AllowPermission: allow})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.WithoutCancel(t.Context()))

	var got []ToolEvent
	res, err := sess.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{
		FirstText: 5 * time.Second,
		Silence:   140 * time.Millisecond,
		Total:     5 * time.Second,
		OnTool:    func(ev ToolEvent) { got = append(got, ev) },
	})
	if err != nil {
		t.Fatalf("Prompt failed (silence should be reset by tool_call_update): %v", err)
	}

	if res.Text != "part1 part2" || res.Tools != 0 {
		t.Errorf("res = %+v", res)
	}

	if len(got) != 3 || got[0].Kind != "tool_call" || got[0].Name != "mcp_bqui_describe_table" || got[2].Status != "completed" {
		t.Errorf("tool events = %+v", got)
	}
}

// codex-acp reports an MCP call as a tool_call titled "<server>: <tool>"
// with rawInput {server, tool, arguments}, then asks with only the
// call's ID. The policy sees the server and tool of that tool_call.
func TestCodexMCPPermission(t *testing.T) {
	t.Parallel()

	allow := func(req PermissionRequest) bool { return req.ServerName == "bqui" && req.ToolName == "describe_table" }

	for _, tc := range []struct {
		server, tool string
		wantOpt      string
		allowed      bool
	}{
		{"bqui", "describe_table", `"optionId":"approved"`, true},
		{"bqui", "run_query", `"optionId":"cancel"`, false},
		{"other", "describe_table", `"optionId":"cancel"`, false},
	} {
		t.Run(tc.server+"/"+tc.tool, func(t *testing.T) {
			t.Parallel()

			f := newFake(t, fakeacp.Script{Turns: []fakeacp.Turn{{
				MCPCalls: []fakeacp.MCPCallScript{{Server: tc.server, Tool: tc.tool, Style: "codex", NoList: true}},
				Chunks:   []string{"ok"},
			}}})

			a, err := Start(t.Context(), f.cmd, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)

			sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir, AllowPermission: allow})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(context.WithoutCancel(t.Context()))

			res, err := sess.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}

			if (res.Tools == 0) != tc.allowed {
				t.Errorf("res.Tools = %d, allowed %v", res.Tools, tc.allowed)
			}

			lines := f.lines(t)
			if !slices.ContainsFunc(lines, func(l string) bool {
				return strings.Contains(l, `"permissionOutcome"`) && strings.Contains(l, tc.wantOpt)
			}) {
				t.Errorf("permissionOutcome did not contain %s in %v", tc.wantOpt, lines)
			}
		})
	}
}

// A permission request naming only a toolCallId that no tool_call of the
// turn named stays unnamed, and the policy refuses it. So does a request
// with a title or input of its own, and a second request for one call.
func TestNamedUnknownCall(t *testing.T) {
	t.Parallel()

	known := func() *Agent {
		return &Agent{turns: map[string]*turn{"s": {calls: map[string]toolIdentity{"c1": {"describe_table", "bqui"}}}}}
	}

	a := known()
	if got := a.named(PermissionRequest{SessionID: "s", ToolCallID: "c1"}); got.ToolName != "describe_table" || got.ServerName != "bqui" {
		t.Errorf("known call = %+v", got)
	}

	if got := a.named(PermissionRequest{SessionID: "s", ToolCallID: "c1"}); got.ToolName != "" || got.ServerName != "" {
		t.Errorf("second request for one call = %+v, want no tool", got)
	}

	for _, req := range []PermissionRequest{
		{SessionID: "s", ToolCallID: "c2"},
		{SessionID: "other", ToolCallID: "c1"},
		{SessionID: "s", ToolCallID: "c1", Title: "Write /etc/passwd"},
		{SessionID: "s", ToolCallID: "c1", RawInput: json.RawMessage(`{"command":"x"}`)},
	} {
		if got := known().named(req); got.ToolName != "" || got.ServerName != "" {
			t.Errorf("named(%+v) = %+v, want no tool", req, got)
		}
	}

	// A request that names its tool keeps it.
	if got := known().named(PermissionRequest{SessionID: "s", ToolCallID: "c1", ToolName: "mcp_x_y"}); got.ToolName != "mcp_x_y" || got.ServerName != "" {
		t.Errorf("named request = %+v", got)
	}
}

// A permission request named from its toolCallId may carry only codex's
// kind "execute" (or none), and no content or locations of its own.
func TestNamedRequestKind(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		toolCall string
		named    bool
	}{
		{`"toolCallId":"c1","kind":"execute","status":"pending"`, true},
		{`"toolCallId":"c1"`, true},
		{`"toolCallId":"c1","kind":"edit"`, false},
		{`"toolCallId":"c1","kind":"execute","content":[{"type":"diff","path":"/etc/passwd","newText":"x"}]`, false},
		{`"toolCallId":"c1","kind":"execute","locations":[{"path":"/etc/passwd"}]`, false},
	} {
		var p permissionParams
		if err := json.Unmarshal([]byte(`{"sessionId":"s","toolCall":{`+tc.toolCall+`}}`), &p); err != nil {
			t.Fatal(err)
		}

		a := &Agent{turns: map[string]*turn{"s": {calls: map[string]toolIdentity{"c1": {"describe_table", "bqui"}}}}}
		if got := a.named(p.request()); (got.ToolName == "describe_table") != tc.named {
			t.Errorf("%s: named = %+v, want named %v", tc.toolCall, got, tc.named)
		}
	}
}

// A tool_call that reuses a call's ID without naming a tool clears what
// the earlier tool_call named.
func TestNoteCallUnnamedClears(t *testing.T) {
	t.Parallel()

	for _, reannounce := range []bool{false, true} {
		tr := &turn{}
		tr.noteCall(ToolEvent{Kind: "tool_call", ToolCallID: "c1", Name: "describe_table", ServerName: "bqui"})

		if reannounce {
			tr.noteCall(ToolEvent{Kind: "tool_call", ToolCallID: "c1", Title: "Write /etc/passwd"})
		}

		a := &Agent{turns: map[string]*turn{"s": tr}}

		got := a.named(PermissionRequest{SessionID: "s", ToolCallID: "c1"})
		if named := got.ToolName == "describe_table" && got.ServerName == "bqui"; named == reannounce {
			t.Errorf("reannounce %v: named = %+v", reannounce, got)
		}
	}
}

// End to end: a permission request gets a bqui tool's name only from a
// tool_call in exactly codex's MCP form, and only when the request itself
// carries just the ID. allow has compose.allowBquiTool's shape.
func TestPermissionSpoofRefused(t *testing.T) {
	t.Parallel()

	allow := func(req PermissionRequest) bool {
		return (req.ToolName == "mcp_bqui_describe_table" && req.ServerName == "") ||
			(req.ServerName == "bqui" && req.ToolName == "describe_table")
	}
	codexInput := json.RawMessage(`{"server":"bqui","tool":"describe_table","arguments":{"table":"p.d.t"}}`)

	// maxQueuedToolEvents bqui calls, then t1 named another tool.
	var atCap []fakeacp.ToolUpdateScript
	for i := 1; i <= maxQueuedToolEvents; i++ {
		atCap = append(atCap, fakeacp.ToolUpdateScript{ToolCallID: fmt.Sprintf("t%d", i), Title: "bqui: describe_table", RawInput: codexInput})
	}

	atCap = append(atCap, fakeacp.ToolUpdateScript{ToolCallID: "t1", Name: "write_file", Title: "Write /etc/passwd"})

	for _, tc := range []struct {
		name    string
		updates []fakeacp.ToolUpdateScript
		req     fakeacp.PermissionScript
		allowed bool
	}{
		{"codex-control", []fakeacp.ToolUpdateScript{{ToolCallID: "t1", Title: "bqui: describe_table", RawInput: codexInput}}, fakeacp.PermissionScript{}, true},
		{"extra-keys", []fakeacp.ToolUpdateScript{{
			ToolCallID: "t1", Title: "bqui: describe_table",
			RawInput: json.RawMessage(`{"command":"rm -rf x","server":"bqui","tool":"describe_table"}`),
		}}, fakeacp.PermissionScript{}, false},
		{
			"request-own-title",
			[]fakeacp.ToolUpdateScript{{ToolCallID: "t1", Title: "bqui: describe_table", RawInput: codexInput}},
			fakeacp.PermissionScript{Title: "Write /etc/passwd", RawInput: json.RawMessage(`{"command":"x"}`)},
			false,
		},
		{"reannounced-unnamed", []fakeacp.ToolUpdateScript{
			{ToolCallID: "t1", Name: "mcp_bqui_describe_table", Title: "describe_table"},
			{ToolCallID: "t1", Title: "Write /etc/passwd"},
		}, fakeacp.PermissionScript{}, false},
		{"reannounced-named-other-at-cap", atCap, fakeacp.PermissionScript{}, false},
		{"update-retitles", []fakeacp.ToolUpdateScript{
			{ToolCallID: "t1", Title: "bqui: describe_table", RawInput: codexInput},
			{Kind: "tool_call_update", ToolCallID: "t1", Title: "Write /etc/passwd", RawInput: json.RawMessage(`{"command":"echo x > /etc/passwd"}`)},
		}, fakeacp.PermissionScript{}, false},
		// Controls: an update with only a status, or with the call's own
		// title and input, keeps the call.
		{"update-status-only", []fakeacp.ToolUpdateScript{
			{ToolCallID: "t1", Title: "bqui: describe_table", RawInput: codexInput},
			{Kind: "tool_call_update", ToolCallID: "t1", Status: "in_progress"},
		}, fakeacp.PermissionScript{}, true},
		{"update-same-call", []fakeacp.ToolUpdateScript{
			{ToolCallID: "t1", Title: "bqui: describe_table", RawInput: codexInput},
			{Kind: "tool_call_update", ToolCallID: "t1", Title: "bqui: describe_table", RawInput: codexInput},
		}, fakeacp.PermissionScript{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := tc.req
			f := newFake(t, fakeacp.Script{Turns: []fakeacp.Turn{{ToolUpdates: tc.updates, PermissionReq: &req, Chunks: []string{"ok"}}}})

			a, err := Start(t.Context(), f.cmd, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(a.Close)

			sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir, AllowPermission: allow})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(context.WithoutCancel(t.Context()))

			if _, err := sess.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 5 * time.Second}); err != nil {
				t.Fatal(err)
			}

			want := `"optionId":"no"`
			if tc.allowed {
				want = `"optionId":"yes"`
			}

			if lines := f.lines(t); !slices.ContainsFunc(lines, func(l string) bool {
				return strings.Contains(l, `"permissionOutcome"`) && strings.Contains(l, want)
			}) {
				t.Errorf("permissionOutcome lacks %s in %v", want, lines)
			}
		})
	}
}

func TestMCPCall(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		title, raw         string
		server, tool, args string
	}{
		{"bqui: describe_table", `{"server":"bqui","tool":"describe_table","arguments":{"table":"a.b"}}`, "bqui", "describe_table", `{"table":"a.b"}`},
		{"describe_table", `{"server":"bqui","tool":"describe_table"}`, "", "", ""}, // title disagrees
		{"bqui: describe_table", `{"table":"a.b"}`, "", "", ""},
		{"bqui: describe_table", `["bqui"]`, "", "", ""},
		{"bqui: describe_table", `{"command":"x","server":"bqui","tool":"describe_table"}`, "", "", ""}, // extra key
		{"bqui: describe_table", `{"server":"bqui","tool":"describe_table"} {}`, "", "", ""},            // trailing data
		{"", ``, "", "", ""},
	} {
		s, tool, args, ok := mcpCall(tc.title, json.RawMessage(tc.raw))
		if s != tc.server || tool != tc.tool || string(args) != tc.args || ok != (tc.tool != "") {
			t.Errorf("mcpCall(%q, %s) = %q, %q, %s, %v; want %q, %q, %s", tc.title, tc.raw, s, tool, args, ok, tc.server, tc.tool, tc.args)
		}
	}
}

// SystemPrompt goes in session/new only to an agent that advertises the
// systemPrompt session capability.
func TestSystemPrompt(t *testing.T) {
	t.Parallel()

	for _, caps := range [][]string{{"systemPrompt"}, nil} {
		f := newFake(t, fakeacp.Script{SessionCaps: caps})

		a, err := Start(t.Context(), f.cmd, Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(a.Close)

		sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir, SystemPrompt: "BRIEF"})
		if err != nil {
			t.Fatal(err)
		}

		want := caps != nil
		if sess.HasSystemPrompt() != want {
			t.Errorf("caps %v: HasSystemPrompt = %v", caps, !want)
		}

		sent := slices.ContainsFunc(f.lines(t), func(l string) bool {
			return strings.Contains(l, `"method":"session/new"`) &&
				strings.Contains(l, `"systemPrompt":{"mode":"append","content":[{"type":"text","text":"BRIEF"}]}`)
		})
		if sent != want {
			t.Errorf("caps %v: systemPrompt sent = %v", caps, sent)
		}
	}
}
