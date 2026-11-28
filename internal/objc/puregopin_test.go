package objc

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPuregoVersionPinned fails when purego is bumped: callFrame
// (call_darwin.go) mirrors the private argument block of purego's syscallX
// trampoline, which may change between versions. It runs on every OS, so
// the host tests catch the bump before any darwin build does.
func TestPuregoVersionPinned(t *testing.T) {
	mod, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	if errors.Is(err, fs.ErrNotExist) {
		// A test binary copied away from the source tree (make vm-test).
		t.Skip("go.mod not found: the host run checks the pin")
	}

	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(mod), "github.com/ebitengine/purego v0.11.3\n") {
		t.Fatal("purego is no longer v0.11.3: re-verify callFrame and send in call_darwin.go " +
			"against purego's syscall.go and sys_*.s, then update this pin")
	}
}
