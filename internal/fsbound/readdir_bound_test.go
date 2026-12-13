package fsbound

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestReadDirAtTheBound: truncated means the folder holds more than n
// entries, also for n <= 0, where ReadDir reads one entry to tell.
func TestReadDirAtTheBound(t *testing.T) {
	empty := t.TempDir()
	three := t.TempDir()

	for i := range 3 {
		if err := os.WriteFile(filepath.Join(three, fmt.Sprintf("f%d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range []struct {
		dir       string
		n, want   int
		truncated bool
	}{
		{empty, 0, 0, false},
		{empty, -1, 0, false},
		{empty, 1, 0, false},
		{three, 0, 0, true},
		{three, -5, 0, true},
		{three, 2, 2, true},  // bound - 1
		{three, 3, 3, false}, // exactly the bound
		{three, 4, 3, false}, // bound + 1
	} {
		got, truncated, err := ReadDir(c.dir, c.n)
		if err != nil {
			t.Fatalf("ReadDir(n=%d): %v", c.n, err)
		}

		if len(got) != c.want || truncated != c.truncated {
			t.Errorf("ReadDir(%d entries, n=%d) = %d entries, truncated %v; want %d, %v",
				map[string]int{empty: 0, three: 3}[c.dir], c.n, len(got), truncated, c.want, c.truncated)
		}
	}

	if _, _, err := ReadDir(filepath.Join(empty, "missing"), 0); err == nil {
		t.Error("ReadDir(missing, 0) did not fail")
	}
}
