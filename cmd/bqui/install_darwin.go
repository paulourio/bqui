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

func mustStartSingleInstanceHost(smokeDir string, fake, newInstance bool, library string) *singleInstanceHost {
	inst, forwarded := acquireSingleInstance(smokeDir, fake, newInstance, library)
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

// acquireSingleInstance claims the per-library instance lock or forwards a
// new-window request to the running instance. Smoke runs, fake runs, and
// --new-instance launches bypass it.
func acquireSingleInstance(smokeDir string, fake, newInstance bool, library string) (*instance.Instance, bool) {
	if smokeDir != "" || fake || newInstance {
		return nil, false
	}

	inst, forwarded, err := instance.Acquire(instance.Options{Key: library})
	if err != nil {
		slog.Default().Warn("single-instance check failed; continuing anyway", "err", err)

		return nil, false
	}

	return inst, forwarded
}

// serveSingleInstance connects the primary instance listener to the running
// App, opening and activating a new window on each external launch. Closing
// stop before inst.Close guarantees termination never deadlocks waiting for
// the main thread.
func serveSingleInstance(inst *instance.Instance, bqui *ui.App, stop <-chan struct{}) {
	if inst == nil {
		return
	}

	inst.Serve(func(cmd string) error {
		if cmd != instance.CommandNewWindow {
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

			bqui.NewWindow()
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
