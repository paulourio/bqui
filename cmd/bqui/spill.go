package main

import (
	"os"
	"path/filepath"
	"time"
)

const (
	staleSpill           = 24 * time.Hour
	maxSpillCleanEntries = 4096
)

// spillDir returns the result spill directory, isolating smoke, restore, and
// profile runs under smokeDir/spills instead of the user's live cache folder,
// and prunes a bounded batch of stale spill files left by crashed sessions.
func spillDir(smokeDir string) string {
	var dir string
	if smokeDir != "" {
		dir = filepath.Join(smokeDir, "spills")
	} else {
		base, err := os.UserCacheDir()
		if err != nil {
			return ""
		}

		dir = filepath.Join(base, "bqui", "results")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}

	cleanStaleSpills(dir, staleSpill, maxSpillCleanEntries)

	return dir
}

// cleanStaleSpills removes up to maxEntries files in dir whose modification
// time is older than maxAge. Bounding ReadDir avoids loading unbounded
// directory listings into memory.
func cleanStaleSpills(dir string, maxAge time.Duration, maxEntries int) {
	if maxEntries <= 0 {
		return
	}

	f, err := os.Open(dir)
	if err != nil {
		return
	}
	defer f.Close()

	entries, _ := f.ReadDir(maxEntries)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}

		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > maxAge {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
