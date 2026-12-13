package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// launchLibrarySpec cleans the library or folder a launch names (--library
// or the saved one) the way a forwarded path is read (forward_unix.go):
// a leading "~" or "~/" is the home folder, other "~name" forms stay, and
// spaces are kept, since a folder name may end in one. A blank spec is
// "" (the default library). A control character is an error: no folder
// the user means has one.
func launchLibrarySpec(spec string) (string, error) {
	if strings.TrimSpace(spec) == "" {
		return "", nil
	}

	if strings.ContainsFunc(spec, unicode.IsControl) {
		return "", fmt.Errorf("cannot open library %q: the name contains a control character", spec)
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
