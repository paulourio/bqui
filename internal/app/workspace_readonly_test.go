package app

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

// openLoggedWorkspace opens a workspace in tmp whose log goes to log.
func openLoggedWorkspace(t *testing.T, tmp string, log *bytes.Buffer) *Workspace {
	t.Helper()

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	w, err := OpenWorkspace(WorkspaceOptions{
		DB: db, QueriesDir: filepath.Join(tmp, "queries"), InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	return w
}

// TestWorkspaceOpenReadOnlyFile opens a plain .sql query (with no header) in a
// read-only folder: the file is never rewritten on disk, logs no warning, and
// gets a stable SQLite identity that persists across workspace reopens.
func TestWorkspaceOpenReadOnlyFile(t *testing.T) {
	tmp := t.TempDir()
	ro := filepath.Join(tmp, "ro")
	path := filepath.Join(ro, "q.sql")

	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}

	orig := []byte("SELECT 1\n")
	if err := os.WriteFile(path, orig, 0o444); err != nil {
		t.Fatal(err)
	}

	beforeInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if err = os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })

	var log bytes.Buffer

	w := openLoggedWorkspace(t, tmp, &log)
	if _, err = w.Open(path); err != nil {
		t.Fatal(err)
	}

	if log.Len() != 0 {
		t.Errorf("unexpected warning opening read-only plain .sql: %q", log.String())
	}

	id1 := w.FileID()
	if id1 == "" {
		t.Fatal("opened plain .sql file has empty FileID")
	}

	afterBytes, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(afterBytes, orig) {
		t.Fatalf("plain .sql bytes changed on open: got %q, err %v", afterBytes, err)
	}

	afterInfo, err := os.Stat(path)
	if err != nil || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Errorf("plain .sql mtime changed on open: %v -> %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}

	// Reopening in a new Workspace over the same DB restores the same stable ID.
	w2, err := OpenWorkspace(WorkspaceOptions{
		DB: w.DB(), QueriesDir: filepath.Join(tmp, "queries"), InitialSQL: "SELECT 1", Delay: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = w2.Open(path); err != nil {
		t.Fatal(err)
	}

	if id2 := w2.FileID(); id2 != id1 {
		t.Errorf("FileID across workspace reopen = %q, want %q", id2, id1)
	}
}

// TestWorkspaceOpenNoID: when recording the file's local identity fails, the
// query still gets an in-memory ID for this session, which keys its run history
// and the editor's reports, and the failure is logged.
func TestWorkspaceOpenNoID(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "q.sql")

	if err := os.WriteFile(path, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	saved := resolveIdentity
	resolveIdentity = func(*store.DB, string) (string, error) { return "", errors.New("db identity failed") }

	t.Cleanup(func() { resolveIdentity = saved })

	var log bytes.Buffer

	w := openLoggedWorkspace(t, tmp, &log)
	if _, err := w.Open(path); err != nil {
		t.Fatal(err)
	}

	if id := w.FileID(); id == "" {
		t.Error("a query whose ID could not be recorded has no session ID")
	}

	if !strings.Contains(log.String(), "db identity failed") {
		t.Errorf("the failure was not logged; log: %q", log.String())
	}
}

// TestWorkspaceAutosavesOnlyLibraryFiles: with a library, only its own
// writable queries save themselves. A file outside it, a query reached
// through a symbolic link and a read-only query are written only by
// Save, which follows the link and keeps the file's permissions. A
// library query that autosaves on Flush is the control.
func TestWorkspaceAutosavesOnlyLibraryFiles(t *testing.T) {
	dir := t.TempDir()
	w, _ := openLibraryWorkspace(t, dir)
	own := w.Tab().File
	wb := filepath.Dir(own)
	outside := t.TempDir()

	write := func(path, text string, perm os.FileMode) {
		t.Helper()

		if err := os.WriteFile(path, []byte(text), perm); err != nil {
			t.Fatal(err)
		}
	}

	read := func(path string) string {
		t.Helper()

		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	open := func(path string) {
		t.Helper()

		if _, err := w.Open(path); err != nil {
			t.Fatal(err)
		}
	}

	editAndFlush := func(text string) {
		t.Helper()

		w.Edited(text, 0, 0)

		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
	}

	// The control: the library's own query saves itself.
	editAndFlush("SELECT 'own'")

	if got := read(own); !strings.Contains(got, "SELECT 'own'") || !w.Autosaves() {
		t.Fatalf("library query: autosaves %v, file %q", w.Autosaves(), got)
	}

	t.Run("outside the library", func(t *testing.T) {
		ext := filepath.Join(outside, "report.sql")
		write(ext, "SELECT 1\n", 0o644)
		open(ext)
		editAndFlush("SELECT 'edited'")

		if got := read(ext); got != "SELECT 1\n" || w.Autosaves() {
			t.Errorf("autosaves %v, file %q: want it untouched", w.Autosaves(), got)
		}

		if d := w.DocTitle(); d.Title != "report — Edited" || !d.Edited {
			t.Errorf("DocTitle = %+v, want the edited marker", d)
		}

		if err := w.Save(); err != nil {
			t.Fatal(err)
		}

		info, _ := os.Stat(ext)
		if got := read(ext); !strings.Contains(got, "SELECT 'edited'") || info.Mode().Perm() != 0o644 {
			t.Errorf("after Save: mode %v, file %q", info.Mode().Perm(), got)
		}
	})

	t.Run("symbolic link", func(t *testing.T) {
		target := filepath.Join(outside, "target.sql")
		write(target, "SELECT 1\n", 0o644)

		link := filepath.Join(wb, "link.sql")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}

		open(link)
		editAndFlush("SELECT 'through the link'")

		if got := read(target); got != "SELECT 1\n" || w.Autosaves() {
			t.Errorf("autosaves %v, target %q: want it untouched", w.Autosaves(), got)
		}

		if err := w.Save(); err != nil {
			t.Fatal(err)
		}

		if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the link was replaced: %v, %v", info, err)
		}

		if got := read(target); !strings.Contains(got, "SELECT 'through the link'") {
			t.Errorf("target after Save = %q", got)
		}
	})

	t.Run("read-only query", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes any file")
		}

		ro := filepath.Join(wb, "fixed.sql")
		write(ro, "SELECT 1\n", 0o444)
		open(ro)
		editAndFlush("SELECT 'edited'")

		if got := read(ro); got != "SELECT 1\n" || w.Autosaves() {
			t.Errorf("autosaves %v, file %q: want it untouched", w.Autosaves(), got)
		}

		if err := w.Save(); !errors.Is(err, fs.ErrPermission) || read(ro) != "SELECT 1\n" {
			t.Errorf("Save = %v, file %q: want ErrPermission, untouched", err, read(ro))
		}
	})

	t.Run("switch and late edit", func(t *testing.T) {
		ext := filepath.Join(outside, "late.sql")
		write(ext, "SELECT 1\n", 0o644)
		open(ext)
		w.Edited("SELECT 'not saved'", 0, 0)

		key := w.DocKey()

		if _, err := w.Switch(own); err != nil {
			t.Fatal(err)
		}

		if got := read(ext); got != "SELECT 1\n" {
			t.Errorf("Switch wrote the file: %q", got)
		}

		late := "SELECT 'typed late'"
		if lost := w.EditedDoc(key, &late, 0, 0); lost != ext || read(ext) != "SELECT 1\n" {
			t.Errorf("late edit: lost %q, file %q; want %s untouched", lost, read(ext), ext)
		}
	})
}

