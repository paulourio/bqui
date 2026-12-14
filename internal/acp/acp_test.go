package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fakeacp"
)

const fakeEnv = "BQUI_FAKEACP"

// TestMain lets the test binary act as the fake agent when re-executed.
func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) == "1" {
		os.Exit(fakeacp.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}

	os.Exit(m.Run())
}

type fake struct {
	cmd    Command
	record string
}

func newFake(t *testing.T, s fakeacp.Script) fake {
	t.Helper()

	dir := t.TempDir()
	script := filepath.Join(dir, "script.json")
	record := filepath.Join(dir, "record.jsonl")

	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(script, b, 0o600); err != nil {
		t.Fatal(err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	return fake{
		cmd: Command{
			Path: self, Args: []string{"-script", script, "-record", record},
			Dir: dir, Env: append(os.Environ(), fakeEnv+"=1"),
		},
		record: record,
	}
}

// methods lists the methods of the messages the fake received.
func (f fake) methods(t *testing.T) []string {
	t.Helper()

	var out []string

	for _, l := range f.lines(t) {
		var m struct {
			Method string `json:"method"`
		}
		if json.Unmarshal([]byte(l), &m) == nil && m.Method != "" {
			out = append(out, m.Method)
		}
	}

	return out
}

func (f fake) lines(t *testing.T) []string {
	t.Helper()

	fh, err := os.Open(f.record)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()

	var out []string

	sc := bufio.NewScanner(fh)
	sc.Buffer(nil, 4<<20)

	for sc.Scan() {
		out = append(out, sc.Text())
	}

	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	return out
}

func start(t *testing.T, f fake) *Agent {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	a, err := Start(ctx, f.cmd, Options{ClientName: "bqui-test"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(a.Close)

	return a
}

func open(t *testing.T, s fakeacp.Script) (fake, *Agent, *Session) {
	t.Helper()

	f := newFake(t, s)
	a := start(t, f)

	sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	return f, a, sess
}

func prompt(t *testing.T, s *Session, opts PromptOptions) (Result, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	return s.Prompt(ctx, []ContentBlock{Text("hi")}, opts)
}

func wantKind(t *testing.T, err error, k Kind) *Error {
	t.Helper()

	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want *Error of kind %d", err, k)
	}

	if e.Kind != k {
		t.Fatalf("kind = %d (%v), want %d", e.Kind, e, k)
	}

	return e
}

func waitDead(t *testing.T, a *Agent) {
	t.Helper()

	select {
	case <-a.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("agent still running")
	}
}

func TestHappyPathAntigravityStyle(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{Turns: []fakeacp.Turn{{
		Chunks: []string{"SELECT", " 1"}, Thought: true, Extension: MaxUnknown * 2,
	}}})
	a := start(t, f)

	info := a.Info()
	if info.Name != "Fake ACP" || info.Version != "1.0.0" || len(info.AuthMethods) != 1 {
		t.Errorf("Info = %+v", info)
	}

	if !strings.Contains(string(info.Meta), `"append":true`) {
		t.Errorf("Meta = %s", info.Meta)
	}

	meta := map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": "brief"}}}

	sess, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir, Meta: meta})
	if err != nil {
		t.Fatal(err)
	}

	if got := sess.Models(); len(got) != 4 || got[1].ID != "small-1" || sess.CurrentModel() != "big-1" {
		t.Errorf("Models = %+v, current %q", got, sess.CurrentModel())
	}

	if err = sess.SelectModel(t.Context(), "small-1"); err != nil {
		t.Fatal(err)
	}

	var chunks []string

	res, err := prompt(t, sess, PromptOptions{OnText: func(c string) { chunks = append(chunks, c) }})
	if err != nil {
		t.Fatal(err)
	}

	if res.Text != "SELECT 1" || strings.Join(chunks, "") != "SELECT 1" {
		t.Errorf("Text = %q, chunks %q", res.Text, chunks)
	}

	if res.StopReason != "end_turn" {
		t.Errorf("Result = %+v", res)
	}

	// The extension notifications are known, not unknown (control for MaxUnknown).
	if res.Unknown != 0 || res.Messages < MaxUnknown*2 {
		t.Errorf("Unknown = %d, Messages = %d", res.Unknown, res.Messages)
	}

	got := f.methods(t)
	if !slices.Contains(got, "session/set_model") || slices.Contains(got, "session/set_config_option") {
		t.Errorf("methods = %v", got)
	}

	if !slices.ContainsFunc(f.lines(t), func(l string) bool { return strings.Contains(l, `"append":"brief"`) }) {
		t.Error("session/new did not carry _meta")
	}
}

