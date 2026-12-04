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

// A query's sidecar holds what bqui shows with the query's results, next
// to the query file so it travels with it: top-words.sql has
// top-words.bqui.json. Each section is the opaque record of its owner
// (colstyle's column styles, chartdata's chart picks), stored as is:
//
//	{
//	  "v": 1,
//	  "styles": {"v": 1, "columns": [{"name": "total", "format": {"kind": "currency"}}]},
//	  "chart": {"v": 1, "type": "bar", "x": "day", "y": ["total"]}
//	}
//
// Sections this version does not know are kept when it writes the file
// again. A query with no section has no sidecar.
const (
	// SidecarExt replaces a query file's .sql in its sidecar's name.
	SidecarExt = ".bqui.json"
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

// SidecarPath is the sidecar of the query file at queryPath.
func SidecarPath(queryPath string) string {
	return strings.TrimSuffix(queryPath, filepath.Ext(queryPath)) + SidecarExt
}

// ReadSidecar reads the sidecar of the query file at queryPath; exists
// is false when there is none (the empty Sidecar). A file over
// MaxSidecarBytes or not valid JSON fails with ErrSidecarUnreadable.
func ReadSidecar(queryPath string) (s Sidecar, exists bool, err error) {
	path := SidecarPath(queryPath)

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

// WriteSidecar writes the sidecar of the query file at queryPath
// atomically; an empty s removes it. The query's folder must exist: a
// write never recreates a folder moved to the Trash.
func WriteSidecar(queryPath string, s Sidecar) error {
	path := SidecarPath(queryPath)

	if s.IsEmpty() {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: remove sidecar: %w", err)
		}

		return nil
	}

	b, err := EncodeSidecar(s)
	if err != nil {
		return err
	}

	if len(b) > MaxSidecarBytes {
		return fmt.Errorf("store: the sidecar of %d bytes is over the %d KiB limit: %w", len(b), MaxSidecarBytes>>10, fsbound.ErrTooLarge)
	}

	return atomicWrite(path, b, ".sidecar-*.tmp")
}

// nameTaken reports whether a query named stem+.sql in dir would clash:
// its file or its sidecar exists (a sidecar left behind must not be
// adopted by a new query).
func nameTaken(dir, stem string) bool {
	return pathExists(filepath.Join(dir, stem+sqlExt)) || pathExists(filepath.Join(dir, stem+SidecarExt))
}

// moveSidecar renames from's sidecar to to's; none is not an error.
func moveSidecar(from, to string) error {
	err := os.Rename(SidecarPath(from), SidecarPath(to))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("store: move sidecar: %w", err)
	}

	return nil
}

// copySidecar copies from's sidecar to to's; none is not an error. The
// file is read within MaxSidecarBytes and copied as is.
func copySidecar(from, to string) error {
	b, err := fsbound.ReadFile(SidecarPath(from), MaxSidecarBytes)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("store: copy sidecar: %w", err)
	}

	return atomicWrite(SidecarPath(to), b, ".sidecar-*.tmp")
}

// TrashQueryFiles is the files Move to Trash takes for the query at
// path: the query file, and its sidecar when there is one.
func TrashQueryFiles(path string) []string {
	files := []string{path}
	if pathExists(SidecarPath(path)) {
		files = append(files, SidecarPath(path))
	}

	return files
}
