//go:build darwin

package bundle

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDarwinCloneFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	payload := append(bytes.Clone(fakeMachO), bytes.Repeat([]byte("bqui"), 256)...)

	if err := os.WriteFile(src, payload, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := cloneFile(src, dst); err != nil {
		t.Fatalf("unix.Clonefile failed on APFS: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, payload) {
		t.Fatalf("cloned content mismatch: got %d bytes, want %d", len(got), len(payload))
	}
}
