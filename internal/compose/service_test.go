package compose

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/acp"
	"github.com/paulourio/bqui/internal/fakeacp"
)

const fakeEnv = "BQUI_FAKEACP"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == MCPFlag {
		os.Exit(RunMCP(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}

	if os.Getenv(fakeEnv) == "1" {
		os.Exit(fakeacp.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}

	os.Exit(m.Run())
}

// fakeService runs profile key as the fake agent with the script. The
// fake inherits the test's environment, where fakeEnv is set.
func fakeService(t *testing.T, key string, s fakeacp.Script, model string) (*Service, string) {
	t.Helper()

	t.Setenv(fakeEnv, "1")

	tmp := t.TempDir()
	script := filepath.Join(tmp, "script.json")
	record := filepath.Join(tmp, "record.jsonl")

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

	set := DefaultSettings()
	set.Agent = key
	set.Agents = map[string]AgentSettings{key: {Command: []string{self, "-script", script, "-record", record}, Model: model}}
	set.FirstText, set.Silence, set.Total = 5*time.Second, 5*time.Second, 10*time.Second

	svc := NewService(ServiceOptions{Dir: filepath.Join(tmp, "compose"), Logger: slog.New(slog.DiscardHandler)})
	svc.Configure(set, "")
	t.Cleanup(svc.Stop)

	return svc, record
}

// received reads the fake's record: the methods and params it got.
func received(t *testing.T, record string) []map[string]json.RawMessage {
	t.Helper()

	f, err := os.Open(record)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var out []map[string]json.RawMessage

	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 4<<20)

	for sc.Scan() {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err == nil {
			out = append(out, m)
		}
	}

	return out
}

func params(t *testing.T, record, method string) []string {
	t.Helper()

	var out []string

	for _, m := range received(t, record) {
		var name string
		_ = json.Unmarshal(m["method"], &name)

		if name == method {
			out = append(out, string(m["params"]))
		}
	}

	return out
}

const stmtDoc = "SELECT 1;\n\nSELECT user_id FROM t GROUP BY user_id;\n"

func stmtRequest(t *testing.T) Request {
	t.Helper()

	s := span(t, stmtDoc, "SELECT user_id FROM t GROUP BY user_id")

	return Request{Doc: stmtDoc, Statement: s, Cursor: s.End, Instruction: "count rows"}
}

// TestServiceKiro38 opens a box on a Kiro that lists its models only in
// set_config_option replies (3.8.0): autopilot goes first, so the
// configured model is selected from that list without a warning.
func TestServiceKiro38(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Prepare's Kiro layout is checked on Linux")
	}

	svc, record := fakeService(t, "kiro", fakeacp.Script{ModelStyle: "kiro38", SessionCaps: []string{"delete"}}, "fast-1")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if box.Warning != "" || box.ModelID() != "fast-1" || len(box.Models()) != 3 {
		t.Errorf("warning %q, model %q, models %+v", box.Warning, box.ModelID(), box.Models())
	}

	got := params(t, record, "session/set_config_option")
	if len(got) != 2 || !strings.Contains(got[0], `"autopilot"`) || !strings.Contains(got[1], `"fast-1"`) {
		t.Errorf("set_config_option %q", got)
	}

	if title, _ := titleItems(svc.StatusMenu()); title != "✦ Kiro · Fast 1" {
		t.Errorf("status title %q", title)
	}
}

// TestServiceKiroColdCatalog opens a box on a Kiro whose model catalog
// has not loaded: its replies list only the current model, and the
// catalog comes as a config_option_update. The box waits for it and
// selects the configured model without a warning.
func TestServiceKiroColdCatalog(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Prepare's Kiro layout is checked on Linux")
	}

	svc, _ := fakeService(t, "kiro", fakeacp.Script{ModelStyle: "kiro38", CatalogDelayMS: 300, SessionCaps: []string{"delete"}}, "fast-1")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if box.Warning != "" || box.ModelID() != "fast-1" || len(box.Models()) != 3 {
		t.Errorf("warning %q, model %q, models %+v", box.Warning, box.ModelID(), box.Models())
	}
}

