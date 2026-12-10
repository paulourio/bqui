package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"github.com/paulourio/bqui/internal/bundle"
)

// S5-11: Passing a trailing slash on -o (e.g. "dist/bqui.app/", produced by
// shell directory tab-completion) causes zipBundle to compute
// filepath.Dir(".../bqui.app/") == ".../bqui.app", omitting the bqui.app/
// root directory from all zip entries and emitting a bogus "./" entry.
func TestReproZipBundleTrailingSlashStripsAppRoot(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "bqui-bin")
	if err := os.WriteFile(exe, []byte("binary"), 0o755); err != nil {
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
		t.Errorf("zipBundle(%q) stripped the bqui.app/ root directory; zip entries = %v", appWithSlash, names)
	}
}
