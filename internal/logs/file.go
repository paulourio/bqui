package logs

import (
	"errors"
	"fmt"
	"os"
)

// rotatingFile appends to path and, when a write would take it past max
// bytes, shifts path → path.1 → … → path.keep (dropping the oldest) and
// starts a new file. Write reconciles its size via Stat before rotating so
// direct native writes to redirected fd 2 count toward max.
//
// Callers serialize Write and Close (the handler's sink lock does).
type rotatingFile struct {
	path string
	max  int64
	keep int
	// reopened runs with each newly opened file (fd 2 follows the log).
	reopened func(*os.File)

	f      *os.File
	size   int64
	closed bool
}

func openRotating(path string, maxBytes int64, keep int, reopened func(*os.File)) (*rotatingFile, error) {
	r := &rotatingFile{path: path, max: maxBytes, keep: keep, reopened: reopened}
	if err := r.open(); err != nil {
		return nil, err
	}

	return r, nil
}

func (r *rotatingFile) open() error {
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return fmt.Errorf("logs: %w", err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()

		return fmt.Errorf("logs: %w", err)
	}

	r.f, r.size = f, info.Size()
	if r.reopened != nil {
		r.reopened(f)
	}

	return nil
}

// Write appends p, rotating first when p would take the file past max.
// A record larger than max still goes whole into a fresh file. After a
// failed reopen, each Write tries to open the file again.
func (r *rotatingFile) Write(p []byte) (int, error) {
	if r.closed {
		return 0, os.ErrClosed
	}

	if r.f != nil {
		if info, err := r.f.Stat(); err == nil {
			r.size = info.Size()
		}
	}

	if r.f != nil && r.size > 0 && r.size+int64(len(p)) > r.max {
		_ = r.f.Close()
		r.f = nil

		shift(r.path, r.keep)
	}

	if r.f == nil {
		if err := r.open(); err != nil {
			return 0, err
		}
	}

	n, err := r.f.Write(p)
	r.size += int64(n)

	return n, err
}

// Close closes the file; later writes fail instead of reopening it.
func (r *rotatingFile) Close() error {
	r.closed = true

	if r.f == nil {
		return nil
	}

	err := r.f.Close()
	r.f = nil

	return err
}

// shift renames path.(keep-1) → path.keep, …, path → path.1. A missing
// file in the chain is skipped.
func shift(path string, keep int) {
	for i := keep - 1; i >= 1; i-- {
		renameIfExists(fmt.Sprintf("%s.%d", path, i), fmt.Sprintf("%s.%d", path, i+1))
	}

	renameIfExists(path, path+".1")
}

func renameIfExists(from, to string) {
	if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
		// Nothing to log to: the log itself is what is rotating.
		_, _ = fmt.Fprintln(os.Stderr, "bqui: rotating the log:", err)
	}
}