// TestServiceKiroEffort opens a Kiro box whose settings name a model with
// effort levels: the session selects the model, then the level through
// the effort option, and the status menu shows the levels as a submenu.
// A switch to another level keeps the model.
func TestServiceKiroEffort(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Prepare's Kiro layout is checked on Linux")
	}

	svc, record := fakeService(t, "kiro", fakeacp.Script{ModelStyle: "kiro38", SessionCaps: []string{"delete"}}, "think-1")

	set := svc.Settings()
	a := set.Agents["kiro"]
	a.Effort = "high"
	set.Agents["kiro"] = a
	svc.Configure(set, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if box.Warning != "" || box.ModelID() != "think-1" || box.Effort() != "high" || box.Model() != "Think 1 (High)" {
		t.Errorf("warning %q, model %q at %q (%q)", box.Warning, box.ModelID(), box.Effort(), box.Model())
	}

	got := params(t, record, "session/set_config_option")
	if len(got) != 3 || !strings.Contains(got[1], `"think-1"`) || !strings.Contains(got[2], `"configId":"effortLevel","sessionId":"fake-session-1","value":"high"`) {
		t.Errorf("set_config_option %q", got)
	}

	title, items := titleItems(svc.StatusMenu())
	if menu := menuTitles(items); title != "✦ Kiro · Think 1 (High)" || menu[3] != "✓Think 1▸[Low|Medium|✓High]" {
		t.Errorf("status %q %q", title, menu)
	}

	if lo := items[3].Items[0]; lo.Value != "think-1" || lo.Effort != "low" || lo.Action != MenuModel {
		t.Errorf("level item %+v", lo)
	}

	if err := box.SelectModel(t.Context(), Pick{Model: "think-1", Effort: "low"}); err != nil || box.Effort() != "low" {
		t.Fatalf("switch: %v, effort %q", err, box.Effort())
	}

	if got = params(t, record, "session/set_config_option"); len(got) != 4 || !strings.Contains(got[3], `"value":"low"`) {
		t.Errorf("after the switch, set_config_option %q", got)
	}

	if m, e := svc.SettingModel("kiro", Pick{Model: "think-1", Effort: "low"}); m != "think-1" || e != "low" {
		t.Errorf("SettingModel = %q, %q", m, e)
	}
}

