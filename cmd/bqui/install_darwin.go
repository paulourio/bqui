//go:build darwin

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bundle"
	"github.com/paulourio/bqui/internal/instance"
	"github.com/paulourio/bqui/internal/logs"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/ui"
)

const appInstanceKey = "app"

// maybeInstallApp handles --install-app and exits when set.
func maybeInstallApp(install bool, target string) {
	if !install {
		return
	}

	if err := runInstallApp(target); err != nil {
		fmt.Fprintln(os.Stderr, "bqui:", err)
		os.Exit(1)
	}

	os.Exit(0)
}

// runInstallApp builds or updates a macOS .app bundle (default
// ~/Applications/bqui.app) from the running executable so a `go install` build
// gets a persistent Dock icon, Spotlight entry, and auto-syncs on future
// upgrades.
func runInstallApp(target string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locating executable: %w", err)
	}

	if target == "" {
		target, err = bundle.DefaultInstallPath()
		if err != nil {
			return fmt.Errorf("locating ~/Applications: %w", err)
		}
	}

	info := bundle.DefaultInfo(logs.Version(version))
	if err := bundle.Install(exe, target, info); err != nil {
		return err
	}

	fmt.Fprintf(os.Stdout, "Installed %s\n", target)

	return nil
}

// syncInstalledBundle checks whether this process is a self-installed bqui.app
// whose go-installed source binary was upgraded, cloning and re-executing in
// place when needed.
func syncInstalledBundle(smokeDir string) {
	if smokeDir != "" {
		return
	}

	exe, err := os.Executable()
	if err != nil {
		return
	}

	bundle.SyncOnLaunch(exe, bundle.DefaultInfo(logs.Version(version)), syscall.Exec, slog.Default())
}

// singleInstanceHost owns the primary instance listener and coordinates
// deadlock-free shutdown with AppKit's WillTerminate hook.
type singleInstanceHost struct {
	inst      *instance.Instance
	stop      chan struct{}
	closeOnce sync.Once
}

func mustStartSingleInstanceHost(smokeDir string, fake, newInstance bool, openTarget string) *singleInstanceHost {
	inst, forwarded := acquireSingleInstance(smokeDir, fake, newInstance, openTarget)
	if forwarded {
		os.Exit(0)
	}

	return &singleInstanceHost{inst: inst, stop: make(chan struct{})}
}

func (h *singleInstanceHost) Serve(bqui *ui.App) {
	if h == nil {
		return
	}

	serveSingleInstance(h.inst, bqui, h.stop)
}

func (h *singleInstanceHost) Close() {
	if h == nil {
		return
	}

	h.closeOnce.Do(func() {
		close(h.stop)
		_ = h.inst.Close()
	})
}

// resolveForwardTarget turns an explicit CLI folder/file/library argument into
// an absolute path for forwarding to a running primary instance ("" when none
// was explicitly requested).
func resolveForwardTarget(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}

	if strings.HasPrefix(target, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			target = filepath.Join(home, target[2:])
		}
	}

	if isLibraryPathSpec(target) {
		if abs, err := filepath.Abs(target); err == nil {
			return store.CanonicalPath(abs)
		}

		return store.CanonicalPath(target)
	}

	if st, err := os.Stat(target); err == nil && (st.IsDir() || hasDefaultQueryExt(target)) {
		if abs, aerr := filepath.Abs(target); aerr == nil {
			return store.CanonicalPath(abs)
		}
	}

	if libsDir, err := store.DefaultLibrariesDir(); err == nil && store.ValidFolderSegment(target) == nil {
		return filepath.Join(libsDir, target)
	}

	return ""
}

// hasDefaultQueryExt reports whether name ends in one of the default query
// extensions, in any case. The forward runs before the user file is read,
// so an extension only [ui.folders] adds reads as a library name.
func hasDefaultQueryExt(name string) bool {
	lower := strings.ToLower(name)

	return slices.ContainsFunc(store.DefaultQueryExts(), func(ext string) bool { return strings.HasSuffix(lower, ext) })
}

func isLibraryPathSpec(spec string) bool {
	return filepath.IsAbs(spec) || spec == "." || spec == ".." ||
		strings.ContainsRune(spec, '/') || strings.ContainsRune(spec, filepath.Separator) ||
		strings.HasPrefix(spec, "~")
}

// acquireSingleInstance claims the app-wide instance lock or forwards a
// new-window / open-path request to the running instance. Smoke runs, fake
// runs, and --new-instance launches bypass it.
func acquireSingleInstance(smokeDir string, fake, newInstance bool, openTarget string) (*instance.Instance, bool) {
	if smokeDir != "" || fake || newInstance {
		return nil, false
	}

	cmd := instance.CommandNewWindow
	if resolved := resolveForwardTarget(openTarget); resolved != "" {
		if openCmd, err := instance.OpenCommand(resolved); err == nil {
			cmd = openCmd
		}
	}

	inst, forwarded, err := instance.Acquire(instance.Options{Key: appInstanceKey, Command: cmd})
	if err != nil {
		slog.Default().Warn("single-instance check failed; continuing anyway", "err", err)

		return nil, false
	}

	return inst, forwarded
}

// serveSingleInstance connects the primary instance listener to the running
// App, opening or focusing requested folders/files or opening a new window on
// external launches. Closing stop before inst.Close guarantees termination
// never deadlocks waiting for the main thread.
func serveSingleInstance(inst *instance.Instance, bqui *ui.App, stop <-chan struct{}) {
	if inst == nil {
		return
	}

	inst.Serve(func(cmd string) error {
		openPath, isOpen := instance.ParseOpenCommand(cmd)
		if !isOpen && cmd != instance.CommandNewWindow {
			return nil
		}

		done := make(chan struct{})
		objc.Main(func() {
			defer close(done)

			select {
			case <-stop:
				return
			default:
			}

			if isOpen {
				bqui.OpenExternalPath(openPath)
			} else {
				bqui.NewWindow()
			}

			appkit.ActivateApp(bqui.NSApp)
		})

		select {
		case <-done:
			return nil
		case <-stop:
			return errors.New("app terminating")
		}
	})
}

func dockMenuItems(bqui *ui.App) []appkit.MenuItem {
	return []appkit.MenuItem{
		{
			Title: "New Window",
			ID:    "bqui.dockNewWindow",
			Run: func() {
				bqui.NewWindow()
				appkit.ActivateApp(bqui.NSApp)
			},
		},
	}
}
