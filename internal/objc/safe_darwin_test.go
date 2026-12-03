//go:build darwin

package objc

import (
	"os"
	"os/exec"
	"runtime"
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
	if want := safeMode(os.Getenv("BQUI_OBJC_SAFE")); safeSend != want {
		t.Fatalf("safeSend = %v, want %v from the environment", safeSend, want)
	}
}

// TestSafeModeOffByDefault checks that, with BQUI_OBJC_SAFE unset, the
// bridge uses its fast paths on every architecture.
func TestSafeModeOffByDefault(t *testing.T) {
	if _, set := os.LookupEnv("BQUI_OBJC_SAFE"); set {
		t.Skip("BQUI_OBJC_SAFE is set")
	}

	if safeSend {
		t.Fatalf("safeSend = true with BQUI_OBJC_SAFE unset on %s, want the fast paths", runtime.GOARCH)
	}
}

func TestSafeModeDefaults(t *testing.T) {
	cases := []struct {
		env  string
		want bool
		warn bool
	}{
		{"", false, false},
		{"0", false, false},
		{"1", true, false},
		{"yes", false, true},
		{"true", false, true},
		{"1 ", false, true},
	}
	for _, c := range cases {
		if got := safeMode(c.env); got != c.want {
			t.Errorf("safeMode(%q) = %v, want %v", c.env, got, c.want)
		}

		if w := safeModeWarning(c.env); (w != "") != c.warn {
			t.Errorf("safeModeWarning(%q) = %q, want a warning: %v", c.env, w, c.warn)
		}
	}
}

// TestSafeModeRunsTheSuite runs this package's tests again in a child
// process with the safety valve on, so every parity and round-trip test
// covers both the fast paths and the purego paths the valve falls back to.
func TestSafeModeRunsTheSuite(t *testing.T) {
	if _, set := os.LookupEnv("BQUI_OBJC_SAFE"); set {
		t.Skip("BQUI_OBJC_SAFE is set: this is the child run, or the caller chose a mode")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.count=1",
		"-test.skip=^TestSafeModeRunsTheSuite$")
	const flipped = "BQUI_OBJC_SAFE=1"

	cmd.Env = append(os.Environ(), flipped)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run with %s failed: %v\n%s", flipped, err, out)
	}

	if !strings.Contains(string(out), "--- PASS: TestSafeModeFromEnv") {
		t.Fatalf("run with %s did not check the valve:\n%s", flipped, out)
	}

	t.Logf("run with %s: %d tests passed, %d skipped", flipped,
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