func TestServiceKiro(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("Prepare's Kiro layout is checked on Linux")
	}

	svc, record := fakeService(t, "kiro", fakeacp.Script{
		ModelStyle: "kiro", SessionCaps: []string{"delete"},
		Turns: []fakeacp.Turn{{Chunks: []string{
			"<summary>Counted rows.</summary>\n<replace_sta", "tement>\nSELECT user_id, COUNT(*) AS n FROM t GROUP BY user_id;\n",
			"</replace_statement>",
		}, ChunkDelayMS: 5}},
	}, "fast-1")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}

	if box.Warning != "" || box.Profile().Kind != KindKiro {
		t.Errorf("warning %q, profile %+v", box.Warning, box.Profile())
	}

	var (
		mu     sync.Mutex
		scopes []Scope
	)

	a, err := box.Send(t.Context(), stmtRequest(t), func(p Progress) {
		mu.Lock()
		scopes = append(scopes, p.Scope)
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}

	box.Close()

	if got := a.Prompt.Apply(a.Edit); got != "SELECT 1;\n\nSELECT user_id, COUNT(*) AS n FROM t GROUP BY user_id;\n" ||
		a.Reply.Summary != "Counted rows." || !a.HasEdit {
		t.Errorf("answer %q, summary %q", got, a.Reply.Summary)
	}

	mu.Lock()
	if len(scopes) != 3 || scopes[0] != ScopeNone || scopes[2] != ScopeStatement {
		t.Errorf("progress scopes %v", scopes)
	}
	mu.Unlock()

	// The session asked for bqui's agent; autopilot was turned off, then
	// the model went through the config option.
	if p := params(t, record, "session/new"); len(p) != 1 || !strings.Contains(p[0], `"modeId":"bqui-compose"`) {
		t.Errorf("session/new %q", p)
	}

	cfg := params(t, record, "session/set_config_option")
	if len(cfg) != 2 || !strings.Contains(cfg[0], `"configId":"autopilot"`) || !strings.Contains(cfg[1], `"value":"fast-1"`) {
		t.Errorf("config %q", cfg)
	}

	prompt := params(t, record, "session/prompt")
	if len(prompt) != 1 || !strings.Contains(prompt[0], "⟦STMT⟧SELECT user_id") || strings.Contains(prompt[0], "GoogleSQL practice") {
		t.Errorf("prompt %q", prompt)
	}

	// The box's session is deleted in the background.
	waitFor(t, func() bool { return len(params(t, record, "session/delete")) == 1 })

	agent := filepath.Join(svc.dir, "kiro-ws", ".kiro", "agents", "bqui-compose.md")
	b, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(b), BriefWithTools("", len(box.launch.Session.MCPServers) > 0)) {
		t.Error("Kiro agent file does not contain the complete Compose brief")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// An agent bqui cannot isolate gets the brief in its first prompt only.
func TestServiceOtherAgent(t *testing.T) {
	svc, record := fakeService(t, "local", fakeacp.Script{
		Turns: []fakeacp.Turn{{Chunks: []string{"<answer>It groups by user.</answer>"}}},
	}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	a, err := box.Send(t.Context(), stmtRequest(t), nil)
	if err != nil {
		t.Fatal(err)
	}

	if a.HasEdit || a.Reply.Body != "It groups by user." {
		t.Errorf("answer %+v", a)
	}

	if _, err = box.Refine(t.Context(), "shorter", nil); err != nil {
		t.Fatal(err)
	}

	prompts := params(t, record, "session/prompt")
	if len(prompts) != 2 || !strings.Contains(prompts[0], "GoogleSQL practice") || strings.Contains(prompts[1], "GoogleSQL practice") ||
		!strings.Contains(prompts[1], "Revise your previous answer") {
		t.Errorf("prompts %q", prompts)
	}
}

// Codex gets each session's brief as session/new's systemPrompt and the
// configured model's level through session/set_model. A codex-acp without
// the systemPrompt capability gets the brief in the first prompt instead.
func TestServiceCodex(t *testing.T) {
	for _, caps := range [][]string{{"systemPrompt", "delete"}, {"delete"}} {
		svc, record := fakeService(t, "codex", fakeacp.Script{
			ModelStyle: "codex", SessionCaps: caps,
			Turns: []fakeacp.Turn{{Chunks: []string{"<answer>It groups by user.</answer>"}}},
		}, "deep-1")

		box, err := svc.Open(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}

		if box.Warning != "" || box.ModelID() != "deep-1[high]" || box.Profile().Kind != KindCodex {
			t.Errorf("caps %v: warning %q, model %q, profile %+v", caps, box.Warning, box.ModelID(), box.Profile())
		}

		if got := box.Models(); len(got) != 2 || got[1].ID != "deep-1" || len(got[1].Levels) != 3 ||
			got[1].Levels[0] != (Level{Effort: "minimal", ID: "deep-1[minimal]", Name: "minimal"}) {
			t.Errorf("caps %v: models %+v", caps, got)
		}

		a, err := box.Send(t.Context(), stmtRequest(t), nil)
		if err != nil {
			t.Fatal(err)
		}

		box.Close()

		if a.Reply.Body != "It groups by user." {
			t.Errorf("caps %v: answer %+v", caps, a)
		}

		news, prompts := params(t, record, "session/new"), params(t, record, "session/prompt")
		if len(news) != 1 || len(prompts) != 1 {
			t.Fatalf("caps %v: session/new %q, prompts %q", caps, news, prompts)
		}

		const brief = "GoogleSQL practice"

		want := slices.Contains(caps, "systemPrompt")
		if strings.Contains(news[0], `"systemPrompt":{"mode":"append"`) != want || strings.Contains(news[0], brief) != want ||
			strings.Contains(prompts[0], brief) == want {
			t.Errorf("caps %v: session/new %s\nprompt %s", caps, news[0], prompts[0])
		}

		if got := params(t, record, "session/set_model"); len(got) != 1 || !strings.Contains(got[0], `"deep-1[high]"`) {
			t.Errorf("caps %v: set_model %q", caps, got)
		}
	}
}

func TestServiceModelUnavailable(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{}, "no-such-model")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if !strings.Contains(box.Warning, "no-such-model unavailable") || box.Model() != "Big 1" {
		t.Errorf("warning %q, model %q", box.Warning, box.Model())
	}
}

func TestServiceReplyErrors(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{
		Turns: []fakeacp.Turn{{Chunks: []string{"SELECT 1"}}},
	}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if _, err = box.Send(t.Context(), stmtRequest(t), nil); !errors.Is(err, ErrNoEdit) {
		t.Errorf("no tag: %v", err)
	}

	// Each turn counts, up to MaxTurns.
	for i := 1; i < MaxTurns; i++ {
		_, _ = box.Refine(t.Context(), "again", nil)
	}

	if _, err = box.Refine(t.Context(), "again", nil); !errors.Is(err, ErrTurns) {
		t.Errorf("turn %d: %v", MaxTurns+1, err)
	}
}

func TestServiceAuth(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{AuthRequired: true}, "")

	_, err := svc.Open(t.Context(), "")

	var ae *acp.Error
	if !errors.As(err, &ae) || ae.Kind != acp.KindAuth {
		t.Errorf("err = %v", err)
	}
}

