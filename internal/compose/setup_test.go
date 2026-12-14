package compose

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseSettingsDefaults(t *testing.T) {
	s, w := ParseSettings(nil)
	if len(w) > 0 {
		t.Errorf("warnings %q", w)
	}

	if s.Agent != AgentAuto || s.FirstText != DefaultFirstText || s.Silence != DefaultSilence ||
		s.Total != DefaultTotal || !s.SendSchemas || !s.FormatResult || s.Rules != "" || s.KeepWarm != DefaultKeepWarm {
		t.Errorf("defaults %+v", s)
	}
}

func TestParseKeepWarm(t *testing.T) {
	for _, c := range []struct {
		v    any
		want time.Duration
		warn bool
	}{
		{"0s", 0, false},
		{"2m", 2 * time.Minute, false},
		{"24h", MaxKeepWarm, false},
		{"24h1s", DefaultKeepWarm, true},
		{"-1s", DefaultKeepWarm, true},
		{int64(5), DefaultKeepWarm, true},
	} {
		s, w := ParseSettings(map[string]any{"compose": map[string]any{"keep_warm": c.v}})
		if s.KeepWarm != c.want || (len(w) > 0) != c.warn {
			t.Errorf("keep_warm %v: %v, warnings %q", c.v, s.KeepWarm, w)
		}
	}
}

func TestSumTrees(t *testing.T) {
	// 10 is an agent with a child 11 and grandchild 12; 20 is unrelated;
	// 30 and 31 point at each other, as a listing taken mid-exit might.
	listing := "  10     1  1000\n  11    10  2000\n  12    11     4\n  20     1  9999\n  30    31     1\n  31    30     1\nbad line\n"

	got := sumTrees(listing, []int{10, 99})
	if got[10] != (1000+2000+4)<<10 || got[99] != 0 || len(got) != 1 {
		t.Errorf("sums %v", got)
	}
}

func TestParseSettings(t *testing.T) {
	ui := map[string]any{"compose": map[string]any{
		"agent":              "kiro",
		"first_text_timeout": "90s",
		"silence_timeout":    "1h", // over the bound: default kept
		"total_timeout":      int64(5),
		"send_schemas":       false,
		"format_result":      "no",
		"rules":              "~/notes/sql.md",
		"colour":             "red",
		"agents": map[string]any{
			"kiro":   map[string]any{"command": []any{"/opt/kiro/kiro-cli", "acp"}, "model": "claude-sonnet-4.5"},
			"agy":    map[string]any{"model": "claude-opus-5-5", "effort": "xhigh"},
			"agy2":   map[string]any{"command": []any{"agy", "acp"}, "effort": "maximum"},
			"local":  map[string]any{"command": []any{"my-agent", "--acp"}},
			"broken": map[string]any{"model": "x"},
			"bad":    map[string]any{"command": []any{"a", int64(1)}},
		},
	}}

	s, w := ParseSettings(ui)

	if s.Agent != "kiro" || s.FirstText != 90*time.Second || s.Silence != DefaultSilence || s.Total != DefaultTotal ||
		s.SendSchemas || !s.FormatResult || s.Rules != "~/notes/sql.md" {
		t.Errorf("settings %+v", s)
	}

	if a := s.Agents["kiro"]; !slices.Equal(a.Command, []string{"/opt/kiro/kiro-cli", "acp"}) || a.Model != "claude-sonnet-4.5" {
		t.Errorf("kiro override %+v", a)
	}

	if a := s.Agents["agy"]; a.Model != "claude-opus-5-5" || a.Effort != "xhigh" {
		t.Errorf("agy override %+v", a)
	}

	if a := s.Agents["agy2"]; a.Effort != "" {
		t.Errorf("bad effort kept: %+v", a)
	}

	if _, ok := s.Agents["broken"]; ok {
		t.Error("a new profile without a command was kept")
	}

	want := []string{
		"[ui.compose.agents.agy2] effort: use none, minimal, low, medium, high, xhigh, max, ultra, not \"maximum\"",
		"[ui.compose.agents.bad] command: every word of the command must be a non-empty string",
		"[ui.compose.agents.broken] command: a new profile needs a command",
		"[ui.compose] colour: unknown option",
		"[ui.compose] format_result: use true or false",
		"[ui.compose] silence_timeout: use a duration from 1s to 30m0s",
		"[ui.compose] total_timeout: use a duration",
	}
	if len(w) != len(want) {
		t.Fatalf("warnings %q", w)
	}

	for i := range want {
		if !strings.HasPrefix(w[i], want[i]) {
			t.Errorf("warning %d = %q, want prefix %q", i, w[i], want[i])
		}
	}
}

