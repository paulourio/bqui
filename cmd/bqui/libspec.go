//go:build unix

package main

import (
	"fmt"
	"strings"
)

// launchLibrarySpec cleans the library or folder a launch names (--library
// or the saved one), by the same rules the forward to a running bqui uses
// (resolveForwardTarget):
//   - a spec that reads as a path (isLibraryPathSpec: absolute, ".", "..", a
//     separator, or a leading "~") is kept as typed, since a folder name may
//     end in a space, and a leading "~" or "~/" becomes the home folder
//     (expandHome);
//   - any other spec is a library name and is trimmed, as store.ValidName
//     wants it; a name that reads as a path only once trimmed (" ~", " . ")
//     is refused rather than opened as a folder;
//   - a blank spec is "" (the default library);
//   - only a NUL is refused outright, as instance.OpenCommand refuses it: a
//     line break or tab is legal in a macOS folder name, and the first
//     instance opens such a folder itself.
func launchLibrarySpec(spec string) (string, error) {
	if strings.ContainsRune(spec, 0) {
		return "", fmt.Errorf("cannot open library %q: the name contains a NUL", spec)
	}

	if isLibraryPathSpec(spec) {
		return expandHome(spec), nil
	}

	name := strings.TrimSpace(spec)
	if name != "" && isLibraryPathSpec(name) {
		return "", fmt.Errorf("cannot open library %q: a library name cannot start or end with spaces around a path", spec)
	}

	return name, nil
}
