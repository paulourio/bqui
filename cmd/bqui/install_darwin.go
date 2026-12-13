//go:build darwin

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bundle"
	"github.com/paulourio/bqui/internal/instance"
	"github.com/paulourio/bqui/internal/logs"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

const appInstanceKey = "app"

var (
	errAppTerminating = errors.New("app terminating")
	errMainBusy       = errors.New("main thread busy")
)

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

func mustStartSingleInstanceHost(smokeDir string, fake, newInstance bool, openTarget string, initialFiles []string) *singleInstanceHost {
	inst, forwarded := acquireSingleInstance(smokeDir, fake, newInstance, openTarget, initialFiles)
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

// acquireSingleInstance claims the app-wide instance lock or forwards a
// new-window / open-path request to the running instance. Smoke runs, fake
// runs, and --new-instance launches bypass it.
func acquireSingleInstance(smokeDir string, fake, newInstance bool, openTarget string, initialFiles []string) (*instance.Instance, bool) {
	if smokeDir != "" || fake || newInstance {
		return nil, false
	}

	// The forward runs before the launch reads the user file; a path with
	// a configured query extension needs it.
	var exts []string
	if openTarget != "" || len(initialFiles) > 0 {
		exts = userQueryExts(configLoader(smokeDir))
	}

	cmds, refused := forwardCommands(openTarget, initialFiles, exts)

	inst, forwarded, err := instance.Acquire(instance.Options{Key: appInstanceKey, Commands: cmds})
	if err != nil {
		slog.Default().Warn("single-instance check failed; continuing anyway", "err", err)

		return nil, false
	}

	// The first instance opens every path itself; a running one cannot be
	// sent a path with a line break or NUL, or a too long one, so say which
	// ones it left out.
	if forwarded && len(refused) > 0 {
		fatal(fmt.Errorf("the running bqui cannot be sent %q (a line break, NUL, or too long); open them from the File menu", refused))
	}

	return inst, forwarded
}

// serveSingleInstance connects the primary instance listener to the running
// App, opening or focusing requested folders/files or opening a new window on
// external launches. Closing stop before inst.Close guarantees termination
// never deadlocks waiting for the main thread, and the handler dispatches
// with objc.TryMain, which never waits at the queue's bound, because
// inst.Close (on the main thread) waits for the handler.
func serveSingleInstance(inst *instance.Instance, bqui *ui.App, stop <-chan struct{}) {
	if inst == nil {
		return
	}

	inst.Serve(func(cmd string) error {
		openPath, isOpen := instance.ParseOpenCommand(cmd)
		if !isOpen && cmd != instance.CommandNewWindow {
			return nil
		}

		select {
		case <-stop:
			return errAppTerminating
		default:
		}

		done := make(chan struct{})
		queued := objc.TryMain(func() {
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
		if !queued {
			return errMainBusy
		}

		select {
		case <-done:
			return nil
		case <-stop:
			return errAppTerminating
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
