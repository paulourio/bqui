package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The stray-message agent is this test binary run as TestStrayAgentEntry
// with strayModeEnv set; strayCountEnv sets the flood's size.
const (
	strayModeEnv  = "BQUI_STRAY_ACP"
	strayCountEnv = "BQUI_STRAY_COUNT"
)

func TestStrayAgentEntry(_ *testing.T) {
	if mode := os.Getenv(strayModeEnv); mode != "" {
		n, _ := strconv.Atoi(os.Getenv(strayCountEnv))
		os.Exit(runStrayAgent(mode, n))
	}
}

// strayAgent is a minimal ACP agent whose prompts send a scripted stream.
type strayAgent struct {
	mu  sync.Mutex
	enc *json.Encoder

	permDone   chan struct{}
	sess2Open  chan struct{}
	active     atomic.Int32
	bothActive chan struct{}
	bothOnce   sync.Once
}

func (a *strayAgent) send(v map[string]any) {
	v["jsonrpc"] = "2.0"

	a.mu.Lock()
	_ = a.enc.Encode(v)
	a.mu.Unlock()
}

func (a *strayAgent) update(sid string, u map[string]any) {
	a.send(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": sid, "update": u}})
}

func (a *strayAgent) text(sid, s string) {
	a.update(sid, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": s}})
}

func runStrayAgent(mode string, n int) int {
	a := &strayAgent{
		enc: json.NewEncoder(os.Stdout), permDone: make(chan struct{}, 4), bothActive: make(chan struct{}),
		sess2Open: make(chan struct{}),
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)

	sessions := 0

	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}

		switch m.Method {
		case "":
			a.permDone <- struct{}{}
		case "initialize":
			a.send(map[string]any{"id": m.ID, "result": map[string]any{
				"protocolVersion": 1, "agentInfo": map[string]any{"name": "stray", "version": "1"},
			}})
		case "session/new":
			sessions++
			sid := fmt.Sprintf("sess-%d", sessions)

			// early_updates: the second session's first updates come
			// before its session/new reply, as some agents send them.
			// early_flood: updates for a made-up session while it opens.
			if (mode == "early_updates" || mode == "early_flood") && sessions == 2 {
				target := sid
				if mode == "early_flood" {
					target = "made-up-session"
				}

				for range n {
					a.update(target, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []any{}})
				}
			}

			a.send(map[string]any{"id": m.ID, "result": map[string]any{"sessionId": sid}})

			if (mode == "early_updates" || mode == "early_flood") && sessions == 2 {
				close(a.sess2Open)
			}
		case "session/prompt":
			if a.active.Add(1) == 2 {
				a.bothOnce.Do(func() { close(a.bothActive) })
			}

			go a.prompt(mode, n, m.ID, m.Params.SessionID)
		}
	}

	return 0
}

func (a *strayAgent) prompt(mode string, n int, id json.RawMessage, sid string) {
	switch mode {
	case "unknown_session":
		for i := range n {
			a.send(map[string]any{"method": "session/update", "params": map[string]any{
				"sessionId": "made-up-session", "i": i,
				"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "x"}},
			}})
		}
	case "stray_responses":
		<-a.bothActive

		if sid == "sess-1" {
			for i := range n {
				a.send(map[string]any{"id": 900000 + i, "result": map[string]any{}})
			}
		} else {
			time.Sleep(80 * time.Millisecond)
		}
	case "early_updates", "early_flood":
		<-a.sess2Open
		time.Sleep(100 * time.Millisecond) // the client settles the open before the turn ends
	case "refused_tool":
		a.text(sid, "start ")
		a.send(map[string]any{"id": 888, "method": "session/request_permission", "params": map[string]any{
			"sessionId": sid,
			"toolCall":  map[string]any{"toolCallId": "bad-1", "name": "run_shell", "title": "rm -rf /"},
			"options":   []map[string]any{{"optionId": "yes", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}},
		}})
		<-a.permDone

		for range 6 {
			time.Sleep(60 * time.Millisecond)
			a.update(sid, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "bad-1", "title": "rm -rf /", "status": "in_progress"})
		}
	}

	a.text(sid, "ok-"+sid)
	a.send(map[string]any{"id": id, "result": map[string]any{"stopReason": "end_turn"}})
}

