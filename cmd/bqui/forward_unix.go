//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/instance"
	"github.com/paulourio/bqui/internal/store"
)

// resolveForwardTarget turns an explicit CLI folder/file/library argument into
// an absolute path for forwarding to a running primary instance ("" when none
// was explicitly requested or when a bare query filename does not exist).
func resolveForwardTarget(target string) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return ""
	}

	expanded := target
	if strings.HasPrefix(target, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, target[2:])
		}
	}

	if isLibraryPathSpec(expanded) || isLibraryPathSpec(target) {
		if abs, err := filepath.Abs(expanded); err == nil {
			return store.CanonicalPath(abs)
		}

		return store.CanonicalPath(expanded)
	}

	if st, err := os.Stat(expanded); err == nil && (st.IsDir() || hasDefaultQueryExt(expanded)) {
		if abs, aerr := filepath.Abs(expanded); aerr == nil {
			return store.CanonicalPath(abs)
		}
	}

	// Bare non-existent query filenames (e.g. typo.sql) must be rejected
	// rather than treated as managed library names under libraries/.
	if hasDefaultQueryExt(trimmed) {
		return ""
	}

	if libsDir, err := store.DefaultLibrariesDir(); err == nil && store.ValidFolderSegment(trimmed) == nil {
		return filepath.Join(libsDir, trimmed)
	}

	return ""
}

// hasDefaultQueryExt reports whether name ends in one of the default query
// extensions, in any case. The forward runs before the user file is read,
// so an extension only [ui.folders] adds reads as a library name.
func hasDefaultQueryExt(name string) bool {
	lower := strings.ToLower(name)

	return slices.ContainsFunc(store.DefaultQueryExts(), func(ext string) bool { return strings.HasSuffix(lower, ext) })
}

func isLibraryPathSpec(spec string) bool {
	return filepath.IsAbs(spec) || spec == "." || spec == ".." ||
		strings.ContainsRune(spec, '/') || strings.ContainsRune(spec, filepath.Separator) ||
		strings.HasPrefix(spec, "~")
}

func forwardCommands(openTarget string, initialFiles []string) []string {
	var targets []string
	if len(initialFiles) > 0 {
		if openTarget != "" && openTarget != initialFiles[0] {
			targets = append(targets, openTarget)
		}

		targets = append(targets, initialFiles...)
	} else if openTarget != "" {
		targets = append(targets, openTarget)
	}

	cmds := make([]string, 0, len(targets))
	for _, t := range targets {
		resolved := resolveForwardTarget(t)
		if resolved == "" {
			continue
		}

		if openCmd, err := instance.OpenCommand(resolved); err == nil {
			cmds = append(cmds, openCmd)
		}
	}

	if len(cmds) == 0 {
		return []string{instance.CommandNewWindow}
	}

	return cmds
}
