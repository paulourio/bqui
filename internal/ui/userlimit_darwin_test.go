//go:build darwin

package ui

import (
	"path/filepath"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/app"
)

// userFileLoader is a config loader whose user file is a fresh file in the
// test's folder, so a test can set limits without touching the real file.
func userFileLoader(t *testing.T) *bqconfig.Loader {
	t.Helper()

	path := filepath.Join(t.TempDir(), "bqlang", bqconfig.FileName)

	l, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(path))
	if err != nil {
		t.Fatal(err)
	}

	return l
}

// setUserByteLimit writes [cost] max_bytes_billed into the shell's user file
// and rereads it, as coming to the front does. The caller holds the main
// thread.
func setUserByteLimit(t *testing.T, s *Shell, value string) {
	t.Helper()

	if err := app.SetUserKeys(s.opts.Config.UserConfigPath(), "cost", []app.UserKey{{Name: "max_bytes_billed", Value: value}}); err != nil {
		t.Fatal(err)
	}

	s.applyUserSettings()
}
