package settings

import (
	"os"
	"path/filepath"
	"syscall"
)

// ownerOf returns the user ID that owns path; ok is false when the path
// does not exist or the system does not say. Tests replace it.
var ownerOf = func(path string) (uid uint32, ok bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}

	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}

	return st.Uid, true
}

// currentUID is the user bqui runs as.
var currentUID = func() uint32 { return uint32(os.Getuid()) }

// ownedByMe applies bqlang's ownership rule to a folder tab: the loader
// skips a config.toml owned by another user, so the window does not edit
// it. A missing file is judged by the nearest folder that exists, where it
// would be created.
func ownedByMe(tab Tab) bool {
	for _, p := range []string{tab.Path, filepath.Dir(tab.Path), tab.Dir} {
		if uid, ok := ownerOf(p); ok {
			return uid == currentUID()
		}
	}

	return true
}