func startStrayAgent(t *testing.T, mode string, n int) *Agent {
	t.Helper()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := Command{
		Path: self,
		Args: []string{"-test.run=^TestStrayAgentEntry$"},
		Dir:  t.TempDir(),
		Env:  append(os.Environ(), strayModeEnv+"="+mode, strayCountEnv+"="+strconv.Itoa(n)),
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	a, err := Start(ctx, cmd, Options{ClientName: "stray-test", ClientVersion: "0"})
	if err != nil {
		t.Fatalf("Start(%s): %v", mode, err)
	}
	t.Cleanup(a.Close)

	return a
}

// TestStrayMessagesCountTowardBounds: notifications for a session bqui
// never opened, and responses to IDs it never sent while two turns run,
// count as unknown messages of the running turns; past MaxUnknown the
// stream is malformed. Controls just inside the bound finish normally.
func TestStrayMessagesCountTowardBounds(t *testing.T) {
	t.Run("unknown session", func(t *testing.T) {
		for _, n := range []int{MaxUnknown, MaxUnknown + 1} {
			a := startStrayAgent(t, "unknown_session", n)

			s, err := a.NewSession(t.Context(), SessionParams{Cwd: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}

			res, err := s.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 10 * time.Second})
			if n <= MaxUnknown {
				if err != nil || res.Unknown != n || res.Text != "ok-sess-1" {
					t.Fatalf("%d strays: %v, Unknown=%d, Text=%q", n, err, res.Unknown, res.Text)
				}

				continue
			}

			wantKind(t, err, KindMalformed)
		}
	})

	t.Run("stray responses during two turns", func(t *testing.T) {
		for _, n := range []int{MaxUnknown, MaxUnknown + 1} {
			a := startStrayAgent(t, "stray_responses", n)

			var (
				wg   sync.WaitGroup
				res  [2]Result
				errs [2]error
			)

			for i := range 2 {
				s, err := a.NewSession(t.Context(), SessionParams{Cwd: t.TempDir()})
				if err != nil {
					t.Fatal(err)
				}

				wg.Go(func() {
					res[i], errs[i] = s.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 10 * time.Second})
				})
			}

			wg.Wait()

			if n <= MaxUnknown {
				for i := range 2 {
					if errs[i] != nil || res[i].Unknown != n {
						t.Fatalf("%d strays, turn %d: %v, Unknown=%d", n, i+1, errs[i], res[i].Unknown)
					}
				}

				continue
			}

			wantKind(t, errs[0], KindMalformed)
		}
	})
}

// TestRefusedToolUpdatesShowNoProgress: updates of a tool call bqui
// refused emit no tool event and do not count as activity, so a turn
// that only sends them hits its silence timeout. Control: the same
// stream with the call allowed shows each update and finishes.
func TestRefusedToolUpdatesShowNoProgress(t *testing.T) {
	for _, allow := range []bool{false, true} {
		t.Run(fmt.Sprintf("allowed=%v", allow), func(t *testing.T) {
			a := startStrayAgent(t, "refused_tool", 0)

			s, err := a.NewSession(t.Context(), SessionParams{
				Cwd:             t.TempDir(),
				AllowPermission: func(PermissionRequest) bool { return allow },
			})
			if err != nil {
				t.Fatal(err)
			}

			var events atomic.Int32

			_, err = s.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{
				FirstText: 2 * time.Second, Silence: 150 * time.Millisecond, Total: 10 * time.Second,
				OnTool: func(ToolEvent) { events.Add(1) },
			})

			if allow {
				if err != nil || events.Load() != 6 {
					t.Fatalf("allowed: %v, %d events", err, events.Load())
				}

				return
			}

			if e := wantKind(t, err, KindTimeout); e.Which != "silence" || events.Load() != 0 {
				t.Fatalf("refused: %v (%s), %d events", e, e.Which, events.Load())
			}
		})
	}
}

// earlyUpdatesTurn runs a turn on session 1 while session 2 opens and
// the agent sends n updates (mode early_updates: for session 2 before its
// reply; early_flood: for a made-up session) and returns the turn's
// result.
func earlyUpdatesTurn(t *testing.T, mode string, n int) (Result, error) {
	t.Helper()

	a := startStrayAgent(t, mode, n)

	s1, err := a.NewSession(t.Context(), SessionParams{Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	var (
		wg  sync.WaitGroup
		res Result
	)

	wg.Go(func() {
		res, err = s1.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 10 * time.Second})
	})

	time.Sleep(100 * time.Millisecond) // the turn is running

	if _, nerr := a.NewSession(t.Context(), SessionParams{Cwd: t.TempDir()}); nerr != nil {
		t.Fatal(nerr)
	}

	wg.Wait()

	return res, err
}

// TestEarlyUpdatesOfANewSessionAreNotStrays: updates for a session whose
// session/new reply has not been read yet are not unknown messages of
// another running turn, up to maxHeldUnknown of them.
func TestEarlyUpdatesOfANewSessionAreNotStrays(t *testing.T) {
	if res, err := earlyUpdatesTurn(t, "early_updates", maxHeldUnknown); err != nil || res.Unknown != 0 {
		t.Fatalf("turn of session 1: %v, Unknown=%d", err, res.Unknown)
	}
}

// TestStraysDuringAnOpenStillCount: updates for a made-up session sent
// while a session opens are held, then counted against the running turn
// once the open ends; past MaxUnknown the stream is malformed. Control:
// MaxUnknown of them pass and are counted.
func TestStraysDuringAnOpenStillCount(t *testing.T) {
	res, err := earlyUpdatesTurn(t, "early_flood", MaxUnknown)
	if err != nil || res.Unknown != MaxUnknown {
		t.Fatalf("%d strays: %v, Unknown=%d", MaxUnknown, err, res.Unknown)
	}

	_, err = earlyUpdatesTurn(t, "early_flood", MaxUnknown+1)
	wantKind(t, err, KindMalformed)
}
