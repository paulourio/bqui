package fakeacp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type pipeRig struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *bufio.Scanner
	exitCh chan int
	record string
}

func startRig(t *testing.T, s Script) *pipeRig {
	t.Helper()

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "script.json")
	recordPath := filepath.Join(dir, "record.jsonl")

	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(scriptPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	exitCh := make(chan int, 1)

	go func() {
		var stderr bytes.Buffer
		code := Run([]string{"-script", scriptPath, "-record", recordPath}, inR, outW, &stderr)
		_ = outW.Close()
		exitCh <- code
	}()

	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)

	r := &pipeRig{t: t, in: inW, out: sc, exitCh: exitCh, record: recordPath}
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()

		select {
		case <-exitCh:
		case <-time.After(5 * time.Second):
			t.Error("fakeacp Run did not exit on cleanup")
		}
	})

	return r
}

func (r *pipeRig) send(v any) {
	r.t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		r.t.Fatal(err)
	}

	if _, err := r.in.Write(append(b, '\n')); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pipeRig) readMsg() msg {
	r.t.Helper()

	if !r.out.Scan() {
		r.t.Fatalf("unexpected EOF reading fakeacp output: %v", r.out.Err())
	}

	var m msg
	if err := json.Unmarshal(r.out.Bytes(), &m); err != nil {
		r.t.Fatalf("unmarshal %q: %v", r.out.Text(), err)
	}

	return m
}

func (r *pipeRig) waitReply(id string) msg {
	r.t.Helper()

	for {
		m := r.readMsg()
		if m.Method == "" && string(m.ID) == id {
			return m
		}
	}
}

func TestRunFlagsAndExitBeforeInit(t *testing.T) {
	t.Parallel()

	var out, errBuf bytes.Buffer
	if code := Run([]string{"-no-such-flag"}, strings.NewReader(""), &out, &errBuf); code != 2 {
		t.Fatalf("bad flag exit = %d, want 2", code)
	}

	if code := Run([]string{"-script", filepath.Join(t.TempDir(), "missing.json")}, strings.NewReader(""), &out, &errBuf); code != 2 {
		t.Fatalf("missing script exit = %d, want 2", code)
	}

	scriptPath := filepath.Join(t.TempDir(), "exit.json")
	b, _ := json.Marshal(Script{ExitBeforeInit: 7, Stderr: []string{"boom line"}})
	if err := os.WriteFile(scriptPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	errBuf.Reset()
	if code := Run([]string{"-script", scriptPath}, strings.NewReader(""), &out, &errBuf); code != 7 {
		t.Fatalf("ExitBeforeInit = %d, want 7", code)
	}

	if !strings.Contains(errBuf.String(), "boom line") {
		t.Fatalf("stderr = %q, want boom line", errBuf.String())
	}
}

func TestRunLifecycleAndModelStyles(t *testing.T) {
	t.Parallel()

	r := startRig(t, Script{
		ModelStyle:  "kiro",
		SessionCaps: []string{"delete"},
		Turns:       []Turn{{Chunks: []string{"hello ", "world"}}},
	})

	r.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	initReply := r.waitReply("1")
	if initReply.Error != nil || !strings.Contains(string(initReply.Result), `"delete"`) {
		t.Fatalf("initialize = %+v", initReply)
	}

	r.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": "/tmp"}})
	s1 := r.waitReply("2")
	var sr1 struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(s1.Result, &sr1); err != nil || sr1.SessionID == "" {
		t.Fatalf("session/new = %s (%v)", s1.Result, err)
	}

	// Kiro style rejects session/set_model with -32603.
	r.send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/set_model", "params": map[string]any{"sessionId": sr1.SessionID, "modelId": "fast-1"}})
	sm := r.waitReply("3")
	if sm.Error == nil || sm.Error.Code != -32603 {
		t.Fatalf("kiro set_model = %+v, want -32603", sm)
	}

	// Unknown method returns -32601.
	r.send(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "no/such", "params": map[string]any{}})
	unk := r.waitReply("4")
	if unk.Error == nil || unk.Error.Code != -32601 {
		t.Fatalf("unknown method = %+v, want -32601", unk)
	}

	// Prompt streams chunks and finishes with end_turn.
	r.send(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "session/prompt", "params": map[string]any{"sessionId": sr1.SessionID}})

	var gotText strings.Builder

	for {
		m := r.readMsg()
		if m.Method == "session/update" {
			var u struct {
				SessionID string `json:"sessionId"`
				Update    struct {
					SessionUpdate string `json:"sessionUpdate"`
					Content       struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			}
			if json.Unmarshal(m.Params, &u) == nil && u.Update.SessionUpdate == "agent_message_chunk" {
				if u.SessionID != sr1.SessionID {
					t.Errorf("update sessionId = %q, want %q", u.SessionID, sr1.SessionID)
				}

				gotText.WriteString(u.Update.Content.Text)
			}
		} else if m.Method == "" && string(m.ID) == "5" {
			if !strings.Contains(string(m.Result), `"end_turn"`) {
				t.Fatalf("prompt result = %s", m.Result)
			}

			break
		}
	}

	if gotText.String() != "hello world" {
		t.Fatalf("streamed text = %q, want %q", gotText.String(), "hello world")
	}

	// Recorded JSONL contains the sent methods.
	rec, err := os.ReadFile(r.record)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(rec), `"session/prompt"`) {
		t.Fatalf("record missing session/prompt: %s", rec)
	}
}