func TestParsePathSetting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	parse := func(v any) ([]string, []string) {
		s, w := ParseSettings(map[string]any{"compose": map[string]any{"path": v}})

		return s.Path, w
	}

	// The file gives []any, the Settings window []string; ~/ is the home
	// folder; repeats collapse.
	for _, v := range []any{
		[]any{"~/.local/bin", "/opt/homebrew/bin/", "/opt/homebrew/bin"},
		[]string{"~/.local/bin", "/opt/homebrew/bin/", "/opt/homebrew/bin"},
	} {
		got, w := parse(v)
		if want := []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin"}; !slices.Equal(got, want) || w != nil {
			t.Errorf("path %v = %q, warnings %q", v, got, w)
		}
	}

	// The profiles carry it.
	s, _ := ParseSettings(map[string]any{"compose": map[string]any{"path": []any{"/opt/x"}}})
	for _, p := range Candidates(s) {
		if !slices.Equal(p.Path, []string{"/opt/x"}) {
			t.Errorf("profile %s path %q", p.Key, p.Path)
		}
	}

	atBound := make([]any, 0, MaxPathDirs+1)
	for i := range MaxPathDirs {
		atBound = append(atBound, fmt.Sprintf("/d%d", i))
	}

	if got, w := parse(atBound); len(got) != MaxPathDirs || w != nil {
		t.Errorf("%d folders: %d kept, warnings %q", MaxPathDirs, len(got), w)
	}

	for _, bad := range []any{
		"/opt/bin",
		[]any{"bin"},
		[]any{"~"},
		[]any{"/opt/bin", int64(1)},
		append(atBound, "/one-more"),
	} {
		if got, w := parse(bad); got != nil || len(w) != 1 || !strings.HasPrefix(w[0], "[ui.compose] path: ") {
			t.Errorf("path %v = %q, warnings %q", bad, got, w)
		}
	}
}

func TestParseSettingsUnknownAgent(t *testing.T) {
	s, w := ParseSettings(map[string]any{"compose": map[string]any{"agent": "gpt"}})
	if s.Agent != AgentAuto || len(w) != 1 || !strings.Contains(w[0], `no profile "gpt"`) {
		t.Errorf("agent %q, warnings %q", s.Agent, w)
	}

	s, _ = ParseSettings(map[string]any{"compose": map[string]any{
		"agent": "local", "agents": map[string]any{"local": map[string]any{"command": []any{"x"}}},
	}})
	if s.Agent != "local" {
		t.Errorf("configured agent %q", s.Agent)
	}
}

func TestCandidates(t *testing.T) {
	keys := func(ps []Profile) []string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Key)
		}

		return out
	}

	s := DefaultSettings()
	if got := keys(Candidates(s)); !slices.Equal(got, []string{"kiro", "agy", "codex"}) {
		t.Errorf("auto: %q", got)
	}

	s.Agent = AgentOff
	if got := Candidates(s); got != nil {
		t.Errorf("off: %v", got)
	}

	s.Agent = "agy"
	s.Agents = map[string]AgentSettings{"agy": {Model: "gemini-3.8-pro"}}

	got := Candidates(s)
	if len(got) != 1 || got[0].Kind != KindAntigravity || got[0].Model != "gemini-3.8-pro" || got[0].Fallback != "" ||
		!slices.Equal(got[0].Command, []string{"agy", "acp"}) {
		t.Errorf("agy override: %+v", got)
	}

	// The override does not leak into the built-in table.
	if b := builtin("kiro"); b.Model != "claude-haiku-5.5" || b.Fallback != "claude-haiku-4.5" || builtin("agy").Model != "gemini-4-hydrogen-low" {
		t.Error("builtin changed")
	}

	s.Agent = "local"
	s.Agents = map[string]AgentSettings{"local": {Command: []string{"my-agent"}}}

	if got := Candidates(s); got[0].Kind != KindOther || got[0].Name != "local" {
		t.Errorf("configured: %+v", got)
	}

	// P2-21: under AgentAuto, custom non-builtin agents appear in sorted
	// order after builtins without duplicating overridden builtins.
	s.Agent = AgentAuto
	s.Agents = map[string]AgentSettings{
		"agy":   {Model: "custom-model"},
		"zebra": {Command: []string{"z-cli"}},
		"alpha": {Command: []string{"a-cli"}},
	}

	if got := keys(Candidates(s)); !slices.Equal(got, []string{"kiro", "agy", "codex", "alpha", "zebra"}) {
		t.Errorf("auto with custom agents = %q, want [kiro agy alpha zebra]", got)
	}
}

