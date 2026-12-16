// Package fsbound reads user folders and files within fixed limits, so a
// folder that holds a repository checkout, a dependency tree or a data
// dump cannot stall the app or exhaust its memory.
//
// Every recursive walk and every read of a user-supplied file goes through
// this package (see AGENTS.md, "Bounded resources").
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
	"syscall"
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

// Walk calls fn for every regular file below root, in lexical order when
// truncated is false (a folder cut at lim.MaxEntries visits the entries the
// system returned before the cut, sorted by name).
//
//   - It skips the folders SkipDir names and unreadable subfolders, and
//     does not follow symbolic links.
//   - It stops after lim.MaxEntries entries and does not enter folders
//     deeper than lim.MaxDepth; truncated reports either cut.
//   - A missing or non-directory root yields no files and no error. An
//     error from fn ends the walk and is returned.
func Walk(root string, lim Limits, fn func(path string, d fs.DirEntry) error) (truncated bool, err error) {
	return walk(root, lim, nil, fn, false)
}

// Inspect walks every entry below root within Walk's entry and depth budgets,
// without skipping hidden or dependency folders or non-regular entries. For
// each directory entry, visitDir (when non-nil) runs before descending:
// returning fs.SkipDir skips descending without marking the walk truncated,
// and any other error ends the walk. For every non-directory entry (regular
// files, symbolic links, pipes, devices), visitEntry (when non-nil) runs.
// truncated reports only that lim.MaxEntries or lim.MaxDepth cut the walk.
func Inspect(root string, lim Limits, visitDir, visitEntry func(path string, d fs.DirEntry) error) (truncated bool, err error) {
	return walk(root, lim, visitDir, visitEntry, true)
}

func walk(root string, lim Limits, visitDir, visitEntry func(string, fs.DirEntry) error, strict bool) (bool, error) {
	info, err := os.Lstat(root)
	if err != nil {
		if !strict && errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !info.IsDir() {
		if strict {
			return false, fmt.Errorf("%s is not a directory", filepath.Base(root))
		}
		return false, nil
	}
	w := walker{lim: lim, visitDir: visitDir, visitEntry: visitEntry, strict: strict}
	err = w.dir(root, 0)
	if errors.Is(err, fs.SkipAll) {
		err = nil
	}
	return w.truncated, err
}

type walker struct {
	lim                  Limits
	visitDir, visitEntry func(string, fs.DirEntry) error
	strict, truncated    bool
}

// Read only the remaining budget plus one lookahead. As in ReadDir,
// a truncated directory retains a sorted filesystem-order prefix.
func (w *walker) dir(path string, depth int) error {
	entries, cut, err := readDir(path, w.lim.MaxEntries, syscall.O_NOFOLLOW)
	if err != nil {
		if depth == 0 || w.strict {
			return err
		}
		return nil
	}
	w.truncated = w.truncated || cut
	for _, entry := range entries {
		if w.lim.MaxEntries <= 0 {
			w.truncated = true
			return fs.SkipAll
		}
		w.lim.MaxEntries--
		child := filepath.Join(path, entry.Name())
		if err := w.visit(child, entry, depth); err != nil {
			if errors.Is(err, fs.SkipDir) {
				return nil
			}
			return err
		}
	}
	return nil
}

func (w *walker) visit(path string, d fs.DirEntry, depth int) error {
	if w.strict {
		return w.visitStrict(path, d, depth)
	}

	switch {
	case d.IsDir() && SkipDir(d.Name()), !d.IsDir() && !d.Type().IsRegular():
		return nil
	case d.IsDir() && depth >= w.lim.MaxDepth:
		w.truncated = true
	case d.IsDir():
		return w.dir(path, depth+1)
	default:
		return w.visitEntry(path, d)
	}
	return nil
}

func (w *walker) visitStrict(path string, d fs.DirEntry, depth int) error {
	if !d.IsDir() {
		if w.visitEntry != nil {
			return w.visitEntry(path, d)
		}
		return nil
	}

	if w.visitDir != nil {
		if err := w.visitDir(path, d); err != nil {
			if errors.Is(err, fs.SkipDir) {
				return nil
			}
			return err
		}
	}

	if depth >= w.lim.MaxDepth {
		w.truncated = true
		return nil
	}

	return w.dir(path, depth+1)
}

// ReadDir lists at most n entries of one folder, sorted by name, without
// recursing and without filtering: the caller decides which entries count.
// truncated reports that the folder holds more than n entries; the n kept
// are the first the system returned, not the first by name. With n <= 0 it
// reads one entry to tell an empty folder (not truncated) from a full one.
func ReadDir(dir string, n int) (entries []fs.DirEntry, truncated bool, err error) {
	return readDir(dir, n, 0)
}

func readDir(dir string, n, flags int) (entries []fs.DirEntry, truncated bool, err error) {
	n = min(max(n, 0), math.MaxInt-1)

	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK|flags, 0)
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
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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

	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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
