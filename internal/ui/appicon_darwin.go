//go:build darwin

package ui

import (
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/appkit"
)

// applyAppIcon sets the Dock and app-switcher icon for pref
// ([ui.appearance] icon: "auto", "default", or "christmas"). Inside an
// app bundle, "auto" outside December leaves the bundle's AppIcon.icns
// alone until the user overrides it, so a bundle built with a fixed
// variant keeps its icon by default. Outside a bundle (go install)
// macOS shows a generic icon unless we always set one.
func (a *App) applyAppIcon(pref string) {
	want := appicon.Resolve(pref, time.Now())
	if want == a.appliedIcon {
		return
	}

	if a.appliedIcon == "" && appkit.Bundled() && pref == appicon.Auto && want == appicon.Default {
		return
	}

	icns, err := appicon.ICNSFor(want)
	if err != nil {
		slog.Default().Warn("app icon not set; keeping current icon", "variant", want, "err", err)

		return
	}

	if !appkit.SetAppIcon(a.NSApp, icns) {
		slog.Default().Warn("app icon not set: AppKit could not read it", "variant", want)

		return
	}

	a.appliedIcon = want
}