func TestSelectModelKiroStyle(t *testing.T) {
	t.Parallel()

	f, _, sess := open(t, fakeacp.Script{ModelStyle: "kiro"})

	if got := sess.Models(); len(got) != 3 || got[1].ID != "fast-1" || sess.CurrentModel() != "auto" {
		t.Errorf("Models = %+v, current %q", got, sess.CurrentModel())
	}

	if err := sess.SelectModel(t.Context(), "fast-1"); err != nil {
		t.Fatal(err)
	}

	e := wantKind(t, sess.SelectModel(t.Context(), "big-1"), KindModel)
	if e.Error() != "big-1 unavailable; using fast-1" {
		t.Errorf("message = %q", e.Error())
	}

	got := f.methods(t)
	if slices.Contains(got, "session/set_model") || !slices.Contains(got, "session/set_config_option") {
		t.Errorf("methods = %v", got)
	}
}

// TestSelectModelKiro38 covers Kiro 3.8.0, which lists its models only
// in set_config_option replies: the session learns them from any set.
func TestSelectModelKiro38(t *testing.T) {
	t.Parallel()

	_, _, sess := open(t, fakeacp.Script{ModelStyle: "kiro38"})

	if got := sess.Models(); len(got) != 0 || sess.CurrentModel() != "" {
		t.Errorf("before a set: Models = %+v, current %q", got, sess.CurrentModel())
	}

	if err := sess.SetConfigOption(t.Context(), "autopilot", "off"); err != nil {
		t.Fatal(err)
	}

	if got := sess.Models(); len(got) != 3 || got[1].ID != "fast-1" || sess.CurrentModel() != "auto" {
		t.Errorf("after a set: Models = %+v, current %q", got, sess.CurrentModel())
	}

	if err := sess.SelectModel(t.Context(), "fast-1"); err != nil || sess.CurrentModel() != "fast-1" {
		t.Fatalf("select: %v, current %q", err, sess.CurrentModel())
	}

	wantKind(t, sess.SelectModel(t.Context(), "big-1"), KindModel)
}

// TestSelectEffortKiro covers Kiro's per-model effort levels: the model
// choice lists them in _meta.kiro, the effort option appears once such a
// model is selected, and a level the model lacks changes nothing.
func TestSelectEffortKiro(t *testing.T) {
	t.Parallel()

	_, _, sess := open(t, fakeacp.Script{ModelStyle: "kiro"})

	think := sess.Models()[2]
	if think.ID != "think-1" || !slices.Equal(think.Efforts, []string{"low", "medium", "high"}) || think.DefaultEffort != "medium" {
		t.Fatalf("think-1 = %+v", think)
	}

	wantKind(t, sess.SelectEffort(t.Context(), "high"), KindModel) // auto has no levels

	if err := sess.SelectModel(t.Context(), "think-1"); err != nil || sess.CurrentEffort() != "medium" {
		t.Fatalf("select: %v, effort %q", err, sess.CurrentEffort())
	}

	if err := sess.SelectEffort(t.Context(), "high"); err != nil || sess.CurrentEffort() != "high" {
		t.Fatalf("effort: %v, effort %q", err, sess.CurrentEffort())
	}

	e := wantKind(t, sess.SelectEffort(t.Context(), "xhigh"), KindModel)
	if e.Error() != "effort xhigh unavailable for think-1; using high" || sess.CurrentEffort() != "high" {
		t.Errorf("message = %q, effort %q", e.Error(), sess.CurrentEffort())
	}

	if err := sess.SelectModel(t.Context(), "fast-1"); err != nil || sess.CurrentEffort() != "" {
		t.Errorf("fast-1: %v, effort %q", err, sess.CurrentEffort())
	}
}

