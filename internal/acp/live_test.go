//go:build live

package acp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The live tests drive the real CLIs with the login on this machine:
//
//	go test -tags live -run TestLive -v ./internal/acp/
//
// Each Kiro run spends about 0.01 credits on the free tier's 50.

const liveRule = "You are the SQL assistant of the bqui editor. You have no tools. " +
	"End every answer with the marker [bqui]."

func liveRun(t *testing.T, cmd Command, params SessionParams, model string, config map[string]string) {
	t.Helper()

	s := NewSupervisor(SupervisorConfig{Command: cmd})
	t.Cleanup(s.Stop)

	sess, err := s.Open(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.WithoutCancel(t.Context()))

	info := sess.Agent().Info()
	t.Logf("agent %q %q, session caps %v, models %d, current %q",
		info.Name, info.Version, info.SessionCapabilities, len(sess.Models()), sess.CurrentModel())

	if err = sess.SelectModel(t.Context(), model); err != nil {
		t.Fatal(err)
	}

	for k, v := range config {
		if err = sess.SetConfigOption(t.Context(), k, v); err != nil {
			t.Fatalf("%s=%s: %v", k, v, err)
		}
	}

	res, err := sess.Prompt(t.Context(), []ContentBlock{Text("What is 2+2? Answer in one line.")},
		PromptOptions{FirstText: 60 * time.Second, Silence: 30 * time.Second, Total: 180 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("first text %s, total %s, messages %d, unknown %d, tools %d, usage %+v: %q",
		res.FirstText.Round(time.Millisecond), res.Elapsed.Round(time.Millisecond),
		res.Messages, res.Unknown, res.Tools, res.Usage, res.Text)

	if !strings.Contains(res.Text, "4") || !strings.Contains(res.Text, "[bqui]") {
		t.Errorf("reply ignored the question or bqui's instructions: %q", res.Text)
	}

	if res.Tools != 0 || res.Unknown != 0 {
		t.Errorf("tools %d, unknown %d", res.Tools, res.Unknown)
	}
}

func lookPath(t *testing.T, name string) string {
	t.Helper()

	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not installed", name)
	}

	return p
}

// TestLiveAntigravity isolates agy with an empty --gemini-dir and appends
// the rule to its system prompt.
func TestLiveAntigravity(t *testing.T) {
	bin := lookPath(t, "agy")
	dir := t.TempDir()

	liveRun(t,
		Command{Path: bin, Args: []string{"acp", "--gemini-dir", filepath.Join(dir, "agy-home")}, Dir: dir},
		SessionParams{Cwd: dir, Meta: map[string]any{
			"antigravity": map[string]any{"systemPrompt": map[string]any{"append": liveRule}},
		}},
		"gemini-4-hydrogen-low", nil)
}

// TestLiveKiro isolates kiro-cli with its own HOME, keeping the login
// through a link to the real data folder, and selects a workspace agent
// with no tools whose body is the rule.
func TestLiveKiro(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the data-folder link below is the Linux layout")
	}

	bin := lookPath(t, "kiro-cli")

	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(realHome, ".local", "share")
	}

	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	ws := filepath.Join(dir, "ws")

	mustMkdir(t, filepath.Join(home, ".local", "share"))
	mustMkdir(t, filepath.Join(ws, ".kiro", "agents"))

	if err := os.Symlink(filepath.Join(data, "kiro-cli"), filepath.Join(home, ".local", "share", "kiro-cli")); err != nil {
		t.Fatal(err)
	}

	agent := "---\nname: bqui-compose\ndescription: bqui Compose\ntools: []\nincludeMcpJson: false\nincludePowers: false\n---\n" + liveRule + "\n"
	if err := os.WriteFile(filepath.Join(ws, ".kiro", "agents", "bqui-compose.md"), []byte(agent), 0o600); err != nil {
		t.Fatal(err)
	}

	env := []string{"HOME=" + home, "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share")}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "XDG_DATA_HOME=") {
			env = append(env, kv)
		}
	}

	liveRun(t,
		Command{Path: bin, Args: []string{"acp"}, Dir: ws, Env: env},
		SessionParams{Cwd: ws, Meta: map[string]any{"kiro": map[string]any{"modeId": "bqui-compose"}}},
		"claude-haiku-4.5", map[string]string{"autopilot": "off"})
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()

	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
}
