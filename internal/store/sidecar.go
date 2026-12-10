package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// A query's sidecar holds what bqui shows with the query's results (column
// styles, chart picks) under <anchor>/.bqlang/bqui/queries/<rel-path>.json,
// where <anchor> is the enclosing .git repository root or library root:
//
//	{
//	  "v": 1,
//	  "styles": {"v": 1, "columns": [{"name": "total", "format": {"kind": "currency"}}]},
//	  "chart": {"v": 1, "type": "bar", "x": "day", "y": ["total"]}
//	}
//
// Sections this version does not know are kept when it writes the file again.
// A query with no section has no sidecar file (and .bqlang/ is not created).
// Legacy <query>.bqui.json files next to .sql files are read as a fallback and
// migrated into .bqlang/bqui/queries/ on the next write or move.
const (
	// SidecarExt is the JSON extension under .bqlang/bqui/queries/.
	SidecarExt = ".json"
	// LegacySidecarExt was the extension of per-file sidecars next to .sql files.
	LegacySidecarExt = ".bqui.json"
	// MaxSidecarBytes caps a sidecar read: two 16 KiB sections indented,
	// with room for sections of later versions.
	MaxSidecarBytes = 128 << 10

	sidecarVersion = 1
)

// ErrSidecarUnreadable reports a sidecar that is not valid JSON or is
// over MaxSidecarBytes. It is never overwritten: the user's file stays
// as it is until they fix or remove it.
var ErrSidecarUnreadable = errors.New("store: sidecar unreadable")

// Sidecar is a query's sidecar. A nil section is absent.
type Sidecar struct {
	Styles json.RawMessage // colstyle's record
	Chart  json.RawMessage // chartdata's picks
	// extra holds the sections this version does not know.
	extra map[string]json.RawMessage
}

// IsEmpty reports whether s has no section, so its file is removed.
func (s Sidecar) IsEmpty() bool { return s.Styles == nil && s.Chart == nil && len(s.extra) == 0 }

// LegacySidecarPath returns the pre-.bqlang sidecar path beside queryPath
// (<stem>.bqui.json; see sidecarStem).
func LegacySidecarPath(queryPath string) string {
	return filepath.Join(filepath.Dir(queryPath), sidecarStem(filepath.Base(queryPath))+LegacySidecarExt)
}

// sidecarStem names a query's sidecar after its file: the stem for a .sql
// file, as sidecars always were, and the whole name for any other, so
// q.sql and q.bql in one folder never share a sidecar (and run history).
func sidecarStem(name string) string {
	if stem, ok := strings.CutSuffix(name, sqlExt); ok {
		return stem
	}

	return name
}

// SidecarPath returns the sidecar path of queryPath under its metadata anchor:
// <anchor>/.bqlang/bqui/queries/<rel-stem>.json (see sidecarStem).
func SidecarPath(queryPath string) string {
	anchor, rel := sidecarAnchorRel(queryPath)
	dir, base := filepath.Split(rel)
	stem := dir + sidecarStem(base)

	return filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir), QueriesMetaSubdir, stem+SidecarExt)
}

func sidecarAnchorRel(queryPath string) (anchor, rel string) {
	if !filepath.IsAbs(queryPath) {
		return filepath.Dir(queryPath), filepath.Base(queryPath)
	}

	canon := CanonicalPath(queryPath)
	dir := filepath.Dir(canon)
	anchor = MetadataAnchor(dir)
	if anchor != "" {
		if r, err := filepath.Rel(anchor, canon); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return anchor, r
		}
	}

	return dir, filepath.Base(canon)
}

// ReadSidecar reads the sidecar of the query file at queryPath (checking
// .bqlang/bqui/queries/ first, then a legacy .bqui.json file beside the query);
// exists is false when neither exists. A file over MaxSidecarBytes or not valid
// JSON fails with ErrSidecarUnreadable.
func ReadSidecar(queryPath string) (s Sidecar, exists bool, err error) {
	primary := SidecarPath(queryPath)
	s, exists, err = readSidecarFile(primary)
	if exists || err != nil {
		return s, exists, err
	}

	return readSidecarFile(LegacySidecarPath(queryPath))
}