// TestWaitModels covers a Kiro whose model catalog loads after the
// session starts: a wait shorter than the load returns the one model
// listed, a longer one returns the catalog from the config update.
func TestWaitModels(t *testing.T) {
	t.Parallel()

	_, _, sess := open(t, fakeacp.Script{ModelStyle: "kiro", CatalogDelayMS: 400})

	if err := sess.SetConfigOption(t.Context(), "autopilot", "off"); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	if got := sess.WaitModels(t.Context(), 50*time.Millisecond); len(got) != 1 || time.Since(start) > time.Second {
		t.Errorf("past the wait: %+v after %v", got, time.Since(start))
	}

	if got := sess.WaitModels(t.Context(), 5*time.Second); len(got) != 3 || got[2].ID != "think-1" {
		t.Errorf("within the wait: %+v", got)
	}
}

func TestStartFailures(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		script fakeacp.Script
		kind   Kind
		text   string
	}{
		{"exit", fakeacp.Script{ExitBeforeInit: 2, Stderr: []string{"boom", "config broken"}}, KindExited, "exited (status 2)"},
		{"garbage", fakeacp.Script{Garbage: true}, KindNotACP, "did not answer as an ACP agent"},
		{"protocol", fakeacp.Script{ProtocolVersion: 2}, KindNotACP, "protocol version 2"},
		{"hang", fakeacp.Script{HangInit: true}, KindStartTimeout, "did not start"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t, c.script)

			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()

			a, err := Start(ctx, f.cmd, Options{})
			if a != nil {
				t.Fatal("Start returned an agent")
			}

			e := wantKind(t, err, c.kind)
			if !strings.Contains(e.Error(), c.text) {
				t.Errorf("message = %q, want %q", e.Error(), c.text)
			}

			if c.kind == KindExited && !slices.Equal(e.Stderr, []string{"boom", "config broken"}) {
				t.Errorf("Stderr = %q", e.Stderr)
			}
		})
	}
}

func TestStartNotFound(t *testing.T) {
	t.Parallel()

	_, err := Start(t.Context(), Command{Path: filepath.Join(t.TempDir(), "kiro-cli")}, Options{})
	if e := wantKind(t, err, KindNotFound); e.Error() != "kiro-cli not found" {
		t.Errorf("message = %q", e.Error())
	}
}

func TestAuthRequiredStopsProcess(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{AuthRequired: true})
	a := start(t, f)

	_, err := a.NewSession(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if e := wantKind(t, err, KindAuth); !strings.Contains(e.Error(), "fake login") || e.Code != -32000 {
		t.Errorf("error = %v (code %d)", e, e.Code)
	}

	waitDead(t, a)
}

func TestToolsRefused(t *testing.T) {
	t.Parallel()

	f, _, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{
		{Permission: true, FSRead: true, ToolCall: true},
		{Permission: true, Chunks: []string{"done"}},
	}})

	_, err := prompt(t, sess, PromptOptions{})
	if e := wantKind(t, err, KindEmpty); e.Tools != 3 || e.Error() != "The agent tried to use tools instead of answering" {
		t.Errorf("error = %v, tools %d", e, e.Tools)
	}

	res, err := prompt(t, sess, PromptOptions{})
	if err != nil || res.Text != "done" || res.Tools != 1 {
		t.Fatalf("second turn = %+v, %v", res, err)
	}

	var outcomes, fs int

	for _, l := range f.lines(t) {
		switch {
		case strings.Contains(l, "permissionOutcome"):
			outcomes++

			if !strings.Contains(l, `"optionId":"no"`) {
				t.Errorf("permission answered %s, want reject_once", l)
			}
		case strings.Contains(l, "fsResult"):
			fs++

			if !strings.Contains(l, `"fsResult":null`) {
				t.Errorf("fs request answered %s, want an error", l)
			}
		}
	}

	if outcomes != 2 || fs != 1 {
		t.Errorf("outcomes = %d, fs = %d", outcomes, fs)
	}
}

func TestEmptyTurn(t *testing.T) {
	t.Parallel()

	_, _, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{" \n"}}}})

	_, err := prompt(t, sess, PromptOptions{})
	if e := wantKind(t, err, KindEmpty); e.Error() != "The agent's reply was empty" {
		t.Errorf("message = %q", e.Error())
	}
}

