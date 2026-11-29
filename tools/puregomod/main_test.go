package main

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modPath = "github.com/goccy/googlesqlwasm2go"

// project creates, in a fresh working directory, a project go.mod/go.sum
// and a module shaped like googlesqlwasm2go: root files without
// constraints and a package with an assembly side and a pure side. It
// returns the module directory.
func project(t *testing.T, extra map[string]string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	mod := filepath.Join(t.TempDir(), "googlesqlwasm2go@v0.0.1")
	files := map[string]string{
		"go.mod":                  "module " + modPath + "\n",
		"wasm2go.go":              "package wasm2go\n",
		"data.bin":                "\x00\x01",
		"base/base.go":            "package base\n",
		"base/keepalive_arm64.go": "//go:build arm64 && !purego\n\npackage base\n",
		"p0/p0.go":                "package p0\n",
		"p0/arm64.s":              "//go:build (arm64) && !purego\n\n#include \"textflag.h\"\n",
		"p0/amd64.s":              "//go:build (amd64) && !purego\n\n#include \"textflag.h\"\n",
		"p0/decls_amd64.go":       "//go:build amd64 && !purego\n\npackage p0\n",
		"p0/p0_pure.go":           "// Code generated. DO NOT EDIT.\n//go:build (!amd64 && !arm64) || purego\n\npackage p0\n\nfunc F() {}\n",
		"p0/other_linux.go":       "//go:build linux\n\npackage p0\n",
		// Ignored by the go tool, and nested deeper than the copy goes.
		".github/workflows/build.yml": "on: push\n",
	}
	maps.Copy(files, extra)
	for name, body := range files {
		p := filepath.Join(mod, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"go.mod": "module example.com/app\n\nrequire " + modPath + " v0.0.1\n", "go.sum": "sum\n"} {
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return mod
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunWritesPureCopyAndModfile(t *testing.T) {
	mod := project(t, nil)
	if err := run(mod, "go.mod", "out"); err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join("out", filepath.Base(mod))
	for _, name := range []string{"base/keepalive_arm64.go", "p0/arm64.s", "p0/amd64.s", "p0/decls_amd64.go", ".github"} {
		if _, err := os.Stat(filepath.Join(cp, name)); !os.IsNotExist(err) {
			t.Errorf("%s: want left out of the copy, stat err = %v", name, err)
		}
	}
	for _, name := range []string{"go.mod", "wasm2go.go", "data.bin", "base/base.go", "p0/p0.go", "p0/other_linux.go"} {
		if got, want := read(t, filepath.Join(cp, name)), read(t, filepath.Join(mod, name)); got != want {
			t.Errorf("%s: copy differs from the original: %q vs %q", name, got, want)
		}
	}
	want := "// Code generated. DO NOT EDIT.\n\n\npackage p0\n\nfunc F() {}\n"
	if got := read(t, filepath.Join(cp, "p0/p0_pure.go")); got != want {
		t.Errorf("p0_pure.go = %q, want %q (constraint blanked, line count kept)", got, want)
	}
	gomod := read(t, "out/go.mod")
	if !strings.HasPrefix(gomod, read(t, "go.mod")) {
		t.Errorf("out/go.mod does not start with the project go.mod:\n%s", gomod)
	}
	if line := "replace " + modPath + " => ./out/googlesqlwasm2go@v0.0.1\n"; !strings.HasSuffix(gomod, line) {
		t.Errorf("out/go.mod lacks %q:\n%s", line, gomod)
	}
	if got := read(t, "out/go.sum"); got != "sum\n" {
		t.Errorf("out/go.sum = %q", got)
	}
	if read(t, "go.mod") != "module example.com/app\n\nrequire "+modPath+" v0.0.1\n" {
		t.Error("project go.mod was modified")
	}
}

func TestRunReusesExistingCopy(t *testing.T) {
	mod := project(t, nil)
	if err := run(mod, "go.mod", "out"); err != nil {
		t.Fatal(err)
	}
	pure := filepath.Join("out", filepath.Base(mod), "p0/p0_pure.go")
	if err := os.WriteFile(pure, []byte("marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(mod, "go.mod", "out"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, pure); got != "marker" {
		t.Errorf("existing copy rewritten: %q", got)
	}
}

func TestRunRefusesUnexpectedLayouts(t *testing.T) {
	cases := map[string]map[string]string{
		// purego picks the file on amd64 only: one copy cannot express it.
		"mixed arch": {"p0/x.go": "//go:build purego && amd64\n\npackage p0\n"},
		// A third tag would be evaluated as false without telling anyone.
		"other tag": {"p0/x.go": "//go:build purego || linux\n\npackage p0\n"},
		// The copy only covers two levels.
		"deeper tree": {"p0/sub/x.go": "package sub\n"},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			mod := project(t, extra)
			if err := run(mod, "go.mod", "out"); err == nil {
				t.Fatal("want an error")
			}
			// A failed run leaves neither a copy nor a modfile to reuse.
			for _, p := range []string{filepath.Join("out", filepath.Base(mod)), "out/go.mod"} {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Errorf("%s left behind (stat err %v)", p, err)
				}
			}
			if left, _ := filepath.Glob("out/*"); len(left) != 0 {
				t.Errorf("temporary files left behind: %v", left)
			}
		})
	}
	t.Run("no purego files", func(t *testing.T) {
		mod := project(t, nil)
		for _, f := range []string{"base/keepalive_arm64.go", "p0/arm64.s", "p0/amd64.s", "p0/decls_amd64.go", "p0/p0_pure.go"} {
			if err := os.Remove(filepath.Join(mod, f)); err != nil {
				t.Fatal(err)
			}
		}
		err := run(mod, "go.mod", "out")
		if err == nil || !strings.Contains(err.Error(), "layout changed") {
			t.Fatalf("want a layout error, got %v", err)
		}
	})
	t.Run("absolute output", func(t *testing.T) {
		mod := project(t, nil)
		if err := run(mod, "go.mod", t.TempDir()); err == nil {
			t.Fatal("want an error for an absolute -o")
		}
	})
}
