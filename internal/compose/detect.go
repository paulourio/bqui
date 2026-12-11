package compose

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ShellTimeout bounds the login-shell lookup of a binary.
const ShellTimeout = 3 * time.Second

// ErrNoCLI is the box's text when no profile's binary was found.
const ErrNoCLI RequestError = "No agent found: install kiro-cli, agy or codex-acp, or set [ui.compose] agent"

// ErrOff reports Compose turned off with agent = "off".
const ErrOff RequestError = "Compose is off. Turn it on in Settings or Query ▸ Compose Agent."

// Finder looks up agent binaries. An app started from Finder does not
// inherit the shell's PATH, so after an absolute path from the settings it
// tries the folders of the path setting, asks the user's login shell, then
// tries the usual install folders. It caches results for the launch;
// Reset forgets them, as Configure does when the path setting changes.
type Finder struct {
	// Shell runs the login-shell lookup; nil uses $SHELL.
	Shell func(ctx context.Context, name string) (string, error)
	// Dirs are the fixed folders tried last; nil uses the defaults.
	Dirs []string

	mu    sync.Mutex
	cache map[string]string // name → path, "" when not found
	gen   int
}

// plainName is a binary name safe to put in a shell command line.
var plainName = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// Find returns the absolute path of the profile's program, or "" when it
// is not found. It may block up to ShellTimeout, so it never runs on the
// main thread.
func (f *Finder) Find(ctx context.Context, p Profile) string {
	if len(p.Command) == 0 {
		return ""
	}

	name := p.Command[0]
	if filepath.IsAbs(name) {
		if executable(name) {
			return name
		}

		return ""
	}

	f.mu.Lock()
	path, ok := f.cache[name]
	gen := f.gen
	f.mu.Unlock()

	if ok {
		return path
	}

	path = f.lookup(ctx, name, p.Path)
	if path == "" && ctx.Err() != nil {
		return ""
	}

	f.mu.Lock()
	if f.gen == gen {
		if f.cache == nil {
			f.cache = map[string]string{}
		}

		f.cache[name] = path
	}
	f.mu.Unlock()

	return path
}

// Reset forgets the cached lookups: after a settings change, or Retry.
func (f *Finder) Reset() {
	f.mu.Lock()
	f.cache = nil
	f.gen++
	f.mu.Unlock()
}

func (f *Finder) lookup(ctx context.Context, name string, first []string) string {
	if !plainName.MatchString(name) {
		return ""
	}

	for _, d := range first {
		if p := filepath.Join(d, name); executable(p) {
			return p
		}
	}

	shell := f.Shell
	if shell == nil {
		shell = loginShell
	}

	sctx, cancel := context.WithTimeout(ctx, ShellTimeout)
	path, err := shell(sctx, name)

	cancel()

	if path = strings.TrimSpace(path); err == nil && filepath.IsAbs(path) && executable(path) {
		return path
	}

	dirs := f.Dirs
	if dirs == nil {
		dirs = defaultDirs()
	}

	for _, d := range dirs {
		if p := filepath.Join(d, name); executable(p) {
			return p
		}
	}

	if p, err := exec.LookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil && executable(abs) {
			return abs
		}
	}

	return ""
}

// loginShellMaxBytes caps stdout read from the login-shell probe.
const loginShellMaxBytes = 4096

// loginShell asks $SHELL -l for the binary, as a terminal would find it.
func loginShell(ctx context.Context, name string) (string, error) {
	sh := os.Getenv("SHELL")
	if sh == "" || !filepath.IsAbs(sh) {
		return "", exec.ErrNotFound
	}

	// The name goes in as $1, never as shell code; the shell is the user's
	// own login shell, which the lookup exists to ask.
	cmd := exec.CommandContext(ctx, sh, "-l", "-c", `command -v "$1"`, "bqui", name) //nolint:gosec // see above

	cmd.Stdin = nil
	cmd.WaitDelay = time.Second

	out, _, err := readBoundedOutput(cmd, loginShellMaxBytes)

	// A login profile may print banners; the path is the last line.
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")

	return lines[len(lines)-1], err
}

func defaultDirs() []string {
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append([]string{filepath.Join(home, ".local", "bin")}, dirs...)
	}

	return dirs
}

func executable(path string) bool {
	st, err := os.Stat(path)

	return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
}