// An error reply ends the turn: the process stays up and the session is
// usable at once, without the cancel grace.
func TestAgentErrorKeepsProcess(t *testing.T) {
	t.Parallel()

	_, a, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{
		{Error: &fakeacp.RPCError{Code: -32099, Message: "Monthly credits exhausted"}},
		{Chunks: []string{"ok"}},
	}})

	_, err := prompt(t, sess, PromptOptions{})
	if e := wantKind(t, err, KindAgent); e.Error() != "Monthly credits exhausted" {
		t.Errorf("message = %q", e.Error())
	}

	began := time.Now()

	if _, err := prompt(t, sess, PromptOptions{}); err != nil {
		t.Fatal(err)
	}

	if d := time.Since(began); d > time.Second || !a.Alive() {
		t.Errorf("second turn took %s, alive %v", d, a.Alive())
	}
}

func TestReplyBound(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		bytes int
		kind  Kind
	}{{"at", MaxReplyBytes, 0}, {"over", MaxReplyBytes + 1, KindTooLarge}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, _, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{TextBytes: c.bytes}}})

			res, err := prompt(t, sess, PromptOptions{})
			if c.kind == 0 {
				if err != nil || len(res.Text) != c.bytes {
					t.Fatalf("len %d, %v", len(res.Text), err)
				}

				return
			}

			wantKind(t, err, c.kind)
		})
	}
}

func TestLineBound(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		size int
		kill bool
	}{{"under", MaxLineBytes - 4096, false}, {"over", MaxLineBytes, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, a, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{BigLine: c.size, Chunks: []string{"ok"}}}})

			_, err := prompt(t, sess, PromptOptions{})
			if !c.kill {
				if err != nil {
					t.Fatal(err)
				}

				return
			}

			wantKind(t, err, KindMalformed)
			waitDead(t, a)
		})
	}
}

func TestMessageBound(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		flood int
		kind  Kind
	}{{"under", MaxMessages - 10, 0}, {"over", MaxMessages, KindFlood}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, _, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{Flood: c.flood, Chunks: []string{"ok"}}}})

			_, err := prompt(t, sess, PromptOptions{})
			if c.kind == 0 {
				if err != nil {
					t.Fatal(err)
				}

				return
			}

			wantKind(t, err, c.kind)
		})
	}
}

func TestUnknownBound(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		unknown int
		kill    bool
	}{{"at", MaxUnknown, false}, {"over", MaxUnknown + 1, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, a, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{Unknown: c.unknown, Chunks: []string{"ok"}}}})

			res, err := prompt(t, sess, PromptOptions{})
			if !c.kill {
				if err != nil || res.Unknown != c.unknown {
					t.Fatalf("unknown %d, %v", res.Unknown, err)
				}

				return
			}

			wantKind(t, err, KindMalformed)
			waitDead(t, a)
		})
	}
}

func TestDiesMidRequest(t *testing.T) {
	t.Parallel()

	f, _, sess := open(t, fakeacp.Script{
		Stderr: []string{"panic: oops"},
		Turns:  []fakeacp.Turn{{Chunks: []string{"SEL"}, Exit: 3}},
	})

	_, err := prompt(t, sess, PromptOptions{})

	e := wantKind(t, err, KindDied)
	// The agent is named after the test binary, whose name depends on
	// how it was built (acp.test, or a path-derived name in the VM).
	if e.Error() != filepath.Base(f.cmd.Path)+" stopped unexpectedly (status 3)" || !slices.Contains(e.Stderr, "panic: oops") {
		t.Errorf("error = %q, stderr %q", e.Error(), e.Stderr)
	}
}

func TestTimeouts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		turn  fakeacp.Turn
		opts  PromptOptions
		which string
	}{
		{"first text", fakeacp.Turn{DelayMS: 5000, Chunks: []string{"late"}}, PromptOptions{FirstText: 200 * time.Millisecond}, "first text"},
		{"silence", fakeacp.Turn{Chunks: []string{"a", "b"}, ChunkDelayMS: 5000}, PromptOptions{Silence: 200 * time.Millisecond}, "silence"},
		{"total", fakeacp.Turn{Chunks: slices.Repeat([]string{"a"}, 50), ChunkDelayMS: 100}, PromptOptions{Silence: time.Second, Total: 400 * time.Millisecond}, "total"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			f, a, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{c.turn, {Chunks: []string{"next"}}}})

			began := time.Now()
			_, err := prompt(t, sess, c.opts)

			if e := wantKind(t, err, KindTimeout); e.Which != c.which {
				t.Errorf("which = %q, want %q", e.Which, c.which)
			}

			if d := time.Since(began); d > 2*time.Second {
				t.Errorf("timeout took %s", d)
			}

			// The fake honours session/cancel, so the process stays and
			// the next turn gets only its own text.
			res, err := prompt(t, sess, PromptOptions{})
			if err != nil || res.Text != "next" || !a.Alive() {
				t.Fatalf("next turn = %q, %v, alive %v", res.Text, err, a.Alive())
			}

			if !slices.Contains(f.methods(t), "session/cancel") {
				t.Error("no session/cancel sent")
			}
		})
	}
}

