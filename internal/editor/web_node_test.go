package editor

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func runNodeWebTest(t *testing.T, scriptName string) {
	t.Helper()

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	script := filepath.Join("testdata", scriptName)
	cmd := exec.CommandContext(ctx, node, script, "web")

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out

	if err := cmd.Run(); err != nil {
		t.Fatalf("node %s failed: %v\n%s", script, err, out.String())
	}
}

func TestComposeWebJS(t *testing.T) {
	runNodeWebTest(t, "compose_web_test.mjs")
}

func TestVimWebJS(t *testing.T) {
	runNodeWebTest(t, "vim_web_test.mjs")
}

func TestTrimWebJS(t *testing.T) {
	runNodeWebTest(t, "trim_web_test.mjs")
}

func TestCompletionWebJS(t *testing.T) {
	runNodeWebTest(t, "completion_web_test.mjs")
}

func TestSettingsWebJS(t *testing.T) {
	runNodeWebTest(t, "settings_web_test.mjs")
}
