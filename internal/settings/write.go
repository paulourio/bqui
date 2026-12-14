package settings

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/paulourio/bqlang/bqconfig"
	"golang.org/x/sys/unix"

	"github.com/paulourio/bqui/internal/tomledit"
)

// ErrChangedOnDisk is returned when the file differs from the view it was
// read into: another program wrote it. The caller reloads the view; the edit
// is not retried.
var ErrChangedOnDisk = errors.New("settings: the file changed on disk")

// ProblemsError is a write refused because the new text does not pass
// bqconfig.CheckFile.
type ProblemsError struct {
	Problems []bqconfig.Problem
}

// Error names the first error, else the first warning; write builds the
// value only with an error, but a caller may build one with warnings
// alone or none.
func (e *ProblemsError) Error() string {
	p := firstError(e.Problems)
	if p == nil && len(e.Problems) > 0 {
		p = &e.Problems[0]
	}

	if p == nil {
		return "settings: the file has problems"
	}

	return fmt.Sprintf("line %d: %s", p.Line, p.Message)
}

// Set writes one key of the view's file: a setting path such as
// "format.keyword_style", or "labels.<key>" for one label. The value is
// validated first and the write follows the rules of write.
func Set(v *View, path string, value any) (Stamp, error) {
	s, key, err := settingFor(v, path)
	if err != nil {
		return Stamp{}, err
	}

	check := value
	if key != "" {
		check = map[string]any{key: value}

		if err := labelRoom(v, key); err != nil {
			return Stamp{}, err
		}
	}

	if err := s.Validate(check); err != nil {
		return Stamp{}, err
	}

	return write(v, func(old []byte) ([]byte, error) {
		return tomledit.Set(old, keyPath(path, key), value)
	})
}

// Reset removes one key from the view's file, so the inherited value or
// the default applies.
func Reset(v *View, path string) (Stamp, error) {
	_, key, err := settingFor(v, path)
	if err != nil {
		return Stamp{}, err
	}

	if cerr := checkWritable(v); cerr != nil {
		return Stamp{}, cerr
	}

	old, stamp, err := read(v.Tab.Path)
	if err != nil {
		return Stamp{}, err
	}

	if stamp != v.Stamp {
		return Stamp{}, ErrChangedOnDisk
	}

	if !stamp.Exists {
		return stamp, nil
	}

	kp := keyPath(path, key)

	text, err := tomledit.Remove(old, kp)
	if err != nil {
		return Stamp{}, err
	}

	if v.Tab.Level != LevelUser && isEmptyCommentFreeTOML(text) {
		if rerr := os.Remove(v.Tab.Path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return Stamp{}, fmt.Errorf("settings: %w", rerr)
		}

		_ = os.Remove(filepath.Dir(v.Tab.Path)) // prune empty .bqlang dir if nothing else uses it

		return Stamp{Exists: false, Hash: sha256.Sum256(nil)}, nil
	}

	return writeText(v.Tab.Path, text, v.Tab.Level == LevelUser)
}

func keyPath(path, key string) []string {
	if key != "" {
		return []string{"labels", key}
	}

	return strings.Split(path, ".")
}

// SaveText replaces the view's file with text from the TOML view.
func SaveText(v *View, text []byte) (Stamp, error) {
	if cerr := checkWritable(v); cerr != nil {
		return Stamp{}, cerr
	}

	return write(v, func([]byte) ([]byte, error) { return text, nil })
}

func checkWritable(v *View) error {
	if v.Unwritable || v.Tab.Path == "" {
		if v.ReadOnly != "" {
			return errors.New(v.ReadOnly)
		}

		return errors.New("settings: file is not writable")
	}

	if v.Tab.Dir != "" && !ownedByMe(v.Tab) {
		return errors.New("Another user owns " + v.Tab.Path + ", so bqlang ignores it and bqui does not change it.")
	}

	return nil
}

// MaxLabels is how many labels BigQuery accepts on one job.
const MaxLabels = 64

// labelRoom refuses a new label key once the reference query already has
// MaxLabels effective labels; changing an existing one is always allowed.
func labelRoom(v *View, key string) error {
	for _, r := range v.Rows {
		if r.Path != "labels" {
			continue
		}

		for _, l := range r.Labels {
			if l.Key == key {
				return nil
			}
		}

		if len(r.Labels) >= MaxLabels {
			return fmt.Errorf("settings: a job takes at most %d labels, and this query already has %d", MaxLabels, len(r.Labels))
		}
	}

	return nil
}

