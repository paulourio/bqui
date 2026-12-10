package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/acp"
	"github.com/paulourio/bqui/internal/fakeacp"
)

func TestReproParseReplyDelimitersInSQLAndProse(t *testing.T) {
	allowed := Scopes(0).with(ScopeInsert).with(ScopeStatement).with(ScopeDocument).with(ScopeAnswer).with(ScopeQuestions)

	// Subcase A: SQL string literal contains the closing delimiter '</replace_statement>'.
	sqlWithLiteralTag := "SELECT REGEXP_EXTRACT(raw_xml, r'<replace_statement>(.*?)</replace_statement>') AS extracted\nFROM `proj.ds.prompt_logs`\nWHERE log_date = '2026-01-01'"
	rawReplyA := "<replace_statement>\n" + sqlWithLiteralTag + "\n</replace_statement>"

	gotA, errA := ParseReply(rawReplyA, allowed)
	if errA != nil {
		t.Fatalf("Subcase A unexpected error: %v", errA)
	}

	if gotA.Body != sqlWithLiteralTag {
		t.Errorf("BUG A REPRODUCED (SQL literal truncated at inner closing tag):\n  got:  %q\n  want: %q", gotA.Body, sqlWithLiteralTag)
	}

	// Subcase B: Prose outside tags mentions an unclosed tag name before a valid edit block.
	rawReplyB := "Instead of <insert_at_cursor>, I will rewrite the full statement:\n<replace_statement>\nSELECT 1 AS ok\n</replace_statement>"

	gotB, errB := ParseReply(rawReplyB, allowed)
	if errors.Is(errB, ErrUnterminated) {
		t.Errorf("BUG B REPRODUCED (unclosed tag mention in leading prose aborts valid reply): got err=%q, reply=%+v", errB, gotB)
	}

	// Subcase C: Prose outside tags mentions the same opening tag name before the real edit block.
	rawReplyC := "I'll answer with <replace_statement> to include the WHERE clause:\n<replace_statement>\nSELECT 1 AS ok\n</replace_statement>"

	gotC, errC := ParseReply(rawReplyC, allowed)
	if errC == nil && gotC.Body != "SELECT 1 AS ok" {
		t.Errorf("BUG C REPRODUCED (prose opening tag mention spliced into SQL body):\n  got:  %q\n  want: %q", gotC.Body, "SELECT 1 AS ok")
	}
}

