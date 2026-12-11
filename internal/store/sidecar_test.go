package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeSidecarT(t *testing.T, queryPath string, s Sidecar) {
	t.Helper()

	if err := WriteSidecar(queryPath, s); err != nil {
		t.Fatal(err)
	}
}

func TestSidecarPath(t *testing.T) {
	want := filepath.Join("wb", ".bqlang", "bqui", "queries", "top words.json")
	if got := SidecarPath(filepath.Join("wb", "top words.sql")); got != want {
		t.Errorf("SidecarPath = %q, want %q", got, want)
	}
}

func TestSidecarRoundTrip(t *testing.T) {
	q := filepath.Join(t.TempDir(), "q.sql")

	if s, exists, err := ReadSidecar(q); err != nil || exists || !s.IsEmpty() {
		t.Fatalf("missing sidecar = %+v, %v, %v; want empty, false, nil", s, exists, err)
	}

	in := Sidecar{Styles: json.RawMessage(`{"v":1,"columns":[{"name":"total","title":"Total"}]}`), Chart: json.RawMessage(`{"v":1,"type":"bar"}`)}
	writeSidecarT(t, q, in)

	b, err := os.ReadFile(SidecarPath(q))
	if err != nil {
		t.Fatal(err)
	}

	text := string(b)
	// Indented, keys in a fixed order: diffs line by line.
	if !strings.HasPrefix(text, "{\n  \"v\": 1,\n  \"styles\": {") || strings.Index(text, `"styles"`) > strings.Index(text, `"chart"`) {
		t.Errorf("file =\n%s", text)
	}

	out, exists, err := ReadSidecar(q)
	if err != nil || !exists {
		t.Fatal(err)
	}

	if string(out.Styles) != string(in.Styles) || string(out.Chart) != string(in.Chart) {
		t.Errorf("read %s / %s", out.Styles, out.Chart)
	}

	// Writing what was read gives the same bytes.
	writeSidecarT(t, q, out)

	if again, _ := os.ReadFile(SidecarPath(q)); string(again) != text {
		t.Errorf("rewrite changed the file:\n%s", again)
	}
}

