package store

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/paulourio/bqui/internal/fsbound"
)

// FindLimits bounds a content search of the library.
type FindLimits struct {
	MaxEntries int   // folders and files listed, in all
	MaxBytes   int64 // file bytes read, in all
}

// DefaultFindLimits suit a library of hand-written queries.
var DefaultFindLimits = FindLimits{MaxEntries: 20_000, MaxBytes: 128 << 20}

// FindResult is what FindQuery found and why it may have stopped early.
type FindResult struct {
	Query     Query
	Found     bool
	Truncated bool   // a limit cut the search
	Limit     string // the limit that cut it, for the status line
	Read      int    // files read
	Skipped   int    // files over MaxQueryBytes or unreadable
}

// FindQuery returns the first query, in tree display order (root and nested
// non-skipped folders up to fsbound.DefaultLimits.MaxDepth, honoring custom
// order and custom display titles), whose SQL body satisfies match.
//
// It skips symbolic links, hidden files, and skip, and does not read a file
// smaller than minSize bytes. A file over MaxQueryBytes or unreadable counts in
// Skipped. When a limit is reached the search stops with Truncated set and
// Limit naming it; that is not an error. A cancelled ctx returns ctx.Err().
func (l *Library) FindQuery(ctx context.Context, lim FindLimits, skip string, minSize int64,
	match func(body string) bool,
) (FindResult, error) {
	meta, _ := l.AnchorStore().Meta()
	f := finder{
		lib:      l,
		meta:     meta,
		lim:      lim,
		left:     lim.MaxEntries,
		maxDepth: fsbound.DefaultLimits.MaxDepth,
	}

	entries, err := f.list(l.Root)
	if err != nil {
		return f.res, fmt.Errorf("store: search library: %w", err)
	}

	if err := f.walkDir(ctx, l.Root, "", 0, entries, skip, minSize, match); err != nil {
		return f.res, err
	}

	return f.res, ctx.Err()
}

type finder struct {
	lib      *Library
	meta     TreeMeta
	lim      FindLimits
	left     int // entries still allowed
	maxDepth int
	read     int64 // bytes read so far
	res      FindResult
}

func (f *finder) walkDir(ctx context.Context, dirPath, relDir string, depth int, entries []fs.DirEntry,
	skip string, minSize int64, match func(string) bool,
) error {
	dirs, files, order := f.partitionEntries(dirPath, entries)

	for _, item := range order {
		if err := ctx.Err(); err != nil {
			return err
		}

		var (
			stop bool
			err  error
		)
		if item.isDir {
			stop, err = f.walkSubdir(ctx, dirPath, relDir, dirs[item.idx], depth, skip, minSize, match)
		} else {
			stop, err = f.visitQueryEntry(ctx, dirPath, relDir, files[item.idx], skip, minSize, match)
		}

		if err != nil || stop {
			return err
		}
	}

	return nil
}

func (f *finder) walkSubdir(
	ctx context.Context,
	dirPath, relDir, subName string,
	depth int,
	skip string,
	minSize int64,
	match func(string) bool,
) (stop bool, err error) {
	if depth+1 > f.maxDepth {
		f.cut(fmt.Sprintf("%d folder levels", f.maxDepth))

		return false, nil
	}

	if f.res.Truncated && f.left <= 0 {
		return true, nil
	}

	subPath := filepath.Join(dirPath, subName)
	subRel := joinSlash(relDir, subName)

	subEntries, lerr := f.list(subPath)
	if lerr != nil {
		return false, nil //nolint:nilerr // a folder that vanished or is unreadable is not fatal
	}

	if err = f.walkDir(ctx, subPath, subRel, depth+1, subEntries, skip, minSize, match); err != nil || f.res.Found {
		return true, err
	}

	return f.res.Truncated && f.left <= 0, nil
}

func (f *finder) visitQueryEntry(
	ctx context.Context,
	dirPath, relDir string,
	e fs.DirEntry,
	skip string,
	minSize int64,
	match func(string) bool,
) (stop bool, err error) {
	path := filepath.Join(dirPath, e.Name())
	done, ferr := f.visit(ctx, path, e, skip, minSize, match)
	if ferr != nil || done {
		if f.res.Found {
			stem, _, _ := cutQueryExt(e.Name(), f.lib.queryExts())
			f.res.Query = Query{
				Name:     stem,
				Title:    f.lib.titleFromMeta(f.meta, path, stem),
				Path:     path,
				Workbook: relDir,
			}
		}

		return true, ferr
	}

	return false, nil
}

type orderedEntry struct {
	isDir bool
	idx   int
}

