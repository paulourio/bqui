package store

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
)

// IDScan is the set of query file IDs in a library.
type IDScan struct {
	IDs           map[string]bool
	Truncated     bool   // a limit cut the scan
	Limit         string // the limit that cut it
	Read, Skipped int    // headers read; files without a readable ID
}

// QueryIDs reads the header ID of every query the tree shows (as
// FindQuery walks: non-hidden workbooks, their non-hidden regular .sql
// files, no links), 64 KiB per file, within lim (entries, bytes). Each
// file counts at most 64 KiB against lim.MaxBytes. A file without an ID,
// with a header past 64 KiB or a bad one, or unreadable, counts in
// Skipped. When a limit is reached the scan stops with Truncated set and
// Limit naming it; that is not an error. A cancelled ctx returns
// ctx.Err().
func (l *Library) QueryIDs(ctx context.Context, lim FindLimits) (IDScan, error) {
	s := idScanner{f: finder{lim: lim, left: lim.MaxEntries}, scan: IDScan{IDs: map[string]bool{}}}

	err := s.run(ctx, l.Root)
	s.scan.Truncated, s.scan.Limit = s.f.res.Truncated, s.f.res.Limit

	return s.scan, err
}

type idScanner struct {
	f finder

	read int64 // head bytes counted against lim.MaxBytes
	scan IDScan
}

func (s *idScanner) run(ctx context.Context, root string) error {
	wbs, err := s.f.list(root)
	if err != nil {
		return fmt.Errorf("store: query ids: %w", err)
	}

	for _, wb := range dirsOf(wbs) {
		if s.f.res.Truncated {
			return nil
		}

		files, lerr := s.f.list(filepath.Join(root, wb))
		if lerr != nil {
			continue // a workbook that vanished or is unreadable is not fatal
		}

		for _, e := range queriesOf(files) {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}

			if !s.visit(filepath.Join(root, wb, e.Name()), e) {
				return nil
			}
		}
	}

	return ctx.Err()
}

// visit reads one file's ID; false means the byte limit cut the scan.
func (s *idScanner) visit(path string, e fs.DirEntry) bool {
	info, err := e.Info()
	if err != nil {
		s.scan.Skipped++ // vanished since the listing

		return true
	}

	size := min(info.Size(), listHeadBytes)
	if s.read+size > s.f.lim.MaxBytes {
		s.f.cut(fmt.Sprintf("%d MiB", s.f.lim.MaxBytes>>20))

		return false
	}

	s.read += size

	id, err := QueryID(path)
	if err == nil {
		s.scan.Read++
	}

	if err != nil || id == "" {
		s.scan.Skipped++
	} else {
		s.scan.IDs[id] = true
	}

	return true
}
