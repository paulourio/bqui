package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/bundle"
)

// fakeExe starts with the 64-bit Mach-O magic, which bundle.Build checks.
const fakeExe = "\xcf\xfa\xed\xfebinary"

func TestZipBundleKeepsLayoutAndModes(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bqui-bin")

	if err := os.WriteFile(exe, []byte(fakeExe), 0o755); err != nil {
		t.Fatal(err)
	}

	app := filepath.Join(dir, "bqui.app")
	if err := bundle.Build(exe, app, "", bundle.Info{Name: "bqui", Exe: "bqui", ID: "x.y", Version: "1.0.0", MinOS: "26.0"}); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "bqui.zip")
	if err := zipBundle(app, out); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	modes := map[string]os.FileMode{}
	for _, f := range zr.File {
		modes[f.Name] = f.Mode()
	}

	if m, ok := modes["bqui.app/Contents/MacOS/bqui"]; !ok || m&0o111 == 0 {
		t.Errorf("executable missing or not executable: %v (%v)", m, modes)
	}

	if _, ok := modes["bqui.app/Contents/Info.plist"]; !ok {
		t.Errorf("Info.plist missing: %v", modes)
	}

	if _, err := os.Stat(out + ".partial"); !os.IsNotExist(err) {
		t.Error("partial zip left behind")
	}
}

func TestShortVersion(t *testing.T) {
	for in, want := range map[string]string{"1.2.3": "1.2.3", "0.4.0-rc1": "0.4.0", "190d644-dirty": "0.0.0", "1234567": "0.0.0", "dev": "0.0.0", "2": "2", "1.2.3-4-gabcdef0": "1.2.3"} {
		if got := (bundle.Info{Version: in}).Short(); got != want {
			t.Errorf("Short(%q) = %q, want %q", in, got, want)
		}
	}
}

// An output path with a trailing slash (dist/bqui.app/, as shell completion
// writes it) still zips the bundle under its bqui.app/ root.
func TestZipBundleTrailingSlashKeepsAppRoot(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bqui-bin")

	if err := os.WriteFile(exe, []byte(fakeExe), 0o755); err != nil {
		t.Fatal(err)
	}

	appWithSlash := filepath.Join(dir, "bqui.app") + string(filepath.Separator)
	if err := bundle.Build(exe, appWithSlash, "", bundle.Info{
		Name: "bqui", Exe: "bqui", ID: "x.y", Version: "1.0.0", MinOS: "26.0",
	}); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "bqui.zip")
	if err := zipBundle(appWithSlash, out); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var names []string

	hasBundledExe := false

	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name == "bqui.app/Contents/MacOS/bqui" {
			hasBundledExe = true
		}
	}

	if !hasBundledExe {
		t.Errorf("zipBundle(%q) has no bqui.app/Contents/MacOS/bqui; entries %v", appWithSlash, names)
	}
}
