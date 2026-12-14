package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fakeacp"
)

// TestRulesChangeDuringTurns: Configure's rules setter and a turn that
// reads the rules for its brief run at once; under -race this fails on
// an unguarded read.
func TestRulesChangeDuringTurns(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{
		Turns: []fakeacp.Turn{
			{Chunks: []string{"<answer>1</answer>"}},
			{Chunks: []string{"<answer>2</answer>"}},
			{Chunks: []string{"<answer>3</answer>"}},
		},
	}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	set := svc.Settings()
	done := make(chan struct{})

	go func() {
		defer close(done)

		for i := range 100 {
			svc.Configure(set, fmt.Sprintf("Rule %d: always alias tables.", i))
		}
	}()

	for range 3 {
		_, _ = box.Send(context.Background(), stmtRequest(t), nil)
	}
	<-done
}

// TestWaitOpenClosesSessionOfClosedBox: a session that finishes opening
// after its box closed is closed too, so under KeepWarm = 0 the agent
// exits. Control: the same retry on an open box keeps the session and
// the agent.
func TestWaitOpenClosesSessionOfClosedBox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		close bool
	}{
		{"box closed during the open", true},
		{"control: box stays open", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, record := fakeService(t, "kiro", fakeacp.Script{
				AuthRequired: true,
				ModelStyle:   "kiro38",
				SessionCaps:  []string{"delete"},
				Turns:        []fakeacp.Turn{{Chunks: []string{"<answer>ok</answer>"}}},
			}, "fast-1")
			set := svc.Settings()
			set.KeepWarm = 0
			svc.Configure(set, "")

			h := newHost()
			c := NewController(svc, h, slog.New(slog.DiscardHandler))
			defer c.Close()

			handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql"})
			h.next(t, "state", "stopped") // not logged in

			// The user logs in; a slow catalog keeps the retry's open in
			// flight while the box closes.
			script := filepath.Join(filepath.Dir(record), "script.json")
			if err := os.WriteFile(script, []byte(`{"modelStyle":"kiro38","catalogDelayMs":80,"sessionCaps":["delete"]}`), 0o600); err != nil {
				t.Fatal(err)
			}

			c.mu.Lock()
			st := c.boxes[1]
			c.mu.Unlock()

			var (
				wg     sync.WaitGroup
				box    *Box
				resErr error
			)

			wg.Go(func() { box, resErr = c.waitOpen(t.Context(), st) })

			if tc.close {
				wg.Go(func() {
					time.Sleep(15 * time.Millisecond)
					c.closeBox(1)
				})
			}

			wg.Wait()

			if !tc.close {
				if resErr != nil || box == nil || len(svc.Agents(t.Context())) == 0 {
					t.Fatalf("open box: box=%v err=%v agents=%d", box != nil, resErr, len(svc.Agents(t.Context())))
				}

				return
			}

			if box != nil || resErr == nil {
				t.Fatalf("closed box got a session: %v, %v", box != nil, resErr)
			}

			deadline := time.Now().Add(3 * time.Second)
			for len(svc.Agents(t.Context())) > 0 {
				if time.Now().After(deadline) {
					t.Fatalf("agent still running 3 s after its only box closed: %+v", svc.Agents(t.Context()))
				}

				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

// TestMergeAfterStopReviewsNothing: a merge the page sends after Stop,
// for an answer that came before it, shows no review. Control: without
// Stop the same merge reviews the answer.
func TestMergeAfterStopReviewsNothing(t *testing.T) {
	for _, stop := range []bool{true, false} {
		t.Run(fmt.Sprintf("stop=%v", stop), func(t *testing.T) {
			c, h, _ := newController(t, fakeacp.Script{Turns: []fakeacp.Turn{
				{Chunks: []string{"<replace_document>SELECT 999 FROM t;\n</replace_document>"}},
			}})

			handle(c, map[string]any{"op": "open", "id": 1, "doc": "/q.sql", "uri": "file:///q.sql"})
			h.next(t, "state", "ready")

			handle(c, map[string]any{"op": "send", "id": 1, "text": ctlDoc, "cursor": 0, "instruction": "first"})
			h.next(t, "needText", "")

			if stop {
				handle(c, map[string]any{"op": "stop", "id": 1})
				h.next(t, "state", "stopped")
			}

			handle(c, map[string]any{"op": "merge", "id": 1, "text": ctlDoc})

			select {
			case m := <-h.msgs:
				if stop || m.Op != "review" {
					t.Fatalf("got %+v", m)
				}
			case <-time.After(300 * time.Millisecond):
				if !stop {
					t.Fatal("no review without Stop")
				}
			}
		})
	}
}

// TestToolTokensPerSession: each session's token reaches only its own
// turn. A late call from a session whose turn ended finds no turn and
// does not touch another session's turn or budget; a revoked token is
// refused. Close returns at once while a client holds a connection open.
func TestToolTokensPerSession(t *testing.T) {
	ts, err := newToolServer(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Close)

	host1, host2 := newHost(), newHost()
	host1.searchHits = []TableSearchHit{{Ref: "turn1_public.ds.t1", Type: "TABLE"}}
	host2.searchHits = []TableSearchHit{{Ref: "turn2_secret.ds.payroll", Type: "TABLE"}}

	tok1, tok2 := ts.mint(), ts.mint()
	turn1 := &toolTurn{ctx: t.Context(), uri: "file:///turn1.sql", host: host1}
	turn2 := &toolTurn{ctx: t.Context(), uri: "file:///turn2.sql", host: host2}

	call := func(tok string) (ipcResponse, error) {
		return callToolSocket(ts.sockPath, ipcRequest{Token: tok, Name: "search_tables", Arguments: json.RawMessage(`{"words":"t"}`)})
	}

	// Control: each session reaches its own turn.
	ts.setTurn(tok1, turn1)

	if r, cerr := call(tok1); cerr != nil || !strings.Contains(r.Text, "turn1_public") {
		t.Fatalf("session 1, own turn: %q, %v", r.Text, cerr)
	}

	ts.clearTurn(tok1, turn1)
	ts.setTurn(tok2, turn2)

	// A late call from session 1 while session 2's turn runs.
	r, err := call(tok1)
	if err != nil || strings.Contains(r.Text, "turn2_secret") || !r.IsError || turn2.calls.Load() != 0 {
		t.Fatalf("late call from session 1: %q, %v, turn 2 calls %d", r.Text, err, turn2.calls.Load())
	}

	if r, cerr := call(tok2); cerr != nil || !strings.Contains(r.Text, "turn2_secret") {
		t.Fatalf("session 2, own turn: %q, %v", r.Text, cerr)
	}

	ts.revoke(tok1)

	if _, cerr := call(tok1); cerr == nil {
		t.Fatal("a revoked token was served")
	}

	if _, cerr := call(""); cerr == nil {
		t.Fatal("an empty token was served")
	}

	conn, err := net.Dial("unix", ts.sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Let the server accept the connection before closing.
	time.Sleep(20 * time.Millisecond)

	start := time.Now()
	ts.Close()

	if d := time.Since(start); d > 150*time.Millisecond {
		t.Fatalf("Close took %v with a client connection open", d)
	}
}

// TestStopAgentsReturnsAtOnce: StopAgents, Reset (Retry) and a restarting
// Configure run on the main thread and return without waiting for the CLI
// to exit. The
// fake's escaped child keeps the CLI's stderr open, so a waited stop takes
// about a second (stderrDrain); the next box still opens once it is done.
func TestStopAgentsReturnsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Service)
	}{
		{"StopAgents", func(s *Service) { s.StopAgents() }},
		{"Reset", func(s *Service) { s.Reset() }},
		{"Configure", func(s *Service) { s.Configure(s.Settings(), "new rules") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, record := fakeService(t, "local", fakeacp.Script{EscapeChild: true}, "")

			box, err := svc.Open(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}

			box.Close()
			killChild(t, record)

			start := time.Now()
			tc.stop(svc)

			if d := time.Since(start); d > 100*time.Millisecond {
				t.Fatalf("%s took %v", tc.name, d)
			}

			box, err = svc.Open(t.Context(), "")
			if err != nil {
				t.Fatalf("open after the stop: %v", err)
			}

			box.Close()
			killChild(t, record)
			svc.Stop()
		})
	}
}

// killChild kills, at the end of the test, the escaped child the fake
// recorded last.
func killChild(t *testing.T, record string) {
	t.Helper()

	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}

	pid := 0

	for l := range strings.SplitSeq(string(raw), "\n") {
		var m struct {
			Child int `json:"child"`
		}
		if json.Unmarshal([]byte(l), &m) == nil && m.Child != 0 {
			pid = m.Child
		}
	}

	if pid == 0 {
		t.Fatal("no child recorded")
	}

	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
}

// Two windows share one Service: a quick turn in the second window, which
// ends while the first window's turn still waits to call a tool, leaves
// the first turn either discarded or answering with its own tool result
// (docs/compose.md), never with a cleared tool turn.
func TestToolTurnsOfTwoWindows(t *testing.T) {
	// One shared Service, two Controllers (Window 1 and Window 2), as in internal/ui/compose_darwin.go:343,372.
	svc, _ := fakeService(t, "fake", fakeacp.Script{
		Turns: []fakeacp.Turn{
			{
				// Window 1's turn calls search_tables after 250 ms, after Window 2's quick turn ended.
				MCPCalls: []fakeacp.MCPCallScript{{
					Tool:      "search_tables",
					Arguments: map[string]any{"words": "orders"},
					DelayMS:   250,
				}},
				Chunks: []string{"<answer>win1:{{mcp_result}}</answer>"},
			},
			{
				// Window 2's turn ends after 10 ms.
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

	// Window 1 is discarded (docs/compose.md) or answers with its own tool result.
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
		t.Fatalf("Window 1 was neither discarded nor answered with its own tool result: %q", win1Ans)
	}
}
