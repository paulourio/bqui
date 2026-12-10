package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Query file extensions. A Library lists the files whose names end in one
// of its extensions as queries ([ui.folders] extensions); a new query takes
// the first one, and a renamed, moved or copied query keeps its own.
const (
	// MaxQueryExts bounds the extension list.
	MaxQueryExts = 16
	// MaxQueryExtBytes bounds one extension, dot included, so a sanitized
	// stem (maxSanitizedStemBytes) and its "-999" suffix still fit in a
	// 255-byte file name.
	MaxQueryExtBytes = 10
)

// defaultQueryExts is the list a Library uses until SetQueryExts.
var defaultQueryExts = []string{sqlExt, ".bql"}

// DefaultQueryExts returns the extensions a Library lists when the user
// file names none: .sql, then .bql.
func DefaultQueryExts() []string { return slices.Clone(defaultQueryExts) }

// CheckQueryExts validates and normalizes an extension list: each entry
// gets a leading dot when it lacks one, duplicates go, and the order stays.
// It fails on an empty list, more than MaxQueryExts entries, or an entry
// that is not a plain file extension of at most MaxQueryExtBytes.
func CheckQueryExts(exts []string) ([]string, error) {
	if len(exts) == 0 {
		return nil, errors.New("use at least one extension, such as \".sql\"")
	}

	if len(exts) > MaxQueryExts {
		return nil, fmt.Errorf("%d extensions: use at most %d", len(exts), MaxQueryExts)
	}

	out := make([]string, 0, len(exts))

	for _, raw := range exts {
		ext := strings.TrimSpace(raw)
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}

		if err := checkQueryExt(ext); err != nil {
			return nil, fmt.Errorf("%q: %w", raw, err)
		}

		if !slices.Contains(out, ext) {
			out = append(out, ext)
		}
	}

	return out, nil
}

func checkQueryExt(ext string) error {
	if len(ext) < 2 || len(ext) > MaxQueryExtBytes {
		return fmt.Errorf("use an extension such as \".sql\", of at most %d characters", MaxQueryExtBytes-1)
	}

	if strings.HasSuffix(ext, ".") || strings.Contains(ext, "..") {
		return errors.New("use an extension such as \".sql\"")
	}

	for _, r := range ext[1:] {
		if r <= ' ' || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return errors.New("use letters, digits, dots, dashes or underscores")
		}
	}

	return nil
}

// QueryExts returns the extensions l lists as queries.
func (l *Library) QueryExts() []string { return slices.Clone(l.queryExts()) }

func (l *Library) queryExts() []string {
	if l != nil {
		if p := l.exts.Load(); p != nil {
			return *p
		}
	}

	return defaultQueryExts
}

// SetQueryExts makes l list files with these extensions as queries,
// checked by CheckQueryExts; an invalid list keeps the current one and
// returns the error. changed reports whether the list differs from the
// one before, in which case the cached listings are dropped and the caller
// reads the tree again.
func (l *Library) SetQueryExts(exts []string) (changed bool, err error) {
	exts, err = CheckQueryExts(exts)
	if err != nil {
		return false, err
	}

	if slices.Equal(exts, l.queryExts()) {
		return false, nil
	}

	l.exts.Store(&exts)
	l.Invalidate()

	return true, nil
}

// newQueryExt is the extension of a query l creates.
func (l *Library) newQueryExt() string { return l.queryExts()[0] }

// cutQueryExt splits a file name into its stem and the longest extension
// of exts it ends in. ok is false when none matches, or when the stem is
// empty or starts with a dot (hidden files are never queries). Matching is
// case-sensitive, as the list is written.
func cutQueryExt(name string, exts []string) (stem, ext string, ok bool) {
	for _, e := range exts {
		if len(e) > len(ext) && strings.HasSuffix(name, e) {
			ext = e
		}
	}

	stem = name[:len(name)-len(ext)]
	if ext == "" || stem == "" || strings.HasPrefix(stem, ".") {
		return "", "", false
	}

	return stem, ext, true
}

// queryExtOf returns the extension a query file at path carries under l:
// the longest of l's extensions it ends in, else its file extension, so a
// query keeps its extension through a rename even after the list changed.
func (l *Library) queryExtOf(path string) string {
	base := filepath.Base(path)
	if _, ext, ok := cutQueryExt(base, l.queryExts()); ok {
		return ext
	}

	if ext := filepath.Ext(base); ext != "" && ext != base {
		return ext
	}

	return l.newQueryExt()
}

// queryStem returns the file name without its extension: the stem tree.json
// titles compare against.
func queryStem(base string) string { return strings.TrimSuffix(base, filepath.Ext(base)) }

// NewQueryPath is the path a new query named stem gets in workbook ("" for
// Root): its file takes the first query extension. It creates nothing.
func (l *Library) NewQueryPath(workbook, stem string) string {
	return filepath.Join(l.dirOf(workbook), stem+l.newQueryExt())
}
