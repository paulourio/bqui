package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/settings"
	"github.com/paulourio/bqui/internal/store"
)

// userConfigHeader starts a user file that bqui creates.
const userConfigHeader = `# Your bqlang settings: bqui, bqfmt, bqlint and bqpls read this file.
# See docs/config.md in bqlang. A .bqlang/config.toml in a folder decides
# [format], [lint] and [cost] for the queries below it; this file fills in
# elsewhere.
`

// MigratePreferences moves the byte limit, the cost warning and the spill
// limit from settings.json into the user's config.toml, where they now
// live, and returns the preferences with those limits cleared (ok is true).
// A key the file already sets keeps the file's value and the old limit is
// dropped; the file's comments and other keys stay as they are, and a
// missing file is created. An error leaves the limits in place to retry.
func MigratePreferences(p store.Preferences, userFile string) (store.Preferences, bool, error) {
	legacy := p.Legacy()
	if userFile == "" || legacy == (store.LegacyLimits{}) {
		return p, false, nil
	}

	for _, k := range legacyKeys(legacy) {
		set, err := userFileSets(userFile, k.table, k.key)
		if err != nil {
			return p, false, fmt.Errorf("migrate preferences: %w", err)
		}

		if set {
			continue
		}

		if err := SetUserKeys(userFile, k.table, []UserKey{{Name: k.key, Value: k.value}}); err != nil {
			return p, false, fmt.Errorf("migrate preferences: %w", err)
		}
	}

	return p.Moved(), true, nil
}

// legacyKey is one user-file key a legacy limit moves to.
type legacyKey struct {
	table, key string
	value      string
}

func legacyKeys(l store.LegacyLimits) []legacyKey {
	var out []legacyKey

	if l.MaxBytesBilled > 0 {
		out = append(out, legacyKey{"cost", "max_bytes_billed", strconv.FormatInt(l.MaxBytesBilled, 10)})
	}

	if l.CostWarningUSD > 0 {
		out = append(out, legacyKey{"cost", "warn_above", "$" + strconv.FormatFloat(l.CostWarningUSD, 'f', -1, 64)})
	}

	if l.MaxSpillBytes > 0 {
		out = append(out, legacyKey{"ui.results", "spill_limit", strconv.FormatInt(l.MaxSpillBytes, 10)})
	}

	return out
}

// userFileSets reports whether the user file at path already sets key in
// table. A missing file sets nothing.
func userFileSets(path, table, key string) (bool, error) {
	b, err := fsbound.ReadFile(path, MaxUserFileBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	var doc map[string]any
	if _, err := toml.Decode(string(b), &doc); err != nil {
		return false, fmt.Errorf("the settings file has an error; fix it first: %w", err)
	}

	t := doc

	for part := range strings.SplitSeq(table, ".") {
		t, _ = t[part].(map[string]any)
	}

	_, ok := t[key]

	return ok, nil
}

// EnsureUserConfig creates the user file with a short header when it does
// not exist, so it can be opened for editing.
func EnsureUserConfig(userFile string) error {
	if _, err := os.Stat(userFile); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return writeUserConfig(userFile, userConfigHeader)
}

func writeUserConfig(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("user config: %w", err)
	}

	// O_EXCL: never overwrite a file that appeared in between.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("user config: %w", err)
	}

	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()

		return fmt.Errorf("user config: %w", err)
	}

	return f.Close()
}

// SpillLimit returns [ui.results] spill_limit of the user file; ok is false
// when it is unset or invalid (the warning says why).
func SpillLimit(ui map[string]any) (limit int64, ok bool, warning string) {
	values, warnings := settings.ReadUI(ui, "results")
	limit, ok = values["spill_limit"].(int64)

	if len(warnings) > 0 {
		warning = warnings[0]
	}

	return limit, ok, warning
}
