package fsbound

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

type cancellableFile struct {
	ctx  context.Context
	file *os.File
}

func (r cancellableFile) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p[:min(len(p), 64<<10)])
}

// OpenRegular opens and validates the same file descriptor. An entry can
// become a FIFO after directory enumeration, so opening it must not wait
// for a writer before the type check.
func OpenRegular(path string) (*os.File, fs.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|nonblockingOpen, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// ReadOpenContext reads the already validated descriptor with cancellation and a byte limit.
func ReadOpenContext(ctx context.Context, f *os.File, info fs.FileInfo, limit int64) ([]byte, error) {
	if info.Size() > limit {
		return nil, tooLarge(f.Name(), info.Size(), limit)
	}

	// The file can grow between Stat and the read.
	reader := cancellableFile{ctx, f}
	b, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return b, err
	}

	if int64(len(b)) > limit {
		return b, tooLarge(f.Name(), int64(len(b)), limit)
	}

	return b, nil
}
