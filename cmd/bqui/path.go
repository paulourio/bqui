package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqlang/catalog"
)

const (
	shellPathTimeout   = 10 * time.Second
	shellPathWaitDelay = 200 * time.Millisecond
	maxShellPathBytes  = 32 << 10
)

// guiPathStore holds the resolved GUI PATH without mutating process-wide C
// environ after startup.
type guiPathStore struct {
	val atomic.Pointer[string]
}

// Get returns the most recently resolved PATH, or the inherited PATH if unset.
func (s *guiPathStore) Get() string {
	if p := s.val.Load(); p != nil {
		return *p
	}

	return os.Getenv("PATH")
}

// Set atomically publishes a resolved PATH.
func (s *guiPathStore) Set(p string) {
	s.val.Store(&p)
}

// probeLoginShellPath asks sh for its login PATH with bounded stdout and a
// short WaitDelay so background daemons spawned by shell profiles cannot hang
// the probe indefinitely.
func probeLoginShellPath(ctx context.Context, sh string) (string, error) {
	if sh == "" || !filepath.IsAbs(sh) {
		return "", exec.ErrNotFound
	}

	out, err := runBoundedCmd(ctx, nil, sh, "-l", "-c", `printf %s "$PATH"`)

	return strings.TrimSpace(string(out)), err
}

// currentLoginShellPath resolves the current user's $SHELL login PATH.
func currentLoginShellPath(ctx context.Context) (string, error) {
	return probeLoginShellPath(ctx, os.Getenv("SHELL"))
}

// runBoundedCmd executes name with args, reading at most maxShellPathBytes
// from stdout via io.LimitReader and bounding post-exit pipe drain with
// shellPathWaitDelay.
func runBoundedCmd(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	//nolint:gosec // G702: runs the user's absolute login shell or resolved gcloud binary with fixed arguments.
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Stdin = nil
	cmd.WaitDelay = shellPathWaitDelay

	if env != nil {
		cmd.Env = env
	}

	// An io.Pipe (non-*os.File) makes os/exec manage the OS stdout pipe and
	// enforce cmd.WaitDelay if a grandchild inherits stdout after exit.
	pr, pw := io.Pipe()
	cmd.Stdout = pw

	var (
		out  []byte
		rerr error
		done = make(chan struct{})
	)

	go func() {
		defer close(done)

		out, rerr = io.ReadAll(io.LimitReader(pr, maxShellPathBytes+1))
		_ = pr.Close()

		if int64(len(out)) > maxShellPathBytes {
			out = out[:maxShellPathBytes]
			cancel()
		}
	}()

	err := cmd.Run()
	_ = pw.Close()
	<-done

	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}

	if err != nil {
		return out, err
	}

	if rerr != nil && !errors.Is(rerr, io.ErrClosedPipe) {
		return out, rerr
	}

	return out, nil
}

// envWithPath returns a copy of base with PATH replaced (or appended) by path.
func envWithPath(base []string, path string) []string {
	out := slices.Clone(base)
	entry := "PATH=" + path

	for i, kv := range out {
		if strings.HasPrefix(kv, "PATH=") {
			out[i] = entry

			return out
		}
	}

	return append(out, entry)
}

// lookPathIn searches a colon-separated PATH string for an executable file
// named bin without reading process-wide os.Getenv("PATH").
func lookPathIn(path, bin string) (string, bool) {
	if bin == "" {
		return "", false
	}

	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}

		cand := filepath.Join(dir, bin)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && info.Mode().Perm()&0o111 != 0 {
			return cand, true
		}
	}

	return "", false
}

// tokenProviderWithPath wraps base so that if ADC and the inherited PATH fail
// to locate gcloud, it retries gcloud auth print-access-token using the
// atomically resolved login PATH in cmd.Env.
func tokenProviderWithPath(base catalog.TokenProvider, getPath func() string) catalog.TokenProvider {
	return func(ctx context.Context) (string, error) {
		tok, err := base(ctx)
		if err == nil || getPath == nil {
			return tok, err
		}

		if !errors.Is(err, exec.ErrNotFound) && !strings.Contains(err.Error(), "gcloud") {
			return "", err
		}

		path := getPath()
		bin, ok := lookPathIn(path, "gcloud")
		if !ok {
			return "", err
		}

		out, gerr := runBoundedCmd(ctx, envWithPath(os.Environ(), path),
			bin, "auth", "print-access-token")
		if gerr != nil {
			return "", err
		}

		if t := strings.TrimSpace(string(out)); t != "" {
			return t, nil
		}

		return "", err
	}
}

// pathRefreshGate coordinates async login-shell PATH completion with AppKit's
// DidFinishLaunching and WillTerminate hooks so RefreshChildPath runs only
// after launch completes and never once termination begins.
type pathRefreshGate struct {
	mu          sync.Mutex
	launched    bool
	terminating bool
	dispatch    func(func())
	refresh     func()
}

func (g *pathRefreshGate) onPathUpdated() {
	g.mu.Lock()
	shouldRun := g.launched && !g.terminating && g.dispatch != nil && g.refresh != nil
	dispatch, refresh := g.dispatch, g.refresh
	g.mu.Unlock()

	if shouldRun {
		dispatch(func() {
			g.mu.Lock()
			ok := !g.terminating
			g.mu.Unlock()

			if ok {
				refresh()
			}
		})
	}
}

func (g *pathRefreshGate) markLaunched(dispatch func(func()), refresh func()) {
	g.mu.Lock()
	g.launched = true
	g.dispatch = dispatch
	g.refresh = refresh
	g.mu.Unlock()
}

func (g *pathRefreshGate) markTerminating() {
	g.mu.Lock()
	g.terminating = true
	g.mu.Unlock()
}
