package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/store"
)

// userConfigHeader starts a user file that bqui creates.
const userConfigHeader = `# Your bqlang settings: bqui, bqfmt, bqlint and bqpls read this file.
# See docs/config.md in bqlang. A .bqlang/config.toml in a folder decides
# [format], [lint] and [cost] for the queries below it; this file fills in
# elsewhere.
`

// MigratePreferences moves the byte limit, the cost warning and the spill
// limit from bqui's settings into the user's config.toml, where they now
// live. It only creates the file: when one already exists it is left alone
// and the preferences stay in force (ok is false). The returned preferences
// have the moved fields cleared when the migration happened.
func MigratePreferences(p store.Preferences, userFile string) (store.Preferences, bool, error) {
	if userFile == "" || (p.MaxBytesBilled <= 0 && p.CostWarningUSD <= 0 && p.MaxSpillBytes <= 0) {
		return p, false, nil
	}

	if _, err := os.Stat(userFile); err == nil {
		return p, false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return p, false, fmt.Errorf("migrate preferences: %w", err)
	}

	var b strings.Builder

	b.WriteString(userConfigHeader)
	b.WriteString("# bqui moved these from its Settings window.\n")

	if p.MaxBytesBilled > 0 || p.CostWarningUSD > 0 {
		b.WriteString("\n[cost]\n")

		if p.MaxBytesBilled > 0 {
			fmt.Fprintf(&b, "max_bytes_billed = %q\n", strconv.FormatInt(p.MaxBytesBilled, 10))
		}

		if p.CostWarningUSD > 0 {
			fmt.Fprintf(&b, "warn_above = %q\n", "$"+strconv.FormatFloat(p.CostWarningUSD, 'f', -1, 64))
		}
	}

	if p.MaxSpillBytes > 0 {
		fmt.Fprintf(&b, "\n[ui.results]\nspill_limit = %q\n", strconv.FormatInt(p.MaxSpillBytes, 10))
	}

	if err := writeUserConfig(userFile, b.String()); err != nil {
		return p, false, err
	}

	p.MaxBytesBilled, p.CostWarningUSD, p.MaxSpillBytes = 0, 0, 0

	return p, true, nil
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
	results, _ := ui["results"].(map[string]any)

	raw, set := results["spill_limit"]
	if !set {
		return 0, false, ""
	}

	s, isString := raw.(string)
	if !isString {
		return 0, false, fmt.Sprintf("[ui.results] spill_limit: use a size such as \"20 GB\", not %v", raw)
	}

	n, err := bqconfig.ParseBytes(s)
	if err != nil || n <= 0 {
		return 0, false, fmt.Sprintf("[ui.results] spill_limit %q: use a size such as \"20 GB\"", s)
	}

	return n, true, ""
}