func writeExec(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestFinder(t *testing.T) {
	dir := t.TempDir()
	viaShell := filepath.Join(dir, "shell", "kiro-cli")
	inDir := filepath.Join(dir, "bin", "agy")
	writeExec(t, viaShell)
	writeExec(t, inDir)

	calls := 0
	f := &Finder{
		Shell: func(_ context.Context, name string) (string, error) {
			calls++

			if name == "kiro-cli" {
				return viaShell + "\n", nil
			}

			return "", errors.New("not found")
		},
		Dirs: []string{filepath.Join(dir, "bin")},
	}

	ctx := t.Context()

	if got := f.Find(ctx, Profile{Command: []string{"kiro-cli", "acp"}}); got != viaShell {
		t.Errorf("shell lookup = %q", got)
	}

	if got := f.Find(ctx, Profile{Command: []string{"agy"}}); got != inDir {
		t.Errorf("folder lookup = %q", got)
	}

	if got := f.Find(ctx, Profile{Command: []string{"kiro-cli"}}); got != viaShell || calls != 2 {
		t.Errorf("cached lookup = %q after %d shell calls", got, calls)
	}

	if got := f.Find(ctx, Profile{Command: []string{"no-such-agent-cli"}}); got != "" {
		t.Errorf("missing = %q", got)
	}

	// A name that is not a plain word never reaches the shell.
	before := calls
	if got := f.Find(ctx, Profile{Command: []string{"kiro-cli; rm -rf ~"}}); got != "" || calls != before {
		t.Errorf("unsafe name = %q, %d shell calls", got, calls-before)
	}

	// An absolute command is used as is, when it can run.
	if got := f.Find(ctx, Profile{Command: []string{inDir}}); got != inDir {
		t.Errorf("absolute = %q", got)
	}

	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if got := f.Find(ctx, Profile{Command: []string{plain}}); got != "" {
		t.Errorf("not executable = %q", got)
	}

	f.Reset()
	f.Find(ctx, Profile{Command: []string{"kiro-cli"}})

	if calls != before+1 {
		t.Errorf("Reset kept the cache: %d calls", calls-before)
	}

	// The path setting's folders come before the login shell.
	inSetting := filepath.Join(dir, "setting", "kiro-cli")
	writeExec(t, inSetting)
	f.Reset()

	before = calls
	p := Profile{Command: []string{"kiro-cli", "acp"}, Path: []string{filepath.Join(dir, "empty"), filepath.Dir(inSetting)}}

	if got := f.Find(ctx, p); got != inSetting || calls != before {
		t.Errorf("setting lookup = %q after %d shell calls", got, calls-before)
	}
}

// The login shell is cut off at ShellTimeout, and the folders are tried.
func TestFinderShellTimeout(t *testing.T) {
	dir := t.TempDir()
	writeExec(t, filepath.Join(dir, "kiro-cli"))

	f := &Finder{
		Shell: func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()

			return "", ctx.Err()
		},
		Dirs: []string{dir},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if got := f.Find(ctx, Profile{Command: []string{"kiro-cli"}}); got != filepath.Join(dir, "kiro-cli") {
		t.Errorf("got %q", got)
	}
}

func TestLoginShell(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}

	t.Setenv("SHELL", "/bin/sh")

	got, err := loginShell(t.Context(), "sh")
	if err != nil || !filepath.IsAbs(got) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPrepareAntigravity(t *testing.T) {
	dir := t.TempDir()

	// A conversation left from the last launch is removed.
	old := filepath.Join(dir, "agy-home", "conversations", "x.json")
	writeExec(t, old)

	l, err := Prepare(*builtin("agy"), "/usr/bin/agy", dir, Briefs{Compose: "BRIEF"})
	if err != nil {
		t.Fatal(err)
	}

	if _, statErr := os.Stat(old); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("agy-home not emptied")
	}

	if !slices.Equal(l.Command.Args, []string{"acp", "--gemini-dir", filepath.Join(dir, "agy-home")}) ||
		l.Session.Cwd != filepath.Join(dir, "agy-ws") {
		t.Errorf("launch %+v", l)
	}

	// The binary's folder leads PATH, so a script run through env finds
	// its interpreter; the rest of the environment is bqui's.
	t.Setenv("BQUI_PROBE", "kept")

	p0 := *builtin("agy")
	p0.Path = []string{"/opt/agy/bin"}

	if l, err = Prepare(p0, "/usr/bin/agy", dir, Briefs{Compose: "BRIEF"}); err != nil {
		t.Fatal(err)
	}

	sep := string(filepath.ListSeparator)
	if got := envValue(l.Command.Env, "PATH"); !strings.HasPrefix(got, "/opt/agy/bin"+sep+"/usr/bin"+sep) {
		t.Errorf("PATH = %q", got)
	}

	if envValue(l.Command.Env, "BQUI_PROBE") != "kept" || envValue(l.Command.Env, "HOME") != os.Getenv("HOME") {
		t.Error("the environment was not inherited")
	}

	sp := l.Session.Meta["antigravity"].(map[string]any)["systemPrompt"].(map[string]any)["append"]
	if sp != "BRIEF" || l.BriefInPrompt {
		t.Errorf("brief delivery %v, in prompt %v", sp, l.BriefInPrompt)
	}

	if l, err = Prepare(p0, "/usr/bin/agy", dir, Briefs{Compose: "BRIEF", Complete: "GHOST"}); err != nil {
		t.Fatal(err)
	}

	sp = l.Complete.Meta["antigravity"].(map[string]any)["systemPrompt"].(map[string]any)["append"]
	if sp != "GHOST" || l.Complete.Cwd != l.Session.Cwd || len(l.Complete.MCPServers) != 0 {
		t.Errorf("ghost-text session %+v", l.Complete)
	}

	// A command that already names --gemini-dir keeps it.
	p := *builtin("agy")
	p.Command = []string{"agy", "acp", "--gemini-dir", "/elsewhere"}

	if l, _ = Prepare(p, "/usr/bin/agy", dir, Briefs{}); len(l.Command.Args) != 3 {
		t.Errorf("args %q", l.Command.Args)
	}
}