// settingFor finds the setting a write names and checks that the view
// accepts it; key is the label key of a "labels.<key>" path.
func settingFor(v *View, path string) (s Setting, key string, err error) {
	if v.ReadOnly != "" {
		return s, "", errors.New(v.ReadOnly)
	}

	if label, ok := strings.CutPrefix(path, "labels."); ok {
		if label == "" {
			return s, "", errors.New("settings: name one label, as labels.<key>")
		}

		s, _ = Lookup("labels")

		return s, label, nil
	}

	if path == "labels" {
		return s, "", errors.New("settings: name one label, as labels.<key>")
	}

	s, ok := Lookup(path)

	switch {
	case !ok:
		return s, "", fmt.Errorf("settings: unknown setting %s", path)
	case !s.Editable():
		return s, "", fmt.Errorf("settings: %s is edited in the TOML view", path)
	case s.UserOnly && v.Tab.Level != LevelUser:
		return s, "", fmt.Errorf("settings: %s belongs in the user file", path)
	}

	return s, "", nil
}

// write applies edit to the file as it is on disk and replaces the file in
// one rename. It refuses a file another program changed since the view was
// read, a result larger than bqconfig.MaxFileBytes, and a result that does
// not pass bqconfig.CheckFile. A new folder file creates its .bqlang
// folder. The rename changes the file's inode, which invalidates the
// bqconfig loader's cache entry for it.
func write(v *View, edit func(old []byte) ([]byte, error)) (Stamp, error) {
	if cerr := checkWritable(v); cerr != nil {
		return Stamp{}, cerr
	}

	path := v.Tab.Path

	old, stamp, err := read(path)
	if err != nil {
		return Stamp{}, err
	}

	if stamp != v.Stamp {
		return Stamp{}, ErrChangedOnDisk
	}

	text, err := edit(old)
	if err != nil {
		return Stamp{}, err
	}

	return writeText(path, text, v.Tab.Level == LevelUser)
}

func writeText(path string, text []byte, private bool) (Stamp, error) {
	if len(text) > bqconfig.MaxFileBytes {
		return Stamp{}, fmt.Errorf("settings: the file would be %d KiB, over the %d KiB limit", len(text)>>10, bqconfig.MaxFileBytes>>10)
	}

	if p := bqconfig.CheckFile(path, text); firstError(p) != nil {
		return Stamp{}, &ProblemsError{Problems: p}
	}

	if err := replace(path, text, private); err != nil {
		return Stamp{}, err
	}

	return Stamp{Exists: true, Hash: sha256.Sum256(text)}, nil
}

func isEmptyCommentFreeTOML(text []byte) bool {
	if bytes.ContainsRune(text, '#') {
		return false
	}

	doc := map[string]any{}
	if _, err := toml.Decode(string(text), &doc); err != nil {
		return false
	}

	return !hasTOMLValues(doc)
}

func hasTOMLValues(doc map[string]any) bool {
	for _, v := range doc {
		sub, ok := v.(map[string]any)
		if !ok || hasTOMLValues(sub) {
			return true
		}
	}

	return false
}

// replace writes text to a temporary file beside path and renames it over
// path. The user file and its folder stay private (0600, 0700); a folder
// file is shared with the SQL beside it (0644, 0755). An existing file
// keeps its mode. When path is a link (into a dotfiles folder, say), the
// write goes to the file it points to and the link stays.
func replace(path string, text []byte, private bool) error {
	path, linkErr := linkTarget(path)
	if linkErr != nil {
		return fmt.Errorf("settings: %w", linkErr)
	}

	dir := filepath.Dir(path)
	dirMode, fileMode := os.FileMode(0o755), os.FileMode(0o644)

	if private {
		dirMode, fileMode = 0o700, 0o600
	}

	if info, err := os.Stat(path); err == nil {
		fileMode = info.Mode().Perm()
	}

	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("settings: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".config.toml.*")
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}

	name := tmp.Name()

	err = writeAll(tmp, text, fileMode)
	if err == nil {
		err = os.Rename(name, path)
	}

	if err != nil {
		_ = os.Remove(name)

		return fmt.Errorf("settings: %w", err)
	}

	return nil
}

// linkTarget returns the file a link at path points to, or path itself
// when it is not a link or does not exist. A link that cannot be written
// through is an error whose text, a sentence naming the link, Load shows
// as the view's ReadOnly reason:
//   - its target is missing: writing would either replace the link or
//     create a file the user may not expect;
//   - its target's folder is not writable (a link into /nix/store, say):
//     the temporary file cannot be made there.
func linkTarget(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return path, nil //nolint:nilerr // a missing or plain file is written in place
	}

	target, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s is a link whose target is missing", path)
	}

	if err != nil {
		return "", err
	}

	if dir := filepath.Dir(target); unix.Access(dir, unix.W_OK|unix.X_OK) != nil {
		return "", fmt.Errorf("%s is a link into a folder bqui can't write: %s", path, dir)
	}

	return target, nil
}

func writeAll(f *os.File, text []byte, mode os.FileMode) error {
	_, err := f.Write(text)
	if err == nil {
		err = f.Chmod(mode)
	}

	if err == nil {
		err = f.Sync()
	}

	if cerr := f.Close(); err == nil {
		err = cerr
	}

	return err
}
