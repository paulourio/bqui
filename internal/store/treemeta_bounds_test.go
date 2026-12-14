package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/fsbound"
)

// tree.json is read only up to MaxTreeMetaBytes: a larger file is
// unreadable (and says it is too large), while a valid file of exactly
// MaxTreeMetaBytes, padded with white space, reads.
func TestTreeMetaReadBound(t *testing.T) {
	anchor := t.TempDir()
	path := TreeMetaPath(anchor)

	writeSparse(t, path, `{"v":1}`, MaxTreeMetaBytes+1)

	if _, exists, err := ReadTreeMeta(anchor); !exists || !errors.Is(err, ErrTreeMetaUnreadable) || !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("over the bound: exists=%v err=%v; want ErrTreeMetaUnreadable and ErrTooLarge", exists, err)
	}

	body := `{"v":1,"titles":{"a.sql":"Alpha"}}`
	if err := os.WriteFile(path, []byte(body+strings.Repeat(" ", MaxTreeMetaBytes-len(body))), 0o600); err != nil {
		t.Fatal(err)
	}

	if m, _, err := ReadTreeMeta(anchor); err != nil || m.TitleOf("a.sql") != "Alpha" {
		t.Fatalf("at the bound: titles %v, %v; want a.sql titled Alpha", m.Titles, err)
	}
}

// EncodeTreeMeta and WriteTreeMeta refuse metadata whose encoding is over
// MaxTreeMetaBytes and leave the file as it was; an encoding of exactly
// MaxTreeMetaBytes is written.
func TestTreeMetaWriteBound(t *testing.T) {
	sized := func(n int) TreeMeta {
		return TreeMeta{Dirs: map[string][]string{"d": {strings.Repeat("x", n)}}}
	}

	b, err := EncodeTreeMeta(sized(0))
	if err != nil {
		t.Fatal(err)
	}

	fit := MaxTreeMetaBytes - len(b)

	if b, err = EncodeTreeMeta(sized(fit)); err != nil || len(b) != MaxTreeMetaBytes {
		t.Fatalf("at the bound: %d bytes, %v; want %d bytes", len(b), err, MaxTreeMetaBytes)
	}

	if _, err = EncodeTreeMeta(sized(fit + 1)); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("over the bound: %v, want ErrTooLarge", err)
	}

	anchor := t.TempDir()
	if err = os.MkdirAll(filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir)), 0o700); err != nil {
		t.Fatal(err)
	}

	if err = WriteTreeMeta(anchor, sized(fit)); err != nil {
		t.Fatalf("WriteTreeMeta at the bound: %v", err)
	}

	if err = WriteTreeMeta(anchor, sized(fit+1)); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("WriteTreeMeta over the bound: %v, want ErrTooLarge", err)
	}

	if info, err := os.Stat(TreeMetaPath(anchor)); err != nil || info.Size() != MaxTreeMetaBytes {
		t.Errorf("after the refused write the file is %v, %v; want the earlier %d bytes", info, err, MaxTreeMetaBytes)
	}
}

// SetOrder keeps at most MaxOrderDirs folders' orders, evicting one to make
// room for a new folder; tree.json with more folders reads only
// MaxOrderDirs of them. Exactly MaxOrderDirs folders all stay.
func TestTreeMetaOrderDirsBound(t *testing.T) {
	var m TreeMeta
	for i := range MaxOrderDirs {
		m.SetOrder(fmt.Sprintf("d%05d", i), []string{"a.sql", "b.sql"})
	}

	if len(m.Dirs) != MaxOrderDirs {
		t.Fatalf("at the bound: %d folders, want %d", len(m.Dirs), MaxOrderDirs)
	}

	m.SetOrder("new", []string{"a.sql"})

	if len(m.Dirs) != MaxOrderDirs || m.OrderOf("new") == nil {
		t.Fatalf("over the bound: %d folders (new kept: %v), want %d with the new one", len(m.Dirs), m.OrderOf("new") != nil, MaxOrderDirs)
	}

	// The same bound on read.
	anchor := t.TempDir()
	if err := os.MkdirAll(filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir)), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, n := range []int{MaxOrderDirs, MaxOrderDirs + 1} {
		dirs := make(map[string][]string, n)
		for i := range n {
			dirs[fmt.Sprintf("d%05d", i)] = []string{"a.sql"}
		}

		writeTreeJSON(t, anchor, treeMetaDisk{V: treeMetaVersion, Dirs: dirs})

		got, _, err := ReadTreeMeta(anchor)
		if err != nil || len(got.Dirs) != MaxOrderDirs {
			t.Errorf("read %d folders: got %d, %v; want %d", n, len(got.Dirs), err, MaxOrderDirs)
		}
	}
}

