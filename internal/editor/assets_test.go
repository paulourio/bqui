package editor

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// TestOpenRecordsMisses checks that a request for a missing asset is
// counted and named, that served assets are not, and that the kept paths
// stay bounded while the count goes on.
func TestOpenRecordsMisses(t *testing.T) {
	n0, _ := Misses()

	// Control: served assets, gzipped and plain, record nothing.
	for _, p := range []string{"/index.html", "/monaco/vs/loader.js"} {
		if _, err := Open(p); err != nil {
			t.Fatalf("Open(%q): %v", p, err)
		}
	}

	if n, _ := Misses(); n != n0 {
		t.Fatalf("served assets counted as misses: %d -> %d", n0, n)
	}

	if _, err := Open("/monaco/vs/no-such-chunk.js"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open(missing) = %v, want ErrNotFound", err)
	}

	n, paths := Misses()
	if n != n0+1 || len(paths) == 0 || paths[len(paths)-1] != "/monaco/vs/no-such-chunk.js" {
		t.Fatalf("after one miss: n=%d (want %d), paths %q", n, n0+1, paths)
	}

	for i := range maxMissPaths + 4 {
		_, _ = Open(fmt.Sprintf("/missing-%d.js", i))
	}

	n, paths = Misses()
	if n != n0+1+maxMissPaths+4 {
		t.Errorf("count %d, want %d", n, n0+1+maxMissPaths+4)
	}

	if want := fmt.Sprintf("/missing-%d.js", maxMissPaths+3); len(paths) != maxMissPaths || paths[len(paths)-1] != want {
		t.Errorf("kept %d paths %q, want %d ending with %q", len(paths), paths, maxMissPaths, want)
	}
}

// Open serves an embedded .gz file only decompressed, under the name
// without .gz; asking for the compressed file is a miss. The control is the
// same asset by its plain name.
func TestOpenRefusesCompressedPath(t *testing.T) {
	plain, err := Open("/monaco/vs/loader.js")
	if err != nil || len(plain.Body) == 0 || bytes.HasPrefix(plain.Body, []byte{0x1f, 0x8b}) {
		t.Fatalf("Open(loader.js) = %d bytes, %v; want the decompressed file", len(plain.Body), err)
	}

	n0, _ := Misses()

	if a, err := Open("/monaco/vs/loader.js.gz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open(loader.js.gz) = %d bytes, %v; want ErrNotFound", len(a.Body), err)
	}

	if n, paths := Misses(); n != n0+1 || paths[len(paths)-1] != "/monaco/vs/loader.js.gz" {
		t.Errorf("after the .gz request: %d misses (want %d), last %q", n, n0+1, paths[len(paths)-1])
	}
}
