//go:build darwin

package objc

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"unsafe"
)

// skipInSafeMode skips allocation bounds that only the paths behind the
// safety valve can meet.
func skipInSafeMode(t *testing.T) {
	t.Helper()

	if safeSend {
		t.Skip("BQUI_OBJC_SAFE=1: the fast paths are off")
	}
}

func TestSafeModeFromEnv(t *testing.T) {
	if want := os.Getenv("BQUI_OBJC_SAFE") == "1"; safeSend != want {
		t.Fatalf("safeSend = %v, want %v from the environment", safeSend, want)
	}
}

// TestSafeModeRunsTheSuite runs this package's tests again in a child
// process with the safety valve on, so every parity and round-trip test
// also covers the purego paths the valve falls back to.
func TestSafeModeRunsTheSuite(t *testing.T) {
	if safeSend {
		t.Skip("already the safe-mode run")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.count=1",
		"-test.skip=^TestSafeModeRunsTheSuite$")
	cmd.Env = append(os.Environ(), "BQUI_OBJC_SAFE=1")

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("safe-mode run failed: %v\n%s", err, out)
	}

	if !strings.Contains(string(out), "--- PASS: TestSafeModeFromEnv") {
		t.Fatalf("safe-mode run did not check the valve:\n%s", out)
	}

	t.Logf("safe-mode run: %d tests passed, %d skipped",
		strings.Count(string(out), "--- PASS"), strings.Count(string(out), "--- SKIP"))
}

// TestCallFrameLayout pins the frame layout purego's trampoline expects:
// fn, a1-a32, f1-f8 and the arm64 r8 word.
func TestCallFrameLayout(t *testing.T) {
	const word = unsafe.Sizeof(uintptr(0))

	if got := unsafe.Sizeof(callFrame{}); got != 42*word {
		t.Fatalf("callFrame is %d bytes, want 42 words: re-verify it against purego's syscallArgs", got)
	}

	if off := unsafe.Offsetof(callFrame{}.f); off != 33*word {
		t.Errorf("callFrame.f at byte %d, want word 33", off)
	}
}
