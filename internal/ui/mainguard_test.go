package ui

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mainExempt are the comments that let a line call objc.Main directly:
// work for the whole app, the editor without a window, and Shell.main
// itself. Everything else in a window goes through Shell.main (or the post
// function a pane was given), which drops work for a closed window.
var mainExempt = []string{"// app-wide", "// no window:", "// the guard"}

// TestWindowWorkGoesThroughShellMain fails when a file in this package
// dispatches to the main thread without the closed-window guard.
func TestWindowWorkGoesThroughShellMain(t *testing.T) {
	// A test binary copied elsewhere (make vm-test) runs without the
	// sources; the host run checks them.
	if _, err := os.Stat("windows_darwin.go"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("package sources not present")
	}

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	checked := 0

	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}

		checked++

		for n, line := range readLines(t, f) {
			code, _, _ := strings.Cut(line, "//")
			if !strings.Contains(code, "objc.Main") {
				continue
			}

			if !exempt(line) {
				t.Errorf("%s:%d calls objc.Main directly; use Shell.main or the pane's post: %s",
					f, n+1, strings.TrimSpace(line))
			}
		}
	}

	if checked == 0 {
		t.Fatal("no source files checked")
	}
}

func exempt(line string) bool {
	for _, c := range mainExempt {
		if strings.Contains(line, c) {
			return true
		}
	}

	return false
}

func readLines(t *testing.T, path string) []string {
	t.Helper()

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var lines []string

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	for sc.Scan() {
		lines = append(lines, sc.Text())
	}

	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	return lines
}