// SetTitle keeps at most MaxCustomTitles titles, evicting one to make room
// for a new query; tree.json with more titles reads only MaxCustomTitles.
// Exactly MaxCustomTitles titles all stay.
func TestTreeMetaCustomTitlesBound(t *testing.T) {
	var m TreeMeta
	for i := range MaxCustomTitles {
		m.SetTitle(fmt.Sprintf("q%05d.sql", i), "Title", "")
	}

	if len(m.Titles) != MaxCustomTitles {
		t.Fatalf("at the bound: %d titles, want %d", len(m.Titles), MaxCustomTitles)
	}

	m.SetTitle("new.sql", "New", "")

	if len(m.Titles) != MaxCustomTitles || m.TitleOf("new.sql") != "New" {
		t.Fatalf("over the bound: %d titles (new: %q), want %d with the new one", len(m.Titles), m.TitleOf("new.sql"), MaxCustomTitles)
	}

	anchor := t.TempDir()
	if err := os.MkdirAll(filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir)), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, n := range []int{MaxCustomTitles, MaxCustomTitles + 1} {
		titles := make(map[string]string, n)
		for i := range n {
			titles[fmt.Sprintf("q%05d.sql", i)] = "Title"
		}

		writeTreeJSON(t, anchor, treeMetaDisk{V: treeMetaVersion, Titles: titles})

		got, _, err := ReadTreeMeta(anchor)
		if err != nil || len(got.Titles) != MaxCustomTitles {
			t.Errorf("read %d titles: got %d, %v; want %d", n, len(got.Titles), err, MaxCustomTitles)
		}
	}
}

// A title is cut to MaxQueryTitleBytes, on a whole character, when a query
// is named and when tree.json is read; a title of exactly
// MaxQueryTitleBytes stays whole.
func TestQueryTitleBytesBound(t *testing.T) {
	at := strings.Repeat("a/", MaxQueryTitleBytes/2) // custom: '/' cannot be in a file name
	over := at + "é"

	title, _, custom, err := sanitizeQueryStem(at, []string{".sql"})
	if err != nil || !custom || title != at {
		t.Fatalf("at the bound: title of %d bytes (custom %v, %v), want the %d bytes whole", len(title), custom, err, len(at))
	}

	title, _, _, err = sanitizeQueryStem(over, []string{".sql"})
	if err != nil || title != at {
		t.Fatalf("over the bound: title of %d bytes, %v; want the first %d bytes", len(title), err, MaxQueryTitleBytes)
	}

	// The same bound on read: tree.json is user data, often in git.
	anchor := t.TempDir()
	if err = os.MkdirAll(filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir)), 0o700); err != nil {
		t.Fatal(err)
	}

	long := strings.Repeat("é", MaxQueryTitleBytes) // 2 bytes each
	writeTreeJSON(t, anchor, treeMetaDisk{V: treeMetaVersion, Titles: map[string]string{"a.sql": at, "b.sql": long}})

	m, _, err := ReadTreeMeta(anchor)
	if err != nil {
		t.Fatal(err)
	}

	if got := m.TitleOf("a.sql"); got != at {
		t.Errorf("read title at the bound: %d bytes, want %d", len(got), len(at))
	}

	if got := m.TitleOf("b.sql"); len(got) != MaxQueryTitleBytes || !utf8.ValidString(got) {
		t.Errorf("read title over the bound: %d bytes (valid UTF-8 %v), want %d", len(got), utf8.ValidString(got), MaxQueryTitleBytes)
	}
}

// A file stem is at most maxSanitizedStemBytes: a longer valid name keeps
// its full text as the title and gets a cut stem, while a name of exactly
// maxSanitizedStemBytes is both title and stem.
func TestSanitizedStemBytesBound(t *testing.T) {
	at := strings.Repeat("a", maxSanitizedStemBytes)

	title, stem, custom, err := sanitizeQueryStem(at, []string{".sql"})
	if err != nil || custom || title != at || stem != at {
		t.Fatalf("at the bound: title %d bytes, stem %d bytes, custom %v, %v; want both %d, not custom", len(title), len(stem), custom, err, len(at))
	}

	over := at + "b"

	title, stem, custom, err = sanitizeQueryStem(over, []string{".sql"})
	if err != nil || !custom || title != over || stem != at {
		t.Fatalf("over the bound: title %d bytes, stem %d bytes, custom %v, %v; want title %d, stem %d, custom", len(title), len(stem), custom, err, len(over), len(at))
	}

	// Through the library: the file gets the cut stem, the tree the title.
	l, err := OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	q, err := l.CreateNamedQuery("", over, "SELECT 1\n")
	if err != nil {
		t.Fatal(err)
	}

	if filepath.Base(q.Path) != at+".sql" || q.DisplayTitle() != over {
		t.Errorf("CreateNamedQuery = %d-byte file name titled %d bytes; want %d and %d", len(filepath.Base(q.Path)), len(q.DisplayTitle()), len(at)+4, len(over))
	}
}

func writeTreeJSON(t *testing.T, anchor string, disk treeMetaDisk) {
	t.Helper()

	b, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(TreeMetaPath(anchor), b, 0o600); err != nil {
		t.Fatal(err)
	}
}