// A turn that ignores session/cancel is stopped after the grace; the
// caller is not kept waiting.
func TestCancelGraceStopsProcess(t *testing.T) {
	old := cancelGrace
	cancelGrace = 300 * time.Millisecond

	t.Cleanup(func() { cancelGrace = old })

	_, a, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{"a"}, Hang: true, IgnoreCancel: true}}})

	ctx, cancel := context.WithCancel(t.Context())

	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()

	began := time.Now()
	_, err := sess.Prompt(ctx, []ContentBlock{Text("hi")}, PromptOptions{})

	wantKind(t, err, KindCanceled)

	if d := time.Since(began); d > time.Second {
		t.Errorf("Prompt returned after %s", d)
	}

	waitDead(t, a)
}

func TestTextIsCleaned(t *testing.T) {
	t.Parallel()

	_, _, sess := open(t, fakeacp.Script{Turns: []fakeacp.Turn{{Chunks: []string{"a\nb", "\tc"}, CRLF: true}}})

	res, err := prompt(t, sess, PromptOptions{})
	if err != nil || res.Text != "a\nb\tc" {
		t.Fatalf("Text = %q, %v", res.Text, err)
	}
}

func TestCloseKillsProcessGroup(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{SpawnChild: true})
	a := start(t, f)
	pid := childPID(t, f)

	a.Close()

	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("child %d still running", pid)
		}

		time.Sleep(50 * time.Millisecond)
	}
}

// childPID returns the PID of the child the fake recorded.
func childPID(t *testing.T, f fake) int {
	t.Helper()

	for _, l := range f.lines(t) {
		var m struct {
			Child int `json:"child"`
		}
		if json.Unmarshal([]byte(l), &m) == nil && m.Child != 0 {
			return m.Child
		}
	}

	t.Fatal("no child recorded")

	return 0
}

// A grandchild outside the process group keeps stderr open after the
// agent exits: the start failure waits stderrDrain for the rest of
// stderr, then reports what it has.
func TestEscapedChildHoldsStderr(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{EscapeChild: true, ExitBeforeInit: 3, Stderr: []string{"boom"}})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	began := time.Now()
	a, err := Start(ctx, f.cmd, Options{})
	took := time.Since(began)

	pid := childPID(t, f)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

	if a != nil {
		t.Fatal("Start returned an agent")
	}

	e := wantKind(t, err, KindExited)
	if !slices.Equal(e.Stderr, []string{"boom"}) {
		t.Errorf("Stderr = %q", e.Stderr)
	}

	// The child sleeps a minute; the wait ends at stderrDrain.
	if took < stderrDrain || took > 10*time.Second {
		t.Errorf("Start took %v, want about %v", took, stderrDrain)
	}
}

func TestSessionClose(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		caps []string
		want string
	}{{[]string{"close", "delete"}, "session/delete"}, {[]string{"close"}, "session/close"}, {nil, ""}} {
		t.Run(strings.Join(c.caps, "+"), func(t *testing.T) {
			t.Parallel()

			f, _, sess := open(t, fakeacp.Script{SessionCaps: c.caps})
			sess.Close(t.Context())
			sess.Close(t.Context()) // idempotent

			var got []string

			for _, m := range f.methods(t) {
				if m == "session/delete" || m == "session/close" {
					got = append(got, m)
				}
			}

			if c.want == "" && len(got) != 0 || c.want != "" && !slices.Equal(got, []string{c.want}) {
				t.Errorf("sent %v, want %q", got, c.want)
			}
		})
	}
}

func TestSupervisorReusesProcess(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd})
	t.Cleanup(s.Stop)

	s1, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil {
		t.Fatal(err)
	}

	s2, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil {
		t.Fatal(err)
	}

	if s1.Agent() != s2.Agent() {
		t.Error("second Open started a new process")
	}

	s.Stop()
	waitDead(t, s1.Agent())

	s3, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil || s3.Agent() == s1.Agent() {
		t.Fatalf("Open after Stop = %v", err)
	}
}

