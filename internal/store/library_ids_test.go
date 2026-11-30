package store

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func header(id string) string {
	return headerOpen + `id = "` + id + `"` + "\n" + headerClose + "SELECT 1\n"
}

func queryIDs(t *testing.T, l *Library, lim FindLimits) IDScan {
	t.Helper()

	scan, err := l.QueryIDs(context.Background(), lim)
	if err != nil {
		t.Fatal(err)
	}

	return scan
}

func sortedIDs(s IDScan) []string { return slices.Sorted(maps.Keys(s.IDs)) }

// TestQueryIDsLooksWhereTheTreeDoes reads the IDs of exactly the queries
// Library.Queries lists: hidden workbooks and files, other extensions,
// subfolders and linked workbooks are skipped; a linked query file is
// read through its link.
func TestQueryIDsLooksWhereTheTreeDoes(t *testing.T) {
	l := findLib(t, map[string]string{
		"wb/a.sql":        header("a"),
		"wb/b.sql":        header("b"),
		"wb/noid.sql":     "SELECT 2\n",
		"wb/.hidden.sql":  header("hidden-file"),
		"wb/notes.txt":    header("txt"),
		"wb/sub/deep.sql": header("deep"),
		".hidden/x.sql":   header("hidden-wb"),
		"other/c.sql":     header("c"),
	})

	// Links to a file and a workbook outside the library.
	outside := findLib(t, map[string]string{"wb/link.sql": header("linked-file"), "wb/d.sql": header("d")})
	if err := os.Symlink(filepath.Join(outside.Root, "wb", "link.sql"), filepath.Join(l.Root, "wb", "link.sql")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(outside.Root, "wb"), filepath.Join(l.Root, "linkedwb")); err != nil {
		t.Fatal(err)
	}

	scan := queryIDs(t, l, DefaultFindLimits)
	if got, want := sortedIDs(scan), []string{"a", "b", "c", "linked-file"}; !slices.Equal(got, want) {
		t.Fatalf("ids = %q, want %q", got, want)
	}

	if scan.Truncated || scan.Read != 5 || scan.Skipped != 1 {
		t.Fatalf("scan = %+v", scan)
	}

	// The tree's own listing gives the same IDs.
	var tree []string

	for _, wb := range l.MustWorkbooks() {
		qs, err := l.Queries(wb.Name)
		if err != nil {
			t.Fatal(err)
		}

		for _, q := range qs {
			if id, _ := QueryID(q.Path); id != "" {
				tree = append(tree, id)
			}
		}
	}

	slices.Sort(tree)

	if !slices.Equal(tree, sortedIDs(scan)) {
		t.Fatalf("tree shows %q, scan read %q", tree, sortedIDs(scan))
	}
}

// TestQueryIDsHeaderPastHead puts the header's end past the 64 KiB head:
// no ID. The control ends it just inside.
func TestQueryIDsHeaderPastHead(t *testing.T) {
	pad := func(n int) string {
		h := headerOpen + `id = "x"` + "\n#"
		h += strings.Repeat("p", n-len(h)-len("\n"+headerClose)) + "\n" + headerClose

		return h + "SELECT 1\n"
	}

	inside, past := pad(listHeadBytes), pad(listHeadBytes+1)
	if len(inside) < listHeadBytes || !strings.HasPrefix(inside[listHeadBytes-len(headerClose):], headerClose) {
		t.Fatal("control: header does not end at the head's end")
	}

	l := findLib(t, map[string]string{"wb/inside.sql": inside})
	if scan := queryIDs(t, l, DefaultFindLimits); !scan.IDs["x"] {
		t.Fatalf("control: header inside the head: %+v", scan)
	}

	l = findLib(t, map[string]string{"wb/past.sql": past})
	if scan := queryIDs(t, l, DefaultFindLimits); len(scan.IDs) != 0 || scan.Skipped != 1 {
		t.Fatalf("header past the head: %+v", scan)
	}
}

// TestQueryIDsEntryLimit sets MaxEntries to the entry count (complete)
// and one fewer (truncated, naming the limit).
func TestQueryIDsEntryLimit(t *testing.T) {
	// Entries: wb1, wb2 (root) + a, b (wb1) + c (wb2) = 5.
	l := findLib(t, map[string]string{"wb1/a.sql": header("a"), "wb1/b.sql": header("b"), "wb2/c.sql": header("c")})

	scan := queryIDs(t, l, FindLimits{MaxEntries: 5, MaxBytes: DefaultFindLimits.MaxBytes})
	if scan.Truncated || len(scan.IDs) != 3 {
		t.Fatalf("at the limit: %+v", scan)
	}

	scan = queryIDs(t, l, FindLimits{MaxEntries: 4, MaxBytes: DefaultFindLimits.MaxBytes})
	if !scan.Truncated || scan.Limit != "4 entries" {
		t.Fatalf("over the limit: %+v", scan)
	}
}

// TestQueryIDsByteLimit counts at most 64 KiB per file: a large sparse
// file costs the head only. MaxBytes exactly the heads read is complete;
// one byte fewer cuts the scan.
func TestQueryIDsByteLimit(t *testing.T) {
	small := header("a")
	l := findLib(t, map[string]string{"wb/a.sql": small})
	sparse(t, filepath.Join(l.Root, "wb", "big.sql"), 1<<30)

	need := int64(len(small)) + listHeadBytes

	scan := queryIDs(t, l, FindLimits{MaxEntries: 100, MaxBytes: need})
	if scan.Truncated || !scan.IDs["a"] || scan.Skipped != 1 {
		t.Fatalf("at the limit: %+v", scan)
	}

	scan = queryIDs(t, l, FindLimits{MaxEntries: 100, MaxBytes: need - 1})
	if !scan.Truncated || scan.Limit != "0 MiB" {
		t.Fatalf("over the limit: %+v", scan)
	}
}

func TestQueryIDsCancelled(t *testing.T) {
	l := findLib(t, map[string]string{"wb/a.sql": header("a")})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := l.QueryIDs(ctx, DefaultFindLimits); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestQueryIDsMissingRoot(t *testing.T) {
	l := &Library{Name: "t", Root: filepath.Join(t.TempDir(), "gone")}

	if _, err := l.QueryIDs(context.Background(), DefaultFindLimits); err == nil {
		t.Fatal("no error for a missing library")
	}
}
