// Package fsbound reads user folders and files within fixed limits, so a
// folder that holds a repository checkout, a dependency tree or a data
// dump cannot stall the app or exhaust its memory.
//
// Every recursive walk and every read of a user-supplied file goes through
// this package (see CLAUDE.md, "Bounded resources").
package fsbound

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const maxPreallocCap = 16<<20 + 1

// ErrTooLarge reports a file over the caller's size limit.
var ErrTooLarge = errors.New("file too large")

// Limits caps a walk. Entries counts files and folders visited; MaxDepth
// counts folders below the root (the root's own files are at depth 0).
type Limits struct {
	MaxEntries int
	MaxDepth   int
}

// DefaultLimits suit a folder of hand-written files.
var DefaultLimits = Limits{MaxEntries: 20_000, MaxDepth: 8}

// skippedDirs are dependency, build and cache trees. Hidden folders (.git,
// .venv, .idea, ...) are skipped by name.
var skippedDirs = map[string]bool{
	"node_modules":     true,
	"bower_components": true,
	"vendor":           true,
	"site-packages":    true,
	"__pycache__":      true,
	"dbt_packages":     true,
	"target":           true,
	"dist":             true,
	"build":            true,
}

// SkipDir reports whether a walk leaves out the folder called name.
func SkipDir(name string) bool {
	return strings.HasPrefix(name, ".") || skippedDirs[name]
}

// Walk calls fn for every regular file below root, in lexical order.
//
//   - It skips the folders SkipDir names and unreadable subfolders, and
//     does not follow symbolic links.
//   - It stops after lim.MaxEntries entries and does not enter folders
//     deeper than lim.MaxDepth; truncated reports either cut.
//   - A missing root yields no files and no error. An error from fn ends
//     the walk and is returned.
func Walk(root string, lim Limits, fn func(path string, d fs.DirEntry) error) (truncated bool, err error) {
	w := walker{root: root, lim: lim, fn: fn}
	err = filepath.WalkDir(root, w.visit)

	return w.truncated, err
}

type walker struct {
	root      string
	lim       Limits
	fn        func(path string, d fs.DirEntry) error
	entries   int
	truncated bool
}

func (w *walker) visit(path string, d fs.DirEntry, werr error) error {
	switch {
	case werr != nil:
		return w.failed(path, d, werr)
	case path == w.root:
		return nil
	}

	if w.entries++; w.entries > w.lim.MaxEntries {
		w.truncated = true

		return filepath.SkipAll
	}

	if d.IsDir() {
		return w.enter(path, d.Name())
	}

	if !d.Type().IsRegular() {
		return nil
	}

	return w.fn(path, d)
}

// failed handles an unreadable entry: a missing root ends the walk
// quietly, another root error is returned, and anything below the root is
// skipped.
func (w *walker) failed(path string, d fs.DirEntry, werr error) error {
	if path == w.root {
		if errors.Is(werr, fs.ErrNotExist) {
			return filepath.SkipAll
		}

		return werr
	}

	if d != nil && d.IsDir() {
		return filepath.SkipDir
	}

	return nil
}

func (w *walker) enter(path, name string) error {
	if SkipDir(name) {
		return filepath.SkipDir
	}

	if depth(w.root, path) > w.lim.MaxDepth {
		w.truncated = true

		return filepath.SkipDir
	}

	return nil
}

// depth counts the folders between root and path (a folder directly in
// root has depth 1).
func depth(root, path string) int {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return 0
	}

	return strings.Count(filepath.ToSlash(rel), "/") + 1
}

// ReadDir lists at most n entries of one folder, sorted by name, without
// recursing and without filtering: the caller decides which entries count.
// truncated reports that the folder holds more than n entries; the n kept
// are the first the system returned, not the first by name. With n <= 0 it
// reads one entry to tell an empty folder (not truncated) from a full one.
func ReadDir(dir string, n int) (entries []fs.DirEntry, truncated bool, err error) {
	n = max(n, 0)

	f, err := os.Open(dir)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	entries, err = f.ReadDir(n + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}

	if len(entries) > n {
		entries, truncated = entries[:n], true
	}

	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })

	return entries, truncated, nil
}

// ReadFile reads a regular file of at most limit bytes. A larger file, or a
// device or pipe, fails with ErrTooLarge or an error naming its kind,
// without reading it.
func ReadFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}

	if info.Size() > limit {
		return nil, tooLarge(path, info.Size(), limit)
	}

	// The file can grow between Stat and the read.
	readLimit := limit
	if limit < math.MaxInt64 {
		readLimit = limit + 1
	}

	b, err := readBounded(f, info.Size(), readLimit)
	if err != nil {
		return nil, err
	}

	if int64(len(b)) > limit {
		return nil, tooLarge(path, int64(len(b)), limit)
	}

	return b, nil
}

// ReadHead reads at most n bytes from the start of a regular file.
func ReadHead(path string, n int) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}

	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}

	return readBounded(f, info.Size(), int64(n))
}

func readBounded(f *os.File, sizeHint, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, nil
	}

	initCap := min(max(sizeHint, 0)+1, min(limit, int64(maxPreallocCap)))
	b := make([]byte, 0, initCap)

	for int64(len(b)) < limit {
		if len(b) == cap(b) {
			grow := min(limit-int64(len(b)), 4096)
			b = slices.Grow(b, int(grow))
		}

		end := cap(b)
		if rem := limit - int64(len(b)); rem < int64(end-len(b)) {
			end = len(b) + int(rem)
		}

		n, err := f.Read(b[len(b):end])
		b = b[:len(b)+n]

		if err != nil {
			if errors.Is(err, io.EOF) {
				return b, nil
			}

			return nil, err
		}
	}

	return b, nil
}

func tooLarge(path string, size, limit int64) error {
	return fmt.Errorf("%s is %s, over the %s limit: %w", filepath.Base(path), mib(size), mib(limit), ErrTooLarge)
}

func mib(n int64) string {
	const m = 1 << 20
	if n >= m {
		return fmt.Sprintf("%.1f MiB", float64(n)/m)
	}

	return fmt.Sprintf("%d KiB", (n+1023)/1024)
}
