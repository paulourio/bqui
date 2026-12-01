//go:build darwin

package ui

import (
	"log/slog"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// setIconOutsideBundle gives bqui its icon in the Dock and the app
// switcher when it runs outside an app bundle, as go install leaves it.
// A bundle needs nothing: macOS reads the icon from its Info.plist.
func setIconOutsideBundle(nsApp objc.ID) {
	if appkit.Bundled() {
		return
	}

	icns, err := appicon.ICNS()
	if err != nil {
		slog.Default().Warn("app icon not set; the Dock shows a generic one", "err", err)

		return
	}

	if !appkit.SetIconOutsideBundle(nsApp, icns) {
		slog.Default().Warn("app icon not set: AppKit could not read it; the Dock shows a generic one")
	}
}