func TestPrepareKiro(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("the test lays out the Linux data folder")
	}

	dir := t.TempDir()
	realHome := t.TempDir()
	data := filepath.Join(realHome, "data")

	t.Setenv("HOME", realHome)
	t.Setenv("XDG_DATA_HOME", data)

	// Without Kiro's data folder there is no link.
	if _, err := Prepare(*builtin("kiro"), "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"}); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(dir, "kiro-home", ".local", "share", "kiro-cli")
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("link without a data folder: %v", err)
	}

	writeExec(t, filepath.Join(data, "kiro-cli", "data.sqlite3"))

	session := filepath.Join(dir, "kiro-home", ".kiro", "sessions", "s.json")
	writeExec(t, session)

	l, err := Prepare(*builtin("kiro"), "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"})
	if err != nil {
		t.Fatal(err)
	}

	if got, linkErr := os.Readlink(link); linkErr != nil || got != filepath.Join(data, "kiro-cli") {
		t.Errorf("link %q, %v", got, linkErr)
	}

	if _, statErr := os.Stat(session); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("~/.kiro of the last launch kept")
	}

	agent, err := os.ReadFile(filepath.Join(dir, "kiro-ws", ".kiro", "agents", "bqui-compose.md"))
	if err != nil || !strings.HasPrefix(string(agent), "---\nname: bqui-compose\n") ||
		!strings.Contains(string(agent), "tools: []\n") || !strings.HasSuffix(string(agent), "---\nBRIEF") {
		t.Errorf("agent file %q, %v", agent, err)
	}

	env := strings.Join(l.Command.Env, "\n")
	if !strings.Contains(env, "HOME="+filepath.Join(dir, "kiro-home")+"\n") ||
		strings.Contains(env, "HOME="+realHome+"\n") ||
		!strings.Contains(env, "XDG_DATA_HOME="+filepath.Join(dir, "kiro-home", ".local", "share")) {
		t.Errorf("env:\n%s", env)
	}

	// The macOS launcher finds kiro-cli-chat in $HOME/.local/bin or PATH.
	bin := filepath.Join(realHome, ".local", "bin")
	var paths []string

	for _, kv := range l.Command.Env {
		if strings.HasPrefix(kv, "PATH=") {
			paths = append(paths, kv)
		}
	}

	sep := string(filepath.ListSeparator)
	if len(paths) != 1 || !strings.HasPrefix(paths[0], "PATH="+bin+sep+"/usr/bin"+sep) {
		t.Errorf("want one PATH starting with ~/.local/bin and the binary's folder, got %q", paths)
	}

	// The path setting's folders come first.
	p := *builtin("kiro")
	p.Path = []string{"/opt/kiro/bin"}

	if l, err = Prepare(p, "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"}); err != nil {
		t.Fatal(err)
	}

	if got := envValue(l.Command.Env, "PATH"); !strings.HasPrefix(got, "/opt/kiro/bin"+sep+bin+sep+"/usr/bin"+sep) {
		t.Errorf("PATH with the setting = %q", got)
	}

	if got, _ := os.Readlink(filepath.Join(dir, "kiro-home", ".local", "bin")); got != "" {
		t.Errorf("bin linked to %q while ~/.local/bin is missing", got)
	}

	if l.Session.Meta["kiro"].(map[string]any)["modeId"] != "bqui-compose" ||
		!slices.Equal(l.Config, [][2]string{{"autopilot", "off"}}) {
		t.Errorf("session %+v, config %v", l.Session, l.Config)
	}

	if l.Complete.Meta["kiro"].(map[string]any)["modeId"] != "bqui-complete" || l.Complete.Cwd != l.Session.Cwd ||
		l.Complete.AllowPermission != nil || len(l.Complete.MCPServers) != 0 {
		t.Errorf("ghost-text session %+v", l.Complete)
	}

	// The data folder moved: the link follows; the real folder is intact.
	data2 := filepath.Join(realHome, "data2")
	writeExec(t, filepath.Join(data2, "kiro-cli", "data.sqlite3"))
	t.Setenv("XDG_DATA_HOME", data2)

	if _, err = Prepare(*builtin("kiro"), "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"}); err != nil {
		t.Fatal(err)
	}

	if got, _ := os.Readlink(link); got != filepath.Join(data2, "kiro-cli") {
		t.Errorf("relinked to %q", got)
	}

	writeExec(t, filepath.Join(bin, "kiro-cli-chat"))

	if _, err = Prepare(*builtin("kiro"), "/usr/bin/kiro-cli", dir, Briefs{Compose: "BRIEF"}); err != nil {
		t.Fatal(err)
	}

	if got, _ := os.Readlink(filepath.Join(dir, "kiro-home", ".local", "bin")); got != bin {
		t.Errorf("bin linked to %q, want %q", got, bin)
	}

	if _, err := os.Stat(filepath.Join(data, "kiro-cli", "data.sqlite3")); err != nil {
		t.Errorf("the old data folder was touched: %v", err)
	}
}