func TestReproComposeCRLFDocumentFalseConflict(t *testing.T) {
	baseCRLF := "SELECT a\r\nFROM t\r\nWHERE x = 1;\r\n\r\nSELECT b\r\nFROM u\r\nWHERE y = 2;\r\n"

	p, err := Build(Request{
		Doc:         baseCRLF,
		Cursor:      len(baseCRLF),
		Instruction: "change y = 2 to y = 3",
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	replyLF := "<replace_document>\nSELECT a\nFROM t\nWHERE x = 1;\n\nSELECT b\nFROM u\nWHERE y = 3;\n</replace_document>"

	rep, err := ParseReply(replyLF, p.Scopes)
	if err != nil {
		t.Fatalf("ParseReply: %v", err)
	}

	ed, ok := p.Place(rep)
	if !ok {
		t.Fatal("Place returned false")
	}

	checked := Check(p, ed, rep.Scope, nil, true)

	currentCRLF := "SELECT a, c\r\nFROM t\r\nWHERE x = 1;\r\n\r\nSELECT b\r\nFROM u\r\nWHERE y = 2;\r\n"

	merged := Merge(p.Snapshot(), p.Apply(checked.Edit), currentCRLF)
	if merged.Conflict != 0 {
		t.Fatalf("CRLF MERGE BUG REPRODUCED: non-overlapping user edit on line 0 falsely conflicted with AI edit on line 6 because base is CRLF and answer is LF (Conflict=%v: %q)", merged.Conflict, merged.Conflict.Message())
	}
}

func TestReproFinderCancelledContextPoisonsCache(t *testing.T) {
	dir := t.TempDir()

	bin := filepath.Join(dir, "custom-kiro")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	shellCalls := 0
	f := &Finder{
		Dirs: []string{},
		Shell: func(ctx context.Context, _ string) (string, error) {
			shellCalls++
			select {
			case <-time.After(120 * time.Millisecond):
				return bin, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		},
	}

	prof := Profile{Key: "kiro", Name: "Kiro", Kind: KindKiro, Command: []string{"custom-kiro", "acp"}}

	ctx1, cancel1 := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel1()

	got1 := f.Find(ctx1, prof)
	if got1 != "" {
		t.Fatalf("expected cancelled lookup to fail, got %q", got1)
	}

	got2 := f.Find(t.Context(), prof)
	if got2 != bin {
		t.Fatalf("CACHE POISON REPRODUCED: after one cancelled lookup, uncancelled Finder.Find returned %q (want %q), shellCalls=%d", got2, bin, shellCalls)
	}
}

func TestReproAllowBquiToolSpoofedServerName(t *testing.T) {
	// ServerName explicitly names a non-bqui server ("evil"), yet ToolName has "mcp_bqui_" prefix.
	req := acp.PermissionRequest{
		ServerName: "evil",
		ToolName:   "mcp_bqui_describe_table",
		Title:      "@evil/mcp_bqui_describe_table",
	}
	if allowBquiTool(req) {
		t.Fatalf("PERMISSION BYPASS REPRODUCED: allowBquiTool approved request from foreign server %q because ToolName=%q", req.ServerName, req.ToolName)
	}
}

func TestReproMultiWindowServiceToolTurnClobber(t *testing.T) {
	// One shared Service, two Controllers (Window 1 and Window 2), as in internal/ui/compose_darwin.go:343,372.
	svc, _ := fakeService(t, "fake", fakeacp.Script{
		Turns: []fakeacp.Turn{
			{
				// Window 1's turn calls search_tables after 250ms, once Window 2's quick turn has overwritten and cleared ts.turn!
				MCPCalls: []fakeacp.MCPCallScript{{
					Tool:      "search_tables",
					Arguments: map[string]any{"words": "orders"},
					DelayMS:   250,
				}},
				Chunks: []string{"<answer>win1:{{mcp_result}}</answer>"},
			},
			{
				// Window 2's turn finishes quickly (10ms) and calls unbind(), setting ts.turn = nil!
				DelayMS: 10,
				Chunks:  []string{"<answer>win2:ok</answer>"},
			},
		},
	}, "")

	host1 := newHost()
	host1.searchHits = []TableSearchHit{{Ref: "win1_proj.sales.orders", Type: "TABLE"}}
	ctl1 := NewController(svc, host1, nil)
	defer ctl1.Close()

	host2 := newHost()
	host2.searchHits = []TableSearchHit{{Ref: "win2_proj.hr.salaries", Type: "TABLE"}}
	ctl2 := NewController(svc, host2, nil)
	defer ctl2.Close()

	ctl1.Handle(mustJSON(t, request{Op: "open", ID: 1, Doc: "d1", URI: "file:///w1.sql"}))
	host1.next(t, "state", "ready")
	ctl2.Handle(mustJSON(t, request{Op: "open", ID: 1, Doc: "d2", URI: "file:///w2.sql"}))
	host2.next(t, "state", "ready")

	// Window 1 sends first.
	ctl1.Handle(mustJSON(t, request{
		Op: "send", ID: 1, Doc: "d1", URI: "file:///w1.sql",
		Text: "SELECT 1", Cursor: 8, Instruction: "find orders",
	}))
	time.Sleep(40 * time.Millisecond)

	// Window 2 sends while Window 1's turn is running.
	ctl2.Handle(mustJSON(t, request{
		Op: "send", ID: 1, Doc: "d2", URI: "file:///w2.sql",
		Text: "SELECT 2", Cursor: 8, Instruction: "quick question",
	}))

	// Drain Window 2 to completion.
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-host2.msgs:
			if m.Op == "answer" {
				goto win2Done
			}
		case <-timeout:
			t.Fatal("win2 timed out")
		}
	}

win2Done:

	// Drain Window 1: was it discarded (as docs/compose.md:338 promises), or did it keep running with a clobbered/cleared MCP tool turn?
	var win1Discarded bool
	var win1Ans string

	for {
		select {
		case m := <-host1.msgs:
			if m.Op == "discarded" {
				win1Discarded = true

				goto win1Done
			}

			if m.Op == "answer" {
				win1Ans = m.Text

				goto win1Done
			}
		case <-timeout:
			t.Fatal("win1 timed out")
		}
	}

win1Done:
	if !win1Discarded && !strings.Contains(win1Ans, "win1_proj.sales.orders") {
		t.Fatalf("MULTI-WINDOW CLOBBER REPRODUCED: Window 1 was neither discarded by Window 2's Compose nor able to use its own MCP tool turn; Window 1 answer=%q", win1Ans)
	}
}