func TestSidecarKeepsUnknownSections(t *testing.T) {
	q := filepath.Join(t.TempDir(), "q.sql")
	if err := os.MkdirAll(filepath.Dir(SidecarPath(q)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(SidecarPath(q), []byte(`{"v":2,"styles":{"v":1},"zeta":[1, 2],"alpha":{"x":true},"chart":null}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s, _, err := ReadSidecar(q)
	if err != nil {
		t.Fatal(err)
	}

	if s.Chart != nil {
		t.Errorf("null chart read as %s", s.Chart)
	}

	s.Styles = nil
	writeSidecarT(t, q, s)

	b, _ := os.ReadFile(SidecarPath(q))
	text := string(b)

	if !strings.Contains(text, `"alpha"`) || !strings.Contains(text, `"zeta"`) || strings.Contains(text, `"styles"`) ||
		strings.Index(text, `"alpha"`) > strings.Index(text, `"zeta"`) {
		t.Errorf("file =\n%s", text)
	}
}

func TestSidecarEmptyRemovesFile(t *testing.T) {
	q := filepath.Join(t.TempDir(), "q.sql")
	writeSidecarT(t, q, Sidecar{Chart: json.RawMessage(`{}`)})
	writeSidecarT(t, q, Sidecar{})

	if pathExists(SidecarPath(q)) {
		t.Error("an empty sidecar left its file")
	}

	writeSidecarT(t, q, Sidecar{}) // none to remove
}

func TestSidecarUnreadable(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		name string
		make func(path string) error
	}{
		{"not json", func(p string) error { return os.WriteFile(p, []byte(`{"v":1,`), 0o600) }},
		{"not an object", func(p string) error { return os.WriteFile(p, []byte(`[1]`), 0o600) }},
		{"null", func(p string) error { return os.WriteFile(p, []byte(`null`), 0o600) }},
		{"over the limit", func(p string) error {
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				return err
			}

			return os.Truncate(p, MaxSidecarBytes+1) // sparse
		}},
	} {
		q := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".sql")
		if err := os.MkdirAll(filepath.Dir(SidecarPath(q)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := tc.make(SidecarPath(q)); err != nil {
			t.Fatal(err)
		}

		if _, _, err := ReadSidecar(q); !errors.Is(err, ErrSidecarUnreadable) {
			t.Errorf("%s: err = %v, want ErrSidecarUnreadable", tc.name, err)
		}
	}

	// The control: just under the limit reads.
	q := filepath.Join(dir, "under.sql")
	pad := strings.Repeat(" ", MaxSidecarBytes-len(`{"v":1}`))

	if err := os.WriteFile(SidecarPath(q), []byte(`{"v":1}`+pad), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := ReadSidecar(q); err != nil {
		t.Errorf("a sidecar at the limit: %v", err)
	}
}

func TestSidecarWriteBounds(t *testing.T) {
	q := filepath.Join(t.TempDir(), "q.sql")

	if err := WriteSidecar(q, Sidecar{Chart: json.RawMessage(`{`)}); err == nil {
		t.Error("an invalid section was written")
	}

	big := json.RawMessage(`"` + strings.Repeat("x", MaxSidecarBytes) + `"`)
	if err := WriteSidecar(q, Sidecar{Chart: big}); err == nil {
		t.Error("a sidecar over the limit was written")
	}

	if pathExists(SidecarPath(q)) {
		t.Error("a refused write left a file")
	}

	// A write never makes the query's folder (moved to the Trash).
	gone := filepath.Join(t.TempDir(), "gone", "q.sql")
	if err := WriteSidecar(gone, Sidecar{Chart: json.RawMessage(`{}`)}); err == nil || pathExists(filepath.Dir(gone)) {
		t.Errorf("write into a missing folder: %v", err)
	}
}

func TestLibraryMovesSidecars(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

	w1, _ := l.CreateWorkbook("one", now)
	w2, _ := l.CreateWorkbook("two", now)

	q, err := l.CreateNamedQuery(w1.Name, "q", "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}

	sc := Sidecar{Styles: json.RawMessage(`{"v":1,"columns":[]}`)}
	writeSidecarT(t, q.Path, sc)

	// Rename, then move to another workbook: the sidecar follows.
	renamed, err := l.MoveQuery(q, w1.Name, "renamed")
	if err != nil {
		t.Fatal(err)
	}

	moved, err := l.MoveQuery(renamed, w2.Name, "renamed")
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{q.Path, renamed.Path} {
		if pathExists(SidecarPath(p)) {
			t.Errorf("sidecar left at %s", SidecarPath(p))
		}
	}

	if got, _, err := ReadSidecar(moved.Path); err != nil || string(got.Styles) != string(sc.Styles) {
		t.Errorf("moved sidecar = %s, %v", got.Styles, err)
	}

	// A query without a sidecar moves as before.
	plain, _ := l.CreateNamedQuery(w1.Name, "plain", "SELECT 2")
	if _, err := l.MoveQuery(plain, w2.Name, "plain"); err != nil {
		t.Errorf("move without a sidecar: %v", err)
	}

	// A sidecar left behind at the target name blocks the move instead
	// of being adopted (both new .bqlang/bqui/queries/ and legacy .bqui.json).
	other, _ := l.CreateNamedQuery(w1.Name, "other", "SELECT 3")
	orphanSidecar := SidecarPath(filepath.Join(w2.Path, "orphan.sql"))
	if err := os.MkdirAll(filepath.Dir(orphanSidecar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanSidecar, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := l.MoveQuery(other, w2.Name, "orphan"); !errors.Is(err, ErrExists) {
		t.Errorf("move onto an orphan sidecar: %v, want ErrExists", err)
	}

	if !pathExists(other.Path) {
		t.Error("a refused move moved the query")
	}

	if err := os.WriteFile(LegacySidecarPath(filepath.Join(w2.Path, "legacy-orphan.sql")), []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := l.MoveQuery(other, w2.Name, "legacy-orphan"); !errors.Is(err, ErrExists) {
		t.Errorf("move onto a legacy orphan sidecar: %v, want ErrExists", err)
	}
}

func TestLibraryDuplicateCopiesSidecar(t *testing.T) {
	l, err := OpenLibrary(t.TempDir(), DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	w, _ := l.CreateWorkbook("wb", time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))

	q, err := l.CreateNamedQuery(w.Name, "q", "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}

	sc := Sidecar{Chart: json.RawMessage(`{"v":1,"type":"line"}`)}
	writeSidecarT(t, q.Path, sc)

	// "q copy" is taken by a sidecar left behind: the copy skips it.
	orphanCopy := SidecarPath(filepath.Join(w.Path, "q copy.sql"))
	if err = os.MkdirAll(filepath.Dir(orphanCopy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(orphanCopy, []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	dup, err := l.DuplicateQuery(q)
	if err != nil || dup.Name != "q copy-2" {
		t.Fatalf("duplicate = %+v, %v", dup, err)
	}

	if got, _, err := ReadSidecar(dup.Path); err != nil || string(got.Chart) != string(sc.Chart) {
		t.Errorf("copied sidecar = %s, %v", got.Chart, err)
	}

	if got, _, _ := ReadSidecar(q.Path); string(got.Chart) != string(sc.Chart) {
		t.Error("the original sidecar changed")
	}

	// Without a sidecar the copy has none; a new query skips orphan
	// sidecar names too.
	plain, _ := l.CreateNamedQuery(w.Name, "plain", "")
	if d, err := l.DuplicateQuery(plain); err != nil || pathExists(SidecarPath(d.Path)) {
		t.Errorf("duplicate without a sidecar: %+v, %v", d, err)
	}

	if err := os.WriteFile(LegacySidecarPath(filepath.Join(w.Path, "Untitled-1.sql")), []byte(`{"v":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if nq, err := l.CreateQuery(w.Name, ""); err != nil || nq.Name != "Untitled-2" {
		t.Errorf("new query = %+v, %v; want Untitled-2", nq, err)
	}

	if files := TrashQueryFiles(q.Path); !slices.Equal(files, []string{q.Path, SidecarPath(q.Path)}) {
		t.Errorf("trash files = %v", files)
	}

	if files := TrashQueryFiles(plain.Path); !slices.Equal(files, []string{plain.Path}) {
		t.Errorf("trash files without a sidecar = %v", files)
	}
}

func TestMoveDirCleansNestedOrphanedSidecarsAndLongLegacyProbe(t *testing.T) {
	libDir := t.TempDir()
	l, err := OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	// Create reports/sub/stale.sql with a sidecar, then delete reports on disk only.
	if _, cerr := l.CreateDir("dst/reports/sub"); cerr != nil {
		t.Fatal(cerr)
	}
	stale, err := l.CreateNamedQuery("dst/reports/sub", "stale", "SELECT 1;\n")
	if err != nil {
		t.Fatal(err)
	}
	writeSidecarT(t, stale.Path, Sidecar{Chart: json.RawMessage(`{"type":"pie"}`)})
	if rerr := os.RemoveAll(filepath.Join(libDir, "dst", "reports")); rerr != nil {
		t.Fatal(rerr)
	}

	// Leave an extra empty subdir and hidden file inside orphaned sidecar dst to exercise mergeSidecarDir.
	orphanSidecarDir := filepath.Join(libDir, BquiMetaSubdir, QueriesMetaSubdir, "dst", "reports")
	if merr := os.MkdirAll(filepath.Join(orphanSidecarDir, "empty"), 0o755); merr != nil {
		t.Fatal(merr)
	}
	if werr := os.WriteFile(filepath.Join(orphanSidecarDir, ".keep"), []byte("x"), 0o600); werr != nil {
		t.Fatal(werr)
	}

	// Create src/reports/sub/active.sql with a sidecar and MoveDir src/reports -> dst.
	if _, cerr := l.CreateDir("src/reports/sub"); cerr != nil {
		t.Fatal(cerr)
	}
	active, err := l.CreateNamedQuery("src/reports/sub", "active", "SELECT 2;\n")
	if err != nil {
		t.Fatal(err)
	}
	writeSidecarT(t, active.Path, Sidecar{Styles: json.RawMessage(`{"v":2}`)})

	wb, err := l.MoveDir("src/reports", "dst")
	if err != nil {
		t.Fatalf("MoveDir: %v", err)
	}

	movedActive := filepath.Join(wb.Path, "sub", "active.sql")
	if sc, ok, rerr := ReadSidecar(movedActive); rerr != nil || !ok || string(sc.Styles) != `{"v":2}` {
		t.Fatalf("moved active sidecar: ok=%v err=%v styles=%s", ok, rerr, sc.Styles)
	}

	// Stale orphaned sidecar must be removed so it cannot attach to a new stale.sql.
	movedStale := filepath.Join(wb.Path, "sub", "stale.sql")
	if sc, ok, rerr := ReadSidecar(movedStale); rerr != nil || ok {
		t.Fatalf("orphaned stale sidecar survived MoveDir: ok=%v err=%v sc=%+v", ok, rerr, sc)
	}

	// ReadSidecar on a 250-byte stem whose LegacySidecarPath exceeds 255 bytes must not fail with ENAMETOOLONG.
	longPath := filepath.Join(wb.Path, strings.Repeat("b", 250)+".sql")
	if err := os.WriteFile(longPath, []byte("SELECT 1;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, exists, rerr := ReadSidecar(longPath); rerr != nil || exists {
		t.Fatalf("ReadSidecar(250-byte stem) = exists:%v err:%v, want false, nil", exists, rerr)
	}
}
