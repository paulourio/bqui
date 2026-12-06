//go:build unix

package picker

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

func TestPreviewReplacedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.sql")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan bool, 1)
	go func() {
		_, nameErr := store.QueryPreview(path, 0, 0, 128, false)
		_, lineErr := store.QueryPreview(path, 0, 0, 128, true)
		_, idErr := store.PickerQueryID(path)
		done <- nameErr != nil && lineErr != nil && idErr != nil
	}()
	select {
	case rejected := <-done:
		if !rejected {
			t.Fatal("picker accepted a FIFO after enumeration")
		}
	case <-time.After(2 * time.Second):
		if f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0); err == nil {
			defer f.Close()
		}
		t.Fatal("a replaced file blocked picker teardown")
	}
}