// A settings change stops the CLI; the next box starts a new process.
func TestServiceConfigureRestarts(t *testing.T) {
	svc, record := fakeService(t, "local", fakeacp.Script{}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}

	box.Close()

	set := svc.Settings()
	set.Total = 20 * time.Second
	svc.Configure(set, "")

	if box, err = svc.Open(t.Context(), ""); err != nil {
		t.Fatal(err)
	}

	box.Close()

	if n := len(params(t, record, "initialize")); n != 2 {
		t.Errorf("%d processes started, want 2", n)
	}

	// The same settings again change nothing.
	svc.Configure(set, "")

	if box, err = svc.Open(t.Context(), ""); err != nil {
		t.Fatal(err)
	}

	box.Close()

	if n := len(params(t, record, "initialize")); n != 2 {
		t.Errorf("%d processes started after an unchanged Configure", n)
	}

	// A new model keeps the CLI: the next session selects it.
	set.Agents = map[string]AgentSettings{"local": {Command: set.Agents["local"].Command, Model: "small-1"}}
	svc.Configure(set, "")

	if box, err = svc.Open(t.Context(), ""); err != nil {
		t.Fatal(err)
	}

	if got := box.ModelID(); got != "small-1" {
		t.Errorf("model %q after a model change, want small-1", got)
	}

	box.Close()

	if n := len(params(t, record, "initialize")); n != 2 {
		t.Errorf("%d processes started after a model change, want 2", n)
	}
}