// A missing login is not a crash: any number of them never reaches the
// failure limit, so the caller's paced retries keep working.
func TestSupervisorAuthIsNotAFailure(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{AuthRequired: true})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd, MaxFailures: 2})
	t.Cleanup(s.Stop)

	for range 4 {
		_, err := s.Open(t.Context(), SessionParams{})
		wantKind(t, err, KindAuth)
	}
}

func TestSupervisorFailureLimit(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{ExitBeforeInit: 1})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd})

	for i := range DefaultMaxFailures {
		_, err := s.Open(t.Context(), SessionParams{})
		wantKind(t, err, KindExited)

		_ = i
	}

	_, err := s.Open(t.Context(), SessionParams{})
	if e := wantKind(t, err, KindUnavailable); !strings.Contains(e.Error(), "exited (status 1)") {
		t.Errorf("message = %q", e.Error())
	}

	s.Reset()

	_, err = s.Open(t.Context(), SessionParams{})
	wantKind(t, err, KindExited)
}

func TestSupervisorStartTimeout(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{HangNewSession: true})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd, StartTimeout: 300 * time.Millisecond})

	_, err := s.Open(t.Context(), SessionParams{})
	if e := wantKind(t, err, KindStartTimeout); e.Error() != filepath.Base(f.cmd.Path)+" did not start within 300ms" {
		t.Errorf("message = %q", e.Error())
	}

	s.mu.Lock()
	a := s.agent
	s.mu.Unlock()

	waitDead(t, a)
}

func TestSupervisorCallerCancelIsNotAFailure(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{HangInit: true})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd, MaxFailures: 1})

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := s.Open(ctx, SessionParams{})
	wantKind(t, err, KindCanceled)

	if err := s.unavailable(); err != nil {
		t.Errorf("cancel counted as a failure: %v", err)
	}
}

func TestSupervisorIdleStop(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd, IdleTimeout: 200 * time.Millisecond})
	t.Cleanup(s.Stop)

	sess, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil {
		t.Fatal(err)
	}

	// An open session keeps the process through an idle check (control).
	waitIdleChecks(t, s, 1)

	if !sess.Agent().Alive() || s.Pid() == 0 {
		t.Fatal("stopped while a session was open")
	}

	sess.Close(t.Context())
	waitDead(t, sess.Agent())
}

// StopWhenIdle stops the process when its last session closes; a long
// timeout keeps it (control).
func TestSupervisorStopWhenIdle(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		timeout time.Duration
		stops   bool
	}{{"stop when idle", StopWhenIdle, true}, {"keep warm", time.Hour, false}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t, fakeacp.Script{SessionCaps: []string{"delete"}})
			s := NewSupervisor(SupervisorConfig{Command: f.cmd, IdleTimeout: c.timeout})
			t.Cleanup(s.Stop)

			a, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
			if err != nil {
				t.Fatal(err)
			}

			b, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
			if err != nil {
				t.Fatal(err)
			}

			if s.Pid() == 0 {
				t.Fatal("no pid while running")
			}

			// Close hands a last session's close to the idle check
			// before it returns; b stays open, so no check runs and the
			// process stays.
			a.Close(t.Context())

			if n := s.idleChecks.Load(); n != 0 || !b.Agent().Alive() || s.Pid() == 0 {
				t.Fatalf("stopped with a session still open (%d idle checks)", n)
			}

			b.Close(t.Context())

			if c.stops {
				waitDead(t, b.Agent())

				if s.Pid() != 0 {
					t.Error("pid after stop")
				}

				// The delete went out before the process stopped.
				if n := strings.Count(strings.Join(f.methods(t), " "), "session/delete"); n != 2 {
					t.Errorf("%d session/delete calls, want 2", n)
				}

				return
			}

			// The last close ran the idle check, which kept the process.
			waitIdleChecks(t, s, 1)

			if !b.Agent().Alive() || s.Pid() == 0 {
				t.Error("a one-hour keep-warm stopped at once")
			}
		})
	}
}

// waitIdleChecks waits until s ran its idle check at least n times.
func waitIdleChecks(t *testing.T, s *Supervisor, n int64) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); s.idleChecks.Load() < n; {
		if time.Now().After(deadline) {
			t.Fatalf("%d idle checks after 10 s, want %d", s.idleChecks.Load(), n)
		}

		time.Sleep(time.Millisecond)
	}
}

