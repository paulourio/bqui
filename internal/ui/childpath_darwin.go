//go:build darwin

package ui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/compose"
)

const (
	childCmdWaitDelay   = 200 * time.Millisecond
	childCmdMaxOutBytes = 32 << 10
)

// envWithPath returns a copy of base with PATH set to path.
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

// lookPathIn searches path for an executable regular file named bin without
// relying on process-wide os.Getenv("PATH").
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

// runBoundedChild runs name with args and explicit env, capping stdout to
// childCmdMaxOutBytes and bounding post-exit pipe drain with childCmdWaitDelay.
func runBoundedChild(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	//nolint:gosec // G204: callers pass the resolved gcloud binary or user login shell with fixed arguments.
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Stdin = nil
	cmd.WaitDelay = childCmdWaitDelay

	if env != nil {
		cmd.Env = env
	}

	pr, pw := io.Pipe()
	cmd.Stdout = pw

	var (
		out  []byte
		rerr error
		done = make(chan struct{})
	)

	go func() {
		defer close(done)

		out, rerr = io.ReadAll(io.LimitReader(pr, childCmdMaxOutBytes+1))
		_ = pr.Close()

		if int64(len(out)) > childCmdMaxOutBytes {
			out = out[:childCmdMaxOutBytes]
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

// defaultProjectWithPath resolves the active GCP billing project from
// environment variables or gcloud using the atomically resolved child PATH.
func defaultProjectWithPath(ctx context.Context, getPath func() string) string {
	for _, env := range []string{"GOOGLE_CLOUD_PROJECT", "CLOUDSDK_CORE_PROJECT"} {
		if p := os.Getenv(env); p != "" {
			return p
		}
	}

	path := getPath()
	bin, ok := lookPathIn(path, "gcloud")
	if !ok {
		return ""
	}

	out, err := runBoundedChild(ctx, envWithPath(os.Environ(), path), bin, "config", "get", "project")
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(out))
}

// composeFinderWithPath builds a compose.Finder that searches getPath() before
// falling back to a bounded login-shell lookup with getPath() in cmd.Env.
func composeFinderWithPath(getPath func() string) *compose.Finder {
	return &compose.Finder{
		Shell: func(ctx context.Context, name string) (string, error) {
			path := getPath()
			if bin, ok := lookPathIn(path, name); ok {
				return bin, nil
			}

			sh := os.Getenv("SHELL")
			if sh == "" || !filepath.IsAbs(sh) {
				return "", exec.ErrNotFound
			}

			out, err := runBoundedChild(ctx, envWithPath(os.Environ(), path), sh, "-l", "-c", `command -v "$1"`, "bqui", name)
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")

			return lines[len(lines)-1], err
		},
	}
}