func readSidecarFile(path string) (s Sidecar, exists bool, err error) {
	b, err := fsbound.ReadFile(path, MaxSidecarBytes)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Sidecar{}, false, nil
	case errors.Is(err, fsbound.ErrTooLarge):
		return Sidecar{}, true, fmt.Errorf("%w: %w", ErrSidecarUnreadable, err)
	case err != nil:
		return Sidecar{}, true, fmt.Errorf("store: read sidecar: %w", err)
	}

	s, err = decodeSidecar(path, b)

	return s, true, err
}

func decodeSidecar(path string, b []byte) (Sidecar, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil || fields == nil {
		if err == nil {
			err = errors.New("not a JSON object")
		}

		return Sidecar{}, fmt.Errorf("%w: %s: %w", ErrSidecarUnreadable, filepath.Base(path), err)
	}

	var s Sidecar

	for k, v := range fields {
		switch {
		case k == "v":
		case bytes.Equal(v, []byte("null")):
		case k == "styles":
			s.Styles = compact(v)
		case k == "chart":
			s.Chart = compact(v)
		default:
			if s.extra == nil {
				s.extra = map[string]json.RawMessage{}
			}

			s.extra[k] = compact(v)
		}
	}

	return s, nil
}

// compact is v without the file's indentation (v is valid JSON).
func compact(v json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, v); err != nil {
		return v
	}

	return b.Bytes()
}

// EncodeSidecar is the file WriteSidecar writes for s: indented, keys in
// a fixed order (v, styles, chart, then the others by name), so it diffs
// cleanly in git.
func EncodeSidecar(s Sidecar) ([]byte, error) {
	var buf bytes.Buffer

	fmt.Fprintf(&buf, `{"v":%d`, sidecarVersion)

	add := func(k string, v json.RawMessage) error {
		if v == nil {
			return nil
		}

		if !json.Valid(v) {
			return fmt.Errorf("store: sidecar section %q is not valid JSON", k)
		}

		key, _ := json.Marshal(k)
		buf.WriteByte(',')
		buf.Write(key)
		buf.WriteByte(':')
		buf.Write(v)

		return nil
	}

	if err := add("styles", s.Styles); err != nil {
		return nil, err
	}

	if err := add("chart", s.Chart); err != nil {
		return nil, err
	}

	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range s.extra {
			if !yield(k) {
				return
			}
		}
	}) {
		if err := add(k, s.extra[k]); err != nil {
			return nil, err
		}
	}

	buf.WriteByte('}')

	var out bytes.Buffer
	if err := json.Indent(&out, buf.Bytes(), "", "  "); err != nil {
		return nil, fmt.Errorf("store: encode sidecar: %w", err)
	}

	out.WriteByte('\n')

	return out.Bytes(), nil
}

// WriteSidecar writes the sidecar of the query file at queryPath under
// <anchor>/.bqlang/bqui/queries/ atomically and deletes any legacy .bqui.json
// file; an empty s removes both and prunes empty metadata subfolders. The
// query's own folder must exist: a write never creates orphaned metadata for a
// folder moved to the Trash.
func WriteSidecar(queryPath string, s Sidecar) error {
	anchor, _ := sidecarAnchorRel(queryPath)
	path := SidecarPath(queryPath)
	legacy := LegacySidecarPath(queryPath)

	if s.IsEmpty() {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: remove sidecar: %w", err)
		}

		if err := os.Remove(legacy); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: remove legacy sidecar: %w", err)
		}

		pruneBquiMetaDirs(anchor, filepath.Dir(path))

		return nil
	}

	b, err := EncodeSidecar(s)
	if err != nil {
		return err
	}

	if len(b) > MaxSidecarBytes {
		return fmt.Errorf("store: the sidecar of %d bytes is over the %d KiB limit: %w", len(b), MaxSidecarBytes>>10, fsbound.ErrTooLarge)
	}

	// Verify the query's folder still exists before creating .bqlang/bqui/queries/.
	if info, err := os.Stat(filepath.Dir(queryPath)); err != nil || !info.IsDir() {
		if err == nil {
			err = fmt.Errorf("%s is not a folder", filepath.Dir(queryPath))
		}

		return fmt.Errorf("store: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	if err := atomicWrite(path, b, ".sidecar-*.tmp"); err != nil {
		return err
	}

	_ = os.Remove(legacy)

	return nil
}