func TestRing(t *testing.T) {
	t.Parallel()

	r := newRing(16)
	_, _ = r.Write([]byte("one\ntwo\n"))

	if got := r.tail(5); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("tail = %q", got)
	}

	_, _ = r.Write([]byte("three\nfour\nfive\n"))

	// The ring holds "ee\nfour\nfive\n"... minus the cut first line.
	if got := r.tail(5); !slices.Equal(got, []string{"four", "five"}) {
		t.Errorf("tail after wrap = %q", got)
	}

	_, _ = r.Write([]byte(strings.Repeat("z", 40)))

	if got := r.tail(5); got != nil {
		t.Errorf("tail of one cut line = %q", got)
	}
}

// TestSupervisorStopWhenIdleCancelThenClose verifies P2-19: cancelling an
// in-flight Prompt and immediately closing the session before the cancelled
// turn finishes draining still triggers onIdle when release() completes so
// the agent subprocess is not orphaned under StopWhenIdle.
func TestSupervisorStopWhenIdleCancelThenClose(t *testing.T) {
	t.Parallel()

	f := newFake(t, fakeacp.Script{
		SessionCaps: []string{"delete"},
		Turns:       []fakeacp.Turn{{Hang: true}},
	})
	s := NewSupervisor(SupervisorConfig{Command: f.cmd, IdleTimeout: StopWhenIdle})
	t.Cleanup(s.Stop)

	sess, err := s.Open(t.Context(), SessionParams{Cwd: f.cmd.Dir})
	if err != nil {
		t.Fatal(err)
	}

	pctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		_, perr := sess.Prompt(pctx, []ContentBlock{Text("hi")}, PromptOptions{})
		done <- perr
	}()

	// Wait until the turn is active on the agent.
	deadline := time.Now().Add(5 * time.Second)
	for {
		sess.Agent().mu.Lock()
		active := sess.Agent().active
		sess.Agent().mu.Unlock()

		if active == 1 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("prompt never became active")
		}

		time.Sleep(time.Millisecond)
	}

	cancel()

	if perr := <-done; perr == nil {
		t.Fatal("cancelled prompt returned nil error")
	}

	// Close immediately while the abandoned turn may still be draining.
	sess.Close(t.Context())
	waitDead(t, sess.Agent())

	if s.Pid() != 0 {
		t.Fatalf("pid = %d after cancel-then-close under StopWhenIdle, want 0", s.Pid())
	}
}

// TestAgentRespondQueueBounds verifies P3-11: outgoing responses are queued
// without blocking read up to maxQueuedReplies, and overflow stops the
// agent cleanly with KindMalformed.
func TestAgentRespondQueueBounds(t *testing.T) {
	t.Parallel()

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer inR.Close()
	defer inW.Close()

	a := &Agent{
		name:   "test-agent",
		stdin:  inW,
		log:    slog.New(slog.DiscardHandler),
		replyQ: make(chan *message, maxQueuedReplies),
	}

	// Control: up to maxQueuedReplies replies queue without failing.
	for i := range maxQueuedReplies {
		a.respond(json.RawMessage(`1`), map[string]int{"i": i}, nil)

		if a.hasFailed() {
			t.Fatalf("failed at queued reply %d (cap %d)", i+1, maxQueuedReplies)
		}
	}

	if len(a.replyQ) != maxQueuedReplies {
		t.Fatalf("replyQ len = %d, want %d", len(a.replyQ), maxQueuedReplies)
	}

	// One reply over capacity stops the agent cleanly with KindMalformed.
	a.respond(json.RawMessage(`99`), nil, &rpcError{Code: codeMethodNotFound, Message: "overflow"})

	a.mu.Lock()
	fail := a.fail
	a.mu.Unlock()

	if fail == nil || fail.Kind != KindMalformed {
		t.Fatalf("overflow fail = %v, want KindMalformed", fail)
	}
}