// TestWorkspaceLocksReadOnlyFile: a file bqui may not write opens locked;
// edits unlock it (and a discard locks it again), a re-check follows the
// permission, a stale check is ignored, and a write or another document
// clears the lock. A writable library query is the control.
func TestWorkspaceLocksReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any file")
	}

	w, _ := openLibraryWorkspace(t, t.TempDir())
	own := w.Tab().File
	dir := t.TempDir()

	write := func(path string, perm os.FileMode) {
		t.Helper()

		if err := os.WriteFile(path, []byte("SELECT 1\n"), perm); err != nil {
			t.Fatal(err)
		}
	}

	open := func(path string) {
		t.Helper()

		if _, err := w.Open(path); err != nil {
			t.Fatal(err)
		}
	}

	chmod := func(path string, perm os.FileMode) {
		t.Helper()

		if err := os.Chmod(path, perm); err != nil {
			t.Fatal(err)
		}
	}

	ro := filepath.Join(dir, "report.sql")
	write(ro, 0o444)

	t.Run("control", func(t *testing.T) {
		open(own)

		if a := w.Access(); a != (Access{}) {
			t.Errorf("writable library query: %+v", a)
		}
	})

	t.Run("read-only file", func(t *testing.T) {
		open(ro)

		if a := w.Access(); a != (Access{ReadOnly: true, Locked: true}) {
			t.Errorf("Access = %+v, want read-only and locked", a)
		}
	})

	t.Run("read-only folder", func(t *testing.T) {
		locked := filepath.Join(dir, "locked")
		if err := os.Mkdir(locked, 0o755); err != nil {
			t.Fatal(err)
		}

		q := filepath.Join(locked, "q.sql")
		write(q, 0o644)
		chmod(locked, 0o555)
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

		open(q)

		if a := w.Access(); a != (Access{ReadOnly: true, Folder: true, Locked: true}) {
			t.Errorf("Access = %+v, want the folder named", a)
		}
	})

	t.Run("edit and discard", func(t *testing.T) {
		open(ro)
		w.Edited("SELECT 2", 0, 0)

		if a := w.Access(); a != (Access{ReadOnly: true}) {
			t.Errorf("after an edit: %+v, want read-only, unlocked", a)
		}

		w.RevertToFile()

		if a := w.Access(); a != (Access{ReadOnly: true, Locked: true}) || w.Unsaved() {
			t.Errorf("after RevertToFile: %+v, unsaved %v; want locked again", a, w.Unsaved())
		}
	})

	t.Run("permission flips", func(t *testing.T) {
		flip := filepath.Join(dir, "flip.sql")
		write(flip, 0o444)
		open(flip)

		doc := w.DocKey()

		chmod(flip, 0o644)

		if !w.RecordAccess(doc, flip, store.WriteDenied(flip)) || w.Access() != (Access{}) {
			t.Errorf("made writable: %+v, want unlocked", w.Access())
		}

		chmod(flip, 0o444)

		if !w.RecordAccess(doc, flip, store.WriteDenied(flip)) || w.Access() != (Access{ReadOnly: true, Locked: true}) {
			t.Errorf("made read-only: %+v, want locked", w.Access())
		}

		if w.RecordAccess(doc, flip, store.WriteDenied(flip)) {
			t.Error("the same answer twice reported a change")
		}

		// A stale check: another document key, or another file.
		chmod(flip, 0o644)

		if w.RecordAccess("untitled:0", flip, nil) || w.RecordAccess(doc, ro, nil) || !w.Access().Locked {
			t.Errorf("a stale check applied: %+v", w.Access())
		}
	})

	t.Run("failed save", func(t *testing.T) {
		open(ro)
		w.Edited("SELECT 2", 0, 0)

		if err := w.Save(); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("Save = %v, want ErrPermission", err)
		}

		if a := w.Access(); a != (Access{ReadOnly: true}) {
			t.Errorf("after a failed Save: %+v, want read-only, unlocked", a)
		}
	})

	t.Run("save as", func(t *testing.T) {
		open(ro)

		if err := w.SaveAs(filepath.Join(dir, "copy.sql"), "", ""); err != nil {
			t.Fatal(err)
		}

		if a := w.Access(); a != (Access{}) {
			t.Errorf("after Save As: %+v, want unlocked", a)
		}
	})

	t.Run("new and draft", func(t *testing.T) {
		open(ro)
		w.New()

		if a := w.Access(); a != (Access{}) {
			t.Errorf("after New: %+v", a)
		}

		open(ro)

		if err := w.OpenDraft(bq.JobRef{Project: "p", JobID: "j"}, "", "SELECT 3", time.Now()); err != nil {
			t.Fatal(err)
		}

		if a := w.Access(); a != (Access{}) {
			t.Errorf("draft: %+v", a)
		}
	})
}

// TestWorkspaceReadOnlyFolderSavesOnlyOnSave opens a folder whose
// directory is read-only as the library: its writable query cannot be
// replaced (a save renames a temporary file over it), so it does not
// autosave, and Flush neither writes nor fails.
func TestWorkspaceReadOnlyFolderSavesOnlyOnSave(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any folder")
	}

	ro := filepath.Join(t.TempDir(), "ro")
	q := filepath.Join(ro, "q.sql")

	if err := os.MkdirAll(ro, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(q, []byte("SELECT 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })

	lib, err := store.OpenFolder(ro)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(lib.Close)

	w, err := OpenWorkspace(WorkspaceOptions{Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if _, err = w.Open(filepath.Join(lib.Root, "q.sql")); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 2", 0, 0)

	if err := w.Flush(); err != nil || w.Autosaves() || !w.Unsaved() {
		t.Errorf("Flush = %v, autosaves %v, unsaved %v; want no autosave", err, w.Autosaves(), w.Unsaved())
	}

	if err := w.Save(); !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "folder") {
		t.Errorf("Save = %v, want the read-only folder named", err)
	}
}
