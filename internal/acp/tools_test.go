package acp

import (
	"context"
	"encoding/json"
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