func (f *finder) partitionEntries(dirPath string, es []fs.DirEntry) (dirs []string, files []fs.DirEntry, order []orderedEntry) {
	dirs = dirsOf(es)
	exts := f.lib.queryExts()
	files = queriesOf(es, exts, func(fileName string) string {
		stem, _, _ := cutQueryExt(fileName, exts)
		if t := f.lib.titleFromMeta(f.meta, filepath.Join(dirPath, fileName), stem); t != "" {
			return t
		}

		return stem
	})

	var saved []string
	if f.lib != nil {
		saved = f.meta.OrderOf(f.lib.anchorRelDir(dirPath))
	}

	order = buildEntryOrder(dirs, files, saved)

	return dirs, files, order
}

func buildEntryOrder(dirs []string, files []fs.DirEntry, saved []string) []orderedEntry {
	out := make([]orderedEntry, 0, len(dirs)+len(files))
	if len(saved) == 0 {
		for i := range dirs {
			out = append(out, orderedEntry{isDir: true, idx: i})
		}

		for i := range files {
			out = append(out, orderedEntry{isDir: false, idx: i})
		}

		return out
	}

	dirByName := make(map[string]int, len(dirs))
	for i, d := range dirs {
		dirByName[d] = i
	}

	fileByName := make(map[string]int, len(files))
	for i, e := range files {
		fileByName[e.Name()] = i
	}

	usedDir := make([]bool, len(dirs))
	usedFile := make([]bool, len(files))

	for _, name := range saved {
		if di, ok := dirByName[name]; ok && !usedDir[di] {
			usedDir[di] = true
			out = append(out, orderedEntry{isDir: true, idx: di})

			continue
		}

		if fi, ok := fileByName[name]; ok && !usedFile[fi] {
			usedFile[fi] = true
			out = append(out, orderedEntry{isDir: false, idx: fi})
		}
	}

	for i := range dirs {
		if !usedDir[i] {
			out = append(out, orderedEntry{isDir: true, idx: i})
		}
	}

	for i := range files {
		if !usedFile[i] {
			out = append(out, orderedEntry{isDir: false, idx: i})
		}
	}

	return out
}

func (f *finder) cut(limit string) {
	f.res.Truncated, f.res.Limit = true, limit
}

func (f *finder) list(dir string) ([]fs.DirEntry, error) {
	es, truncated, err := fsbound.ReadDir(dir, f.left)
	if err != nil {
		return nil, err
	}

	f.left -= len(es)
	if truncated {
		f.cut(fmt.Sprintf("%d entries", f.lim.MaxEntries))
	}

	return es, nil
}

// visit checks one file; done reports that the search is over (found or
// cut by the byte limit).
func (f *finder) visit(ctx context.Context, path string, e fs.DirEntry, skip string, minSize int64,
	match func(string) bool,
) (done bool, err error) {
	if cerr := ctx.Err(); cerr != nil {
		return true, cerr
	}

	if path == skip {
		return false, nil
	}

	info, err := e.Info()
	if err != nil {
		f.res.Skipped++

		return false, nil //nolint:nilerr // a file that vanished is skipped
	}

	switch size := info.Size(); {
	case size < minSize:
		return false, nil
	case size > MaxQueryBytes:
		f.res.Skipped++

		return false, nil
	case f.read+size > f.lim.MaxBytes:
		f.cut(fmt.Sprintf("%d MiB", f.lim.MaxBytes>>20))

		return true, nil
	default:
		f.read += size
	}

	_, body, err := ReadQuery(path)
	if err != nil {
		f.res.Skipped++ // unreadable, a bad header, or it grew after Info

		return false, nil //nolint:nilerr // one bad file does not end the search
	}

	f.res.Read++
	f.res.Found = match(body)

	return f.res.Found, nil
}

func dirsOf(es []fs.DirEntry) []string {
	var out []string

	for _, e := range es {
		if e.IsDir() && !fsbound.SkipDir(e.Name()) {
			out = append(out, e.Name())
		}
	}

	slices.SortFunc(out, compareNames)

	return out
}

func queriesOf(es []fs.DirEntry, exts []string, label func(fileName string) string) []fs.DirEntry {
	var out []fs.DirEntry

	for _, e := range es {
		if _, _, ok := cutQueryExt(e.Name(), exts); ok && e.Type().IsRegular() {
			out = append(out, e)
		}
	}

	slices.SortFunc(out, func(a, b fs.DirEntry) int {
		if c := compareNames(label(a.Name()), label(b.Name())); c != 0 {
			return c
		}

		sa, _, _ := cutQueryExt(a.Name(), exts)
		sb, _, _ := cutQueryExt(b.Name(), exts)

		return compareNames(sa, sb)
	})

	return out
}
