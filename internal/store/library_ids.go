package store

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// IDScan is the set of query file IDs in a library.
type IDScan struct {
	IDs       map[string]bool
	Truncated bool   // a limit or an unreadable entry cut the scan: it is not complete
	Limit     string // what cut it
	// Read counts the heads read; Skipped the files without a readable
	// ID (no header, or unreadable).
	Read, Skipped int
}

// QueryIDs reads the header ID of every query the tree shows, the files
// Library.Queries lists: in each non-hidden workbook folder (a link to
// a folder is not one), every non-hidden .sql entry that is not a
// folder, a symbolic link included (its target is read). It reads 64 KiB
// per file, within lim (entries, bytes); each file counts at most 64 KiB
// against lim.MaxBytes.
//
// A file without a header has no ID and is skipped. A query the scan
// cannot be sure about (an unreadable workbook or file, a bad header, a
// header that does not end within 64 KiB) may still hold an ID, so it
// makes the scan incomplete: Truncated is set with Limit counting the
// unreadable entries, and the scan goes on. When a limit is reached the
// scan stops with Truncated set and Limit naming the limit. Neither is an
// error. A cancelled ctx returns ctx.Err().
func (l *Library) QueryIDs(ctx context.Context, lim FindLimits) (IDScan, error) {
	s := idScanner{f: finder{lim: lim, left: lim.MaxEntries}, scan: IDScan{IDs: map[string]bool{}}}

	err := s.run(ctx, l.Root)
	if !s.f.res.Truncated && s.unsure > 0 {
		s.f.cut(fmt.Sprintf("%d unreadable entries", s.unsure))
	}

	s.scan.Truncated, s.scan.Limit = s.f.res.Truncated, s.f.res.Limit

	return s.scan, err
}

type idScanner struct {
	f finder

	read   int64 // head bytes counted against lim.MaxBytes
	unsure int   // workbooks and files that may hold IDs the scan could not read
	scan   IDScan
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
			s.unsure++ // a workbook that vanished or is unreadable

			continue
		}

		for _, e := range treeQueries(files) {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}

			if !s.visit(filepath.Join(root, wb, e.Name())) {
				return nil
			}
		}
	}

	return ctx.Err()
}

// visit reads one file's ID; false means the byte limit cut the scan.
func (s *idScanner) visit(path string) bool {
	info, err := os.Stat(path) // a link's target, as the tree opens it
	if err != nil {
		s.unsure++ // vanished since the listing, or a broken link

		return true
	}

	if !info.Mode().IsRegular() {
		s.scan.Skipped++ // a FIFO, device or socket holds no ID; opening a FIFO would block

		return true
	}

	size := min(info.Size(), listHeadBytes)
	if s.read+size > s.f.lim.MaxBytes {
		s.f.cut(fmt.Sprintf("%d MiB", s.f.lim.MaxBytes>>20))

		return false
	}

	s.read += size

	id, ok := s.headID(path)
	switch {
	case !ok:
		s.unsure++
		s.scan.Skipped++
	case id == "":
		s.scan.Skipped++
	default:
		s.scan.IDs[id] = true
	}

	return true
}

// headID reads path's header ID from its first 64 KiB; ok is false when
// the file may have one the scan cannot read.
func (s *idScanner) headID(path string) (id string, ok bool) {
	head, err := fsbound.ReadHead(path, listHeadBytes)
	if err != nil {
		return "", false
	}

	s.scan.Read++

	if bytes.HasPrefix(head, []byte(headerOpen)) && !bytes.Contains(head, []byte(headerClose)) {
		return "", false // the header goes on past the head
	}

	q, _, err := parseQuery(path, head)
	if err != nil {
		return "", false
	}

	return q.ID, true
}

// treeQueries keeps the entries Library.Queries lists: a .sql name not
// starting with a dot, not a folder (links included).
func treeQueries(es []fs.DirEntry) []fs.DirEntry {
	var out []fs.DirEntry

	for _, e := range es {
		name, ok := strings.CutSuffix(e.Name(), sqlExt)
		if ok && !e.IsDir() && !strings.HasPrefix(name, ".") {
			out = append(out, e)
		}
	}

	return out
}
