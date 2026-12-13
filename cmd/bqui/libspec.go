//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// launchLibrarySpec cleans the library or folder a launch names (--library
// or the saved one). The rule: a spec that reads as a path
// (isLibraryPathSpec: absolute, ".", "..", a separator, or a leading "~")
// is kept as typed, since a folder name may end in a space, and a leading
// "~" or "~/" becomes the home folder; any other spec is a library name
// and is trimmed, as store.ValidName wants it. A blank spec is "" (the
// default library). A control character is an error: no folder the user
// means has one.
func launchLibrarySpec(spec string) (string, error) {
	if strings.ContainsFunc(spec, unicode.IsControl) {
		return "", fmt.Errorf("cannot open library %q: the name contains a control character", spec)
	}

	if !isLibraryPathSpec(spec) {
		return strings.TrimSpace(spec), nil
	}

	if spec != "~" && !strings.HasPrefix(spec, "~/") {
		return spec, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return spec, nil //nolint:nilerr // without a home folder the spec stays as typed
	}

	return filepath.Join(home, spec[1:]), nil
}
