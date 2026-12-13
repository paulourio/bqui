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
// A relative path resolves against the working directory; exts are the
// query extensions besides the defaults ([ui.folders] extensions).
func resolveForwardTarget(target string, exts []string) string {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return ""
	}

	expanded := expandHome(target)

	if isLibraryPathSpec(expanded) || isLibraryPathSpec(target) {
		if abs, err := filepath.Abs(expanded); err == nil {
			return store.CanonicalPath(abs)
		}

		return store.CanonicalPath(expanded)
	}

	if st, err := os.Stat(expanded); err == nil && (st.IsDir() || hasQueryExt(expanded, exts)) {
		if abs, aerr := filepath.Abs(expanded); aerr == nil {
			return store.CanonicalPath(abs)
		}
	}

	// Bare non-existent query filenames (e.g. typo.sql) must be rejected
	// rather than treated as managed library names under libraries/.
	if hasQueryExt(trimmed, exts) {
		return ""
	}

	if libsDir, err := store.DefaultLibrariesDir(); err == nil && store.ValidFolderSegment(trimmed) == nil {
		return filepath.Join(libsDir, trimmed)
	}

	return ""
}

// expandHome replaces a leading "~" or "~/" with the home folder. Other
// "~name" forms are left as they are.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}

	return filepath.Join(home, p[1:])
}

// hasQueryExt reports whether name ends in a default query extension or
// one of exts, in any case.
func hasQueryExt(name string, exts []string) bool {
	lower := strings.ToLower(name)
	match := func(ext string) bool { return ext != "" && strings.HasSuffix(lower, strings.ToLower(ext)) }

	return slices.ContainsFunc(store.DefaultQueryExts(), match) || slices.ContainsFunc(exts, match)
}

func isLibraryPathSpec(spec string) bool {
	return filepath.IsAbs(spec) || spec == "." || spec == ".." ||
		strings.ContainsRune(spec, '/') || strings.ContainsRune(spec, filepath.Separator) ||
		strings.HasPrefix(spec, "~")
}

// forwardCommands turns the CLI's open target and files into the commands
// sent to a running primary instance: a new window when none resolves, and
// a ping when every path was refused.
// refused lists the paths the command protocol cannot carry (a line break
// or NUL, or too long): a running instance cannot open them, while this
// process can when it is the first.
func forwardCommands(openTarget string, initialFiles, exts []string) (cmds, refused []string) {
	var targets []string
	if len(initialFiles) > 0 {
		if openTarget != "" && openTarget != initialFiles[0] {
			targets = append(targets, openTarget)
		}

		targets = append(targets, initialFiles...)
	} else if openTarget != "" {
		targets = append(targets, openTarget)
	}

	cmds = make([]string, 0, len(targets))
	for _, t := range targets {
		resolved := resolveForwardTarget(t, exts)
		if resolved == "" {
			continue
		}

		openCmd, err := instance.OpenCommand(resolved)
		if err != nil {
			refused = append(refused, resolved)

			continue
		}

		cmds = append(cmds, openCmd)
	}

	switch {
	case len(cmds) > 0:
	case len(refused) > 0:
		// Nothing to send: only learn whether a bqui runs, so it opens no
		// empty window before this launch reports the refused paths.
		cmds = []string{instance.CommandPing}
	default:
		cmds = []string{instance.CommandNewWindow}
	}

	return cmds, refused
}