// TestBoxSelectModel switches an open box's model: the session gets
// session/set_model, the box and the status menu report the new model,
// and an unknown model fails without changing it.
func TestBoxSelectModel(t *testing.T) {
	svc, record := fakeService(t, "local", fakeacp.Script{}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	want := []ModelChoice{
		{ID: "big-1", Name: "Big 1"},
		{ID: "small-1", Name: "Small 1"},
		{ID: "deep-1", Name: "Deep 1", Levels: []Level{
			{Effort: "low", ID: "deep-1-low", Name: "Low"}, {Effort: "high", ID: "deep-1-high", Name: "High"},
		}},
	}
	if got := box.Models(); !reflect.DeepEqual(got, want) {
		t.Errorf("models %+v", got)
	}

	// What the settings store for a pick, from the session's models.
	for id, want := range map[string][2]string{
		"deep-1-low": {"deep-1", "low"}, "small-1": {"small-1", ""}, "nope": {"nope", ""},
	} {
		if m, e := svc.SettingModel("local", Pick{Model: id}); m != want[0] || e != want[1] {
			t.Errorf("SettingModel(%q) = %q, %q", id, m, e)
		}
	}

	if err := box.SelectModel(t.Context(), Pick{Model: "small-1"}); err != nil {
		t.Fatal(err)
	}

	if box.ModelID() != "small-1" || box.Model() != "Small 1" {
		t.Errorf("model %q (%q)", box.ModelID(), box.Model())
	}

	if title, _ := titleItems(svc.StatusMenu()); !strings.HasSuffix(title, "· Small 1") {
		t.Errorf("status title %q", title)
	}

	if got := params(t, record, "session/set_model"); len(got) != 1 || !strings.Contains(got[0], `"small-1"`) {
		t.Errorf("set_model %q", got)
	}

	if err := box.SelectModel(t.Context(), Pick{Model: "nope"}); err == nil || box.ModelID() != "small-1" {
		t.Errorf("unknown model: err %v, model %q", err, box.ModelID())
	}
}

// TestOpenEffort opens a box whose settings name a model listed per
// effort level: the session selects that level's ID, and the nearest
// level when the model lacks the effort.
func TestOpenEffort(t *testing.T) {
	for _, c := range []struct{ effort, want string }{
		{"low", "deep-1-low"}, {"", "deep-1-high"}, {"medium", "deep-1-low"}, {"xhigh", "deep-1-high"},
	} {
		svc, record := fakeService(t, "local", fakeacp.Script{}, "deep-1")

		set := svc.Settings()
		a := set.Agents["local"]
		a.Effort = c.effort
		set.Agents["local"] = a
		svc.Configure(set, "")

		box, err := svc.Open(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}

		if box.ModelID() != c.want || box.Warning != "" {
			t.Errorf("effort %q: model %q, warning %q", c.effort, box.ModelID(), box.Warning)
		}

		if got := params(t, record, "session/set_model"); len(got) != 1 || !strings.Contains(got[0], `"`+c.want+`"`) {
			t.Errorf("effort %q: set_model %q", c.effort, got)
		}

		box.Close()
	}
}

func TestServiceResolve(t *testing.T) {
	t.Setenv("PATH", "")

	none := func() *Service {
		return NewService(ServiceOptions{Dir: t.TempDir(), Finder: &Finder{
			Shell: func(context.Context, string) (string, error) { return "", errors.New("no") },
			Dirs:  []string{},
		}})
	}

	svc := none()
	if _, _, err := svc.Resolve(t.Context(), ""); !errors.Is(err, ErrNoCLI) {
		t.Errorf("auto: %v", err)
	}

	var ae *acp.Error
	if _, _, err := svc.Resolve(t.Context(), "agy"); !errors.As(err, &ae) || ae.Kind != acp.KindNotFound || ae.Error() != "agy not found" {
		t.Errorf("named: %v", err)
	}

	set := DefaultSettings()
	set.Agent = AgentOff
	svc.Configure(set, "")

	if _, _, err := svc.Resolve(t.Context(), ""); !errors.Is(err, ErrOff) {
		t.Errorf("off: %v", err)
	}

	if got := svc.Available(t.Context()); got != nil {
		t.Errorf("available %q", got)
	}
}

// keep_warm = "0s" stops the CLI when the last box closes; Agents lists a
// running CLI with its memory, and StopAgents stops it.
func TestServiceKeepWarm(t *testing.T) {
	svc, record := fakeService(t, "local", fakeacp.Script{SessionCaps: []string{"delete"}}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}

	agents := svc.Agents(t.Context())
	if len(agents) != 1 || agents[0].Key != "local" || agents[0].Pid == 0 || agents[0].Bytes <= 0 {
		t.Fatalf("agents %+v", agents)
	}

	// The default keeps the CLI after the box closes (control).
	box.Close()
	time.Sleep(300 * time.Millisecond)

	if len(svc.Agents(t.Context())) != 1 {
		t.Fatal("the CLI stopped with the default keep-warm")
	}

	svc.StopAgents()

	if a := svc.Agents(t.Context()); a != nil {
		t.Fatalf("agents after StopAgents: %+v", a)
	}

	set := svc.Settings()
	set.KeepWarm = 0
	svc.Configure(set, "")

	if box, err = svc.Open(t.Context(), ""); err != nil {
		t.Fatal(err)
	}

	box.Close()
	waitFor(t, func() bool { return svc.Agents(t.Context()) == nil })

	if n := len(params(t, record, "session/delete")); n != 2 {
		t.Errorf("%d session/delete calls, want 2", n)
	}
}

func TestLoadRules(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if err := os.WriteFile(filepath.Join(home, "rules.md"), []byte("Alias tables.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, err := LoadRules("~/rules.md"); err != nil || got != "Alias tables.\n" {
		t.Errorf("got %q, %v", got, err)
	}

	big := filepath.Join(home, "big.md")
	if err := os.WriteFile(big, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(big, MaxRulesBytes); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadRules(big); err != nil {
		t.Errorf("at the bound: %v", err)
	}

	if err := os.Truncate(big, MaxRulesBytes+1); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadRules(big); err == nil || !strings.Contains(err.Error(), "[ui.compose] rules") {
		t.Errorf("over the bound: %v", err)
	}
}

// TestServicePreparedStopsDisplacedSupervisor verifies P2-24: when a
// profile key resolves to a different binary path, prepared stops the
// displaced supervisor instead of leaking its warm subprocess.
func TestServicePreparedStopsDisplacedSupervisor(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{}, "")

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}

	box.Close()

	svc.mu.Lock()
	old := svc.running["local"]
	svc.mu.Unlock()

	if old == nil || old.sup.Pid() == 0 {
		t.Fatalf("expected live supervisor before path change: %+v", old)
	}

	// Symlink the test binary to a distinct path so prepared() treats the
	// binary path as changed for the same profile key.
	altPath := filepath.Join(t.TempDir(), "fake-agent-alt")
	if err := os.Symlink(old.launch.Command.Path, altPath); err != nil {
		t.Fatal(err)
	}

	p := old.launch.Profile
	if _, err := svc.prepared(p, altPath); err != nil {
		t.Fatal(err)
	}

	if pid := old.sup.Pid(); pid != 0 {
		t.Fatalf("displaced supervisor still running with pid %d", pid)
	}
}