// nameTaken reports whether a query named stem+.sql in dir would clash with an
// existing .sql file or an orphaned sidecar.
func nameTaken(dir, stem string, exts []string) bool {
	for _, ext := range exts {
		q := filepath.Join(dir, stem+ext)
		if pathExists(q) || pathExists(SidecarPath(q)) || pathExists(LegacySidecarPath(q)) {
			return true
		}
	}

	return false
}

// nameTakenExcept is nameTaken allowing a rename onto the same underlying file
// (such as an APFS case-only rename "Revenue.sql" -> "revenue.sql").
func nameTakenExcept(dir, stem string, exts []string, sameAsQueryPath string) bool {
	for _, ext := range exts {
		q := filepath.Join(dir, stem+ext)
		if !SameFileOrAbsent(sameAsQueryPath, q) ||
			!SameFileOrAbsent(SidecarPath(sameAsQueryPath), SidecarPath(q)) ||
			!SameFileOrAbsent(LegacySidecarPath(sameAsQueryPath), LegacySidecarPath(q)) {
			return true
		}
	}

	return false
}

// moveSidecar renames from's sidecar (migrating a legacy .bqui.json if needed)
// to to's sidecar path under .bqlang/bqui/queries/; none is not an error.
func moveSidecar(from, to string) error {
	fromAnchor, _ := sidecarAnchorRel(from)
	fromPrimary := SidecarPath(from)
	fromLegacy := LegacySidecarPath(from)
	toPrimary := SidecarPath(to)

	var src string

	switch {
	case pathExists(fromPrimary):
		src = fromPrimary
	case pathExists(fromLegacy):
		src = fromLegacy
	default:
		return nil
	}

	if src == toPrimary {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(toPrimary), dirPerm); err != nil {
		return fmt.Errorf("store: move sidecar: %w", err)
	}

	if err := os.Rename(src, toPrimary); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("store: move sidecar: %w", err)
	}

	if src == fromPrimary {
		_ = os.Remove(fromLegacy)
		pruneBquiMetaDirs(fromAnchor, filepath.Dir(fromPrimary))
	}

	return nil
}

// moveSidecarDir moves the mirrored .bqlang/bqui/queries/<relDir> subtree when
// a folder is renamed or moved inside the same anchor.
func moveSidecarDir(anchor, fromRelDir, toRelDir string) error {
	fromRelDir, toRelDir = cleanSlashRel(fromRelDir), cleanSlashRel(toRelDir)
	if anchor == "" || fromRelDir == "" || fromRelDir == toRelDir {
		return nil
	}

	queriesRoot := filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir), QueriesMetaSubdir)
	src := filepath.Join(queriesRoot, filepath.FromSlash(fromRelDir))
	dst := filepath.Join(queriesRoot, filepath.FromSlash(toRelDir))

	if !pathExists(src) {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(dst), dirPerm); err != nil {
		return fmt.Errorf("store: move folder sidecars: %w", err)
	}

	if err := os.Rename(src, dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("store: move folder sidecars: %w", err)
	}

	pruneBquiMetaDirs(anchor, filepath.Dir(src))

	return nil
}

// copySidecar copies from's sidecar (primary or legacy) to to's sidecar under
// .bqlang/bqui/queries/; none is not an error.
func copySidecar(from, to string) error {
	b, err := fsbound.ReadFile(SidecarPath(from), MaxSidecarBytes)
	if errors.Is(err, fs.ErrNotExist) {
		b, err = fsbound.ReadFile(LegacySidecarPath(from), MaxSidecarBytes)
	}

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("store: copy sidecar: %w", err)
	}

	dst := SidecarPath(to)
	if err := os.MkdirAll(filepath.Dir(dst), dirPerm); err != nil {
		return fmt.Errorf("store: copy sidecar: %w", err)
	}

	return atomicWrite(dst, b, ".sidecar-*.tmp")
}

// TrashQueryFiles returns the files Move to Trash removes for the query at
// path: the query file itself, its .bqlang/bqui/queries/ sidecar when present,
// and any legacy .bqui.json file beside it.
func TrashQueryFiles(path string) []string {
	files := []string{path}
	if p := SidecarPath(path); pathExists(p) {
		files = append(files, p)
	}

	if leg := LegacySidecarPath(path); pathExists(leg) {
		files = append(files, leg)
	}

	return files
}