// With StopWhenIdle, an Open that races the last session's Close gets a
// session whose agent answers: the idle stop never takes an agent that
// Open just handed out.
func TestSupervisorStopWhenIdleKeepsConcurrentOpen(t *testing.T) {
	f := newFake(t, fakeacp.Script{
		SessionCaps: []string{"delete"},
	})
	sup := NewSupervisor(SupervisorConfig{
		Command:     f.cmd,
		IdleTimeout: StopWhenIdle, // used when [ui.compose] keep_warm = "0s"
	})
	defer sup.Stop()

	for round := range 50 {
		s1, err := sup.Open(t.Context(), SessionParams{Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("round %d initial Open: %v", round, err)
		}

		var (
			wg   sync.WaitGroup
			s2   *Session
			err2 error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			s1.Close(t.Context())
		}()

		go func() {
			defer wg.Done()

			s2, err2 = sup.Open(t.Context(), SessionParams{Cwd: t.TempDir()})
		}()

		wg.Wait()

		if err2 != nil {
			t.Fatalf("round %d: Open beside the last session's Close failed: %v", round, err2)
		}

		// The session Open returned is usable: its agent was not stopped.
		_, promptErr := s2.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 2 * time.Second})
		s2.Close(t.Context())

		if promptErr != nil {
			t.Fatalf("round %d: the session Open returned has a stopped agent: %v", round, promptErr)
		}
	}
}

// Stop while an Open starts the agent, then cancelling that Open, leaves
// the supervisor without a process.
func TestSupervisorStopDuringStartLeavesNoProcess(t *testing.T) {
	f := newFake(t, fakeacp.Script{
		HangNewSession: true,
	})
	sup := NewSupervisor(SupervisorConfig{
		Command:      f.cmd,
		StartTimeout: 5 * time.Second,
		IdleTimeout:  10 * time.Minute,
	})

	defer func() {
		sup.mu.Lock()
		a := sup.agent
		sup.mu.Unlock()

		if a != nil {
			a.Close()
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	openDone := make(chan error, 1)

	go func() {
		_, err := sup.Open(ctx, SessionParams{Cwd: t.TempDir()})
		openDone <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for sup.Pid() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	pid := sup.Pid()
	if pid == 0 {
		t.Fatal("agent did not start in time")
	}

	cancel()
	<-openDone

	sup2 := NewSupervisor(SupervisorConfig{
		Command:      f.cmd,
		StartTimeout: 5 * time.Second,
		IdleTimeout:  10 * time.Minute,
	})

	defer func() {
		sup2.mu.Lock()
		a := sup2.agent
		sup2.mu.Unlock()

		if a != nil {
			a.Close()
		}
	}()

	ctx2, cancel2 := context.WithCancel(t.Context())
	done2 := make(chan error, 1)

	go func() {
		_, err := sup2.Open(ctx2, SessionParams{Cwd: t.TempDir()})
		done2 <- err
	}()

	// Call Stop() while Start() is spawning/initializing the child process.
	time.Sleep(2 * time.Millisecond)
	sup2.Stop()

	gotDone2 := false
	deadline = time.Now().Add(3 * time.Second)
	for !gotDone2 && sup2.Pid() == 0 && time.Now().Before(deadline) {
		select {
		case <-done2:
			gotDone2 = true
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}

	cancel2()

	if !gotDone2 {
		select {
		case <-done2:
		case <-time.After(2 * time.Second):
			t.Fatal("Open did not return after cancel2")
		}
	}

	if leakedPid := sup2.Pid(); leakedPid != 0 {
		t.Fatalf("agent PID %d still held after Stop and a cancelled Open", leakedPid)
	}
}

// A cold Open cancelled during session/new still arms the idle stop: the
// agent it started stops after IdleTimeout.
func TestSupervisorCancelledColdOpenStopsWhenIdle(t *testing.T) {
	f := newFake(t, fakeacp.Script{
		HangNewSession: true,
	})
	sup := NewSupervisor(SupervisorConfig{
		Command:      f.cmd,
		StartTimeout: 5 * time.Second,
		IdleTimeout:  40 * time.Millisecond,
	})
	defer sup.Stop()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		_, err := sup.Open(ctx, SessionParams{Cwd: t.TempDir()})
		done <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for sup.Pid() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if sup.Pid() == 0 {
		t.Fatal("agent did not start")
	}

	cancel()
	<-done

	time.Sleep(300 * time.Millisecond)

	if pid := sup.Pid(); pid != 0 {
		t.Fatalf("agent PID %d still alive 300ms after a cancelled cold Open with IdleTimeout 40ms", pid)
	}
}