func TestPrepareOther(t *testing.T) {
	dir := t.TempDir()

	l, err := Prepare(Profile{Key: "my/agent", Kind: KindOther, Command: []string{"x", "--acp"}}, "/bin/x", dir, Briefs{Compose: "B"})
	if err != nil {
		t.Fatal(err)
	}

	if !l.BriefInPrompt || l.Session.Cwd != filepath.Join(dir, "my_agent-ws") || l.Session.Meta != nil || l.Complete.Cwd != l.Session.Cwd {
		t.Errorf("launch %+v", l)
	}

	if _, err := Prepare(Profile{Kind: KindOther, Command: []string{"x"}}, "/bin/x", "relative", Briefs{}); err == nil {
		t.Error("a relative folder was accepted")
	}
}

func TestPrepareCodex(t *testing.T) {
	dir := t.TempDir()
	userCodex := t.TempDir()

	t.Setenv("CODEX_HOME", userCodex)
	t.Setenv("BQUI_PROBE", "kept")

	// A session left from the last launch is removed; HOME is kept.
	old := filepath.Join(dir, "codex-home", "sessions", "x.jsonl")
	kept := filepath.Join(dir, "codex-user", ".npm", "cache")
	writeExec(t, old)
	writeExec(t, kept)

	l, err := Prepare(*builtin("codex"), "/usr/bin/codex-acp", dir, Briefs{Compose: "BRIEF", Complete: "GHOST"})
	if err != nil {
		t.Fatal(err)
	}

	if _, statErr := os.Stat(old); !errors.Is(statErr, os.ErrNotExist) {
		t.Error("codex-home not emptied")
	}

	if _, statErr := os.Stat(kept); statErr != nil {
		t.Errorf("codex-user emptied: %v", statErr)
	}

	codexHome := filepath.Join(dir, "codex-home")
	if b, readErr := os.ReadFile(filepath.Join(codexHome, "config.toml")); readErr != nil || string(b) != codexConfig {
		t.Errorf("config.toml %q, %v", b, readErr)
	}

	// The login link is made before the user logs in; Codex then writes
	// through it to the user's own file.
	auth := filepath.Join(codexHome, "auth.json")
	if got, linkErr := os.Readlink(auth); linkErr != nil || got != filepath.Join(userCodex, "auth.json") {
		t.Errorf("auth link %q, %v", got, linkErr)
	}

	for name, want := range map[string]string{
		"CODEX_HOME": codexHome, "HOME": filepath.Join(dir, "codex-user"),
		"NO_BROWSER": "1", "INITIAL_AGENT_MODE": "read-only", "BQUI_PROBE": "kept",
	} {
		if got := envValue(l.Command.Env, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	ws := filepath.Join(dir, "codex-ws")
	if l.Command.Dir != ws || len(l.Command.Args) != 0 || l.BriefInPrompt || len(l.Config) != 0 ||
		l.Session.Cwd != ws || l.Session.SystemPrompt != "BRIEF" || len(l.Session.Meta) != 0 ||
		l.Complete.Cwd != ws || l.Complete.SystemPrompt != "GHOST" || len(l.Complete.MCPServers) != 0 {
		t.Errorf("launch %+v", l)
	}

	// Without CODEX_HOME the user's folder is ~/.codex.
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HOME", home)

	if _, err = Prepare(*builtin("codex"), "/usr/bin/codex-acp", dir, Briefs{}); err != nil {
		t.Fatal(err)
	}

	if got, _ := os.Readlink(auth); got != filepath.Join(home, ".codex", "auth.json") {
		t.Errorf("auth link without CODEX_HOME %q", got)
	}
}

// envValue is the value of name in env, or "".
func envValue(env []string, name string) string {
	n := 0
	v := ""

	for _, kv := range env {
		if rest, ok := strings.CutPrefix(kv, name+"="); ok {
			n++
			v = rest
		}
	}

	if n > 1 {
		return "set more than once"
	}

	return v
}

// TestReadBoundedOutput verifies P3-02: subprocess stdout pipes stop at
// limit via io.LimitReader instead of buffering unbounded output.
func TestReadBoundedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Control: output exactly at limit is not truncated.
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "printf '12345678'")
	out, trunc, err := readBoundedOutput(cmd, 8)
	if err != nil || trunc || string(out) != "12345678" {
		t.Fatalf("at limit: out=%q trunc=%v err=%v", out, trunc, err)
	}

	// Over limit: huge output stops at limit and marks truncated.
	cmd = exec.CommandContext(ctx, "/bin/sh", "-c", "while true; do printf '0123456789abcdef'; done")
	out, trunc, err = readBoundedOutput(cmd, 64)
	if err != nil || !trunc || len(out) != 64 {
		t.Fatalf("over limit: len=%d trunc=%v err=%v", len(out), trunc, err)
	}
}

// A lookup cut short by its context is not remembered: the next lookup
// asks the shell again and finds the binary.
func TestFinderCancelledLookupIsNotCached(t *testing.T) {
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
		t.Fatalf("after a cancelled lookup, Finder.Find returned %q (want %q), shell calls %d", got2, bin, shellCalls)
	}
}
