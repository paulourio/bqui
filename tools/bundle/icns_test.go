package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/appicon"
	"github.com/paulourio/bqui/internal/bundle"
)

// TestBundleHasAppIcon checks that the bundle carries the icon and that
// Info.plist names it.
func TestBundleHasAppIcon(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bqui-bin")

	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	app := filepath.Join(dir, "bqui.app")
	if err := bundle.Build(exe, app, "", bundle.Info{Name: "bqui", Exe: "bqui", ID: "x.y", Version: "1.0.0", MinOS: "26.0"}); err != nil {
		t.Fatal(err)
	}

	icns, err := os.ReadFile(filepath.Join(app, "Contents", "Resources", "AppIcon.icns"))
	if err != nil {
		t.Fatal(err)
	}

	if want, _ := appicon.ICNS(); !bytes.Equal(icns, want) {
		t.Error("AppIcon.icns differs from the packed icon")
	}

	plist, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(plist), "<key>CFBundleIconFile</key><string>AppIcon</string>") {
		t.Error("Info.plist does not name AppIcon as CFBundleIconFile")
	}

	xmasApp := filepath.Join(dir, "bqui-xmas.app")
	xmasInfo := bundle.Info{Name: "bqui", Exe: "bqui", ID: "x.y", Version: "1.0.0", MinOS: "26.0", Icon: appicon.Christmas}
	if err = bundle.Build(exe, xmasApp, "", xmasInfo); err != nil {
		t.Fatal(err)
	}

	xmasICNS, err := os.ReadFile(filepath.Join(xmasApp, "Contents", "Resources", "AppIcon.icns"))
	if err != nil {
		t.Fatal(err)
	}

	if want, _ := appicon.ICNSFor(appicon.Christmas); !bytes.Equal(xmasICNS, want) {
		t.Error("Christmas AppIcon.icns differs from the packed Christmas icon")
	}
}