// TestRunConcurrentCancelIsolatedBySession verifies P3-15: concurrent
// session/prompt calls track separate cancellation channels keyed by
// session and request ID, so cancelling session 1 cancels only session 1
// while session 2 finishes normally.
func TestRunConcurrentCancelIsolatedBySession(t *testing.T) {
	t.Parallel()

	r := startRig(t, Script{
		Turns: []Turn{
			{Hang: true}, // session 1 hangs until cancelled
			{DelayMS: 120, Chunks: []string{"session-2-ok"}}, // session 2 completes
		},
	})

	r.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	_ = r.waitReply("1")

	r.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new"})
	var s1, s2 struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(r.waitReply("2").Result, &s1)

	r.send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/new"})
	_ = json.Unmarshal(r.waitReply("3").Result, &s2)

	if s1.SessionID == s2.SessionID {
		t.Fatalf("distinct session/new calls returned identical sessionId %q", s1.SessionID)
	}

	// Start both prompts concurrently and immediately cancel ONLY session 1.
	r.send(map[string]any{"jsonrpc": "2.0", "id": 10, "method": "session/prompt", "params": map[string]any{"sessionId": s1.SessionID}})
	r.send(map[string]any{"jsonrpc": "2.0", "id": 11, "method": "session/prompt", "params": map[string]any{"sessionId": s2.SessionID}})
	r.send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": s1.SessionID}})

	replies := map[string]msg{}
	for len(replies) < 2 {
		m := r.readMsg()
		if m.Method == "" && (string(m.ID) == "10" || string(m.ID) == "11") {
			replies[string(m.ID)] = m
		}
	}

	if !strings.Contains(string(replies["10"].Result), `"cancelled"`) {
		t.Errorf("session 1 prompt = %s, want cancelled", replies["10"].Result)
	}

	if !strings.Contains(string(replies["11"].Result), `"end_turn"`) {
		t.Errorf("session 2 prompt = %s, want end_turn (must not be cancelled by session 1)", replies["11"].Result)
	}
}

func TestRunAuthAndClientRequests(t *testing.T) {
	t.Parallel()

	// AuthRequired fails session/new with -32000.
	rAuth := startRig(t, Script{AuthRequired: true})
	rAuth.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new"})

	if m := rAuth.waitReply("1"); m.Error == nil || m.Error.Code != -32000 {
		t.Fatalf("AuthRequired = %+v, want -32000", m)
	}

	// Permission request round-trips client reply and completes prompt.
	rPerm := startRig(t, Script{Turns: []Turn{{Permission: true, Chunks: []string{"done"}}}})
	rPerm.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new"})
	var s struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(rPerm.waitReply("1").Result, &s)

	rPerm.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/prompt", "params": map[string]any{"sessionId": s.SessionID}})

	sawPerm := false

	for {
		m := rPerm.readMsg()
		if m.Method == "session/request_permission" {
			sawPerm = true
			rPerm.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}})
		} else if m.Method == "" && string(m.ID) == "2" {
			if !strings.Contains(string(m.Result), `"end_turn"`) {
				t.Fatalf("prompt after permission = %s", m.Result)
			}

			break
		}
	}

	if !sawPerm {
		t.Fatal("expected session/request_permission request from fakeacp")
	}
}
