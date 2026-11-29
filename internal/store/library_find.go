package store

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// FindLimits bounds a content search of the library.
type FindLimits struct {
	MaxEntries int   // workbooks and files listed, in all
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

// FindQuery returns the first query, in tree order (workbooks, then their
// queries, both by compareNames), whose SQL body satisfies match.
//
// It looks only where the tree does: non-hidden workbook folders and the
// non-hidden regular .sql files directly inside them (no subfolders, no
// symbolic links). It skips the file at skip and does not read a file
// smaller than minSize bytes, since its body cannot match. A file over
// MaxQueryBytes or one that fails to read is counted in Skipped. When a
// limit is reached the search stops with Truncated set and Limit naming
// it; that is not an error. A cancelled ctx returns ctx.Err().
func (l *Library) FindQuery(ctx context.Context, lim FindLimits, skip string, minSize int64,
	match func(body string) bool,
) (FindResult, error) {
	f := finder{lim: lim, left: lim.MaxEntries}

	wbs, err := f.list(l.Root)
	if err != nil {
		return f.res, fmt.Errorf("store: search library: %w", err)
	}

	for _, wb := range dirsOf(wbs) {
		files, lerr := f.list(filepath.Join(l.Root, wb))
		if lerr != nil {
			continue // a workbook that vanished or is unreadable is not fatal
		}

		for _, e := range queriesOf(files) {
			path := filepath.Join(l.Root, wb, e.Name())

			done, ferr := f.visit(ctx, path, e, skip, minSize, match)
			if ferr != nil || done {
				if f.res.Found {
					name := strings.TrimSuffix(e.Name(), sqlExt)
					f.res.Query = Query{Name: name, Path: path, Workbook: wb}
				}

				return f.res, ferr
			}
		}

		if f.res.Truncated {
			break
		}
	}

	return f.res, ctx.Err()
}

type finder struct {
	lim  FindLimits
	left int   // entries still allowed
	read int64 // bytes read so far
	res  FindResult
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
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}

	slices.SortFunc(out, compareNames)

	return out
}

func queriesOf(es []fs.DirEntry) []fs.DirEntry {
	var out []fs.DirEntry

	for _, e := range es {
		name, ok := strings.CutSuffix(e.Name(), sqlExt)
		if ok && e.Type().IsRegular() && !strings.HasPrefix(name, ".") {
			out = append(out, e)
		}
	}

	slices.SortFunc(out, func(a, b fs.DirEntry) int {
		return compareNames(strings.TrimSuffix(a.Name(), sqlExt), strings.TrimSuffix(b.Name(), sqlExt))
	})

	return out
}
