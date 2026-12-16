package app

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

func TestWorkspaceAutosaveConflictAndRecovery(t *testing.T) {
	dir := t.TempDir()
	w, db := openLibraryWorkspace(t, dir)
	path := w.Tab().File
	sibling, err := w.Sibling("second", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sibling.Stop)
	if _, err = sibling.Open(path); err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 2", 0, 0)
	sibling.Edited("SELECT 3", 0, 0)
	if err = sibling.Flush(); err != nil {
		t.Fatal(err)
	}

	var conflict *FileChangedError
	if err = w.Flush(); !errors.As(err, &conflict) || !w.ChangedOnDisk() {
		t.Fatalf("expected conflict, got %v", err)
	}

	// Immediately in the same session, autosaving pauses and DocTitle marks Edited.
	if w.Autosaves() {
		t.Fatal("Autosaves remained true after in-session conflict")
	}
	if title := w.DocTitle().Title; !strings.HasSuffix(title, editedMarker) {
		t.Fatalf("DocTitle = %q, missing %q", title, editedMarker)
	}
	if err = w.Flush(); err != nil {
		t.Fatalf("follow-up Flush after conflict returned error: %v", err)
	}

	// Both versions must survive another launch and a timer flush.
	for range 2 {
		w.Stop()
		sibling.Stop()
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		w, db = openLibraryWorkspace(t, dir)
		if w.Tab().SQL != "SELECT 2" || !w.ChangedOnDisk() || !w.Unsaved() || w.Autosaves() {
			t.Fatalf("lost pending conflict: %q", w.Tab().SQL)
		}
		if err = w.Flush(); err != nil {
			t.Fatal(err)
		}
		if _, body, e := store.ReadQuery(path); e != nil || body != "SELECT 3\n" {
			t.Fatalf("overwrote disk: %q (%v)", body, e)
		}
	}
	if err = w.SaveAnyway(); err != nil || w.Unsaved() || !w.Autosaves() {
		t.Fatalf("save after confirmation: %v", err)
	}
}

func TestWorkspaceInSessionConflictAllowsSwitch(t *testing.T) {
	dir := t.TempDir()
	w, _ := openLibraryWorkspace(t, dir)
	q1 := w.Tab().File

	q2, err := w.Library().CreateQuery(filepath.Base(filepath.Dir(q1)), "SELECT 'second'")
	if err != nil {
		t.Fatal(err)
	}

	w.Edited("SELECT 'mine'", 0, 0)
	if err = os.WriteFile(q1, []byte("SELECT 'external'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var conflict *FileChangedError
	if err = w.Flush(); !errors.As(err, &conflict) || !w.ChangedOnDisk() {
		t.Fatalf("expected initial Flush to detect conflict, got err=%v changed=%v", err, w.ChangedOnDisk())
	}
	if w.Autosaves() {
		t.Fatal("Autosaves = true while ChangedOnDisk = true")
	}
	if title := w.DocTitle().Title; !strings.HasSuffix(title, editedMarker) {
		t.Fatalf("DocTitle = %q, missing %q", title, editedMarker)
	}
	if _, err = w.Switch(q2.Path); err != nil {
		t.Fatalf("Switch(%q) failed on conflicted query: %v", filepath.Base(q2.Path), err)
	}
	if _, body, rerr := store.ReadQuery(q1); rerr != nil || body != "SELECT 'external'\n" {
		t.Fatalf("Switch overwrote external disk file: %q (%v)", body, rerr)
	}
}

func TestWorkspaceOversizedBufferRecoveryAndSwitch(t *testing.T) {
	dir := t.TempDir()
	w, db := openLibraryWorkspace(t, dir)
	q1 := w.Tab().File
	q2, err := w.Library().CreateQuery(filepath.Base(filepath.Dir(q1)), "SELECT 'other'")
	if err != nil {
		t.Fatal(err)
	}

	// Exactly 16 MiB without trailing newline: SQLite accepts len <= MaxQueryBytes,
	// while writeQuery appends '\n' (16 MiB + 1 byte) and rejects with ErrTooLarge.
	atCap := "SELECT '" + strings.Repeat("x", store.MaxQueryBytes-len("SELECT ''")) + "'"
	if len(atCap) != store.MaxQueryBytes {
		t.Fatalf("len(atCap) = %d, want %d", len(atCap), store.MaxQueryBytes)
	}
	w.Edited(atCap, 0, 0)

	if err = w.Flush(); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("expected Flush to fail with ErrTooLarge, got %v", err)
	}
	if w.Autosaves() {
		t.Fatal("Autosaves remained true after writeQuery failed with ErrTooLarge")
	}
	if title := w.DocTitle().Title; !strings.HasSuffix(title, editedMarker) {
		t.Fatalf("DocTitle = %q, missing %q", title, editedMarker)
	}

	// Recovery copy in SQLite must survive two full restarts without overwriting q1 on disk.
	for range 2 {
		w.Stop()
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		w, db = openLibraryWorkspace(t, dir)
		if w.Tab().File != q1 || w.Tab().SQL != atCap || !w.Unsaved() || w.Autosaves() {
			t.Fatalf("lost oversized recovery copy across restart: file=%q len=%d unsaved=%v autosaves=%v",
				w.Tab().File, len(w.Tab().SQL), w.Unsaved(), w.Autosaves())
		}
		if err = w.Flush(); err != nil {
			t.Fatalf("follow-up Flush failed after restart: %v", err)
		}
		if _, body, rerr := store.ReadQuery(q1); rerr != nil || body != "SELECT 1\n" {
			t.Fatalf("disk file overwritten: %q (%v)", body, rerr)
		}
	}

	// Also verify in-session ErrTooLarge allows Switch and editing down resumes autosave.
	if _, err = w.Open(q1); err != nil {
		t.Fatal(err)
	}
	w.Edited(atCap, 0, 0)
	if err = w.Flush(); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
	shorter := atCap[:len(atCap)-2] + "'"
	w.Edited(shorter, 0, 0)
	if !w.Autosaves() {
		t.Fatal("shrinking buffer below cap did not re-enable Autosaves")
	}
	if err = w.Flush(); err != nil {
		t.Fatalf("Flush after shrinking buffer failed: %v", err)
	}

	w.Edited(atCap, 0, 0)
	if err = w.Flush(); !errors.Is(err, fsbound.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge again, got %v", err)
	}
	if _, err = w.Switch(q2.Path); err != nil {
		t.Fatalf("Switch blocked by failed autosave: %v", err)
	}
}

func TestWorkspaceOnWriteCallbackCanReenterSaveAndAutosave(t *testing.T) {
	dir := t.TempDir()
	w, _ := openLibraryWorkspace(t, dir)

	reentered := make(chan error, 2)
	w.SetOnWrite(func() {
		reentered <- w.AutosaveNow()
	})

	w.Edited("SELECT 'trigger write'", 0, 0)
	finished := make(chan error, 1)
	go func() {
		finished <- w.Flush()
	}()

	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("Flush failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Flush deadlocked inside SetOnWrite callback")
	}

	if rerr := <-reentered; rerr != nil {
		t.Fatalf("re-entrant AutosaveNow returned %v", rerr)
	}

	copyPath := filepath.Join(filepath.Dir(w.Tab().File), "copy-reentrant.sql")
	saveAsDone := make(chan error, 1)
	go func() {
		saveAsDone <- w.SaveAs(copyPath, "", "")
	}()

	select {
	case err := <-saveAsDone:
		if err != nil {
			t.Fatalf("SaveAs failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("SaveAs deadlocked inside SetOnWrite callback")
	}
}

func TestWorkspaceUnreadableDirtyFileWithoutLibraryPreservesLink(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "state.db")
	qPath := filepath.Join(tmp, "outside.sql")
	if err := os.WriteFile(qPath, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Open(qPath); err != nil {
		t.Fatal(err)
	}
	w.Edited("SELECT 'unsaved recovery'", 0, 0)
	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}
	w.Stop()
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	// Corrupt TOML header so readQuery fails even when running as root.
	if err = os.WriteFile(qPath, []byte("/* bqui\ntitle =\n*/\nSELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	w2, err := OpenWorkspace(WorkspaceOptions{DB: db2, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer w2.Stop()

	if w2.RestoreErr() == nil || w2.Tab().SQL != "SELECT 'unsaved recovery'" {
		t.Fatalf("unexpected restore state: err=%v sql=%q", w2.RestoreErr(), w2.Tab().SQL)
	}

	w2.Edited("SELECT 'unsaved recovery v2'", 0, 0)
	if err = w2.Flush(); err != nil {
		t.Fatal(err)
	}

	saved, ok, err := db2.Tab(t.Context(), DefaultTabID)
	if err != nil || !ok {
		t.Fatalf("db2.Tab: ok=%v err=%v", ok, err)
	}
	if saved.File != qPath {
		t.Fatalf("Flush erased safeRow.File link from SQLite: got File=%q, want %q", saved.File, qPath)
	}
}

func TestWorkspaceControlByteDocumentFitsBridgeOutbox(t *testing.T) {
	dir := t.TempDir()
	w, _ := openLibraryWorkspace(t, dir)
	smallPath := w.Tab().File

	bigSQL := "/* " + strings.Repeat("\x01", 11<<20) + " */\nSELECT 2;\n"
	if len(bigSQL) > store.MaxQueryBytes {
		t.Fatalf("bigSQL len %d > MaxQueryBytes", len(bigSQL))
	}
	bigPath := filepath.Join(filepath.Dir(smallPath), "big.sql")
	if err := os.WriteFile(bigPath, []byte(bigSQL), 0o600); err != nil {
		t.Fatal(err)
	}

	b, err := editor.New(editor.Options{
		Schedule: func(func()) bool { return true },
		Eval:     func(string) {},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	body, err := w.Switch(bigPath)
	if err != nil {
		t.Fatalf("Switch(bigPath) failed: %v", err)
	}
	if err = b.SendAppYield("setText", map[string]any{
		"text": body, "doc": w.DocKey(), "path": w.DocPath(),
	}); err != nil {
		t.Fatalf("SendAppYield rejected valid <=16 MiB query document: %v", err)
	}
}

func TestWorkspaceStopPreventsClosedDBTimerRace(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bqui.db")

	// 1. OpenWorkspace itself leaves no background timer ticking after return.
	db0, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	lib, err := store.OpenLibrary(filepath.Join(dir, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}
	w0, err := OpenWorkspace(WorkspaceOptions{
		DB: db0, Library: lib, Logger: logger, Delay: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = db0.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if _, saveErr := w0.Saves(); saveErr != nil || strings.Contains(logBuf.String(), "database is closed") {
		t.Fatalf("OpenWorkspace started stray background timer: saveErr=%v log=%s",
			saveErr, strings.TrimSpace(logBuf.String()))
	}

	// 2. Stop cancels an active edit timer without deleting the persisted tab row.
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	w, err := OpenWorkspace(WorkspaceOptions{
		DB: db, Library: lib, Logger: logger, Delay: 25 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.Edited("SELECT 'before stop'", 0, 0)
	w.Stop()
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)

	_, saveErr := w.Saves()
	if saveErr != nil || strings.Contains(logBuf.String(), "database is closed") {
		t.Fatalf("background Workspace timer fired after Stop()+db.Close(): saveErr=%v log=%s",
			saveErr, strings.TrimSpace(logBuf.String()))
	}

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	if _, ok, terr := db2.Tab(t.Context(), DefaultTabID); terr != nil || !ok {
		t.Fatalf("Stop deleted persisted tab row: ok=%v err=%v", ok, terr)
	}
}

func TestWorkspaceWriteAndMetadataFailuresLatchManualSave(t *testing.T) {
	dir := t.TempDir()
	w, _ := openLibraryWorkspace(t, dir)
	q1 := w.Tab().File
	wb := filepath.Base(filepath.Dir(q1))
	q2, err := w.Library().CreateQuery(wb, "SELECT 'second'")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Corrupt query TOML header on disk fails saveMetadata -> latches writeFailed,
	// marks Edited, and lets Switch leave the query cleanly.
	w.Edited("SELECT 'edit over corrupt header'", 0, 0)
	if werr := os.WriteFile(q1, []byte("/* bqui\ntitle =\n*/\nSELECT 1\n"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if ferr := w.Flush(); ferr == nil {
		t.Fatal("expected Flush to fail on corrupt TOML header")
	}
	if w.Autosaves() {
		t.Fatal("Autosaves remained true after corrupt-header saveMetadata failure")
	}
	if title := w.DocTitle().Title; !strings.HasSuffix(title, editedMarker) {
		t.Fatalf("DocTitle = %q, missing %q", title, editedMarker)
	}
	if _, serr := w.Switch(q2.Path); serr != nil {
		t.Fatalf("Switch failed after corrupt-header failure: %v", serr)
	}

	// 2. Oversized external file (> MaxQueryBytes) fails saveMetadata -> latches writeFailed.
	if werr := os.WriteFile(q1, []byte("SELECT 1\n"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, oerr := w.Open(q1); oerr != nil {
		t.Fatal(oerr)
	}
	w.Edited("SELECT 'edit over huge file'", 0, 0)
	if terr := os.Truncate(q1, store.MaxQueryBytes+1); terr != nil {
		t.Fatal(terr)
	}
	if ferr := w.Flush(); !errors.Is(ferr, fsbound.ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge from saveMetadata, got %v", ferr)
	}
	if w.Autosaves() {
		t.Fatal("Autosaves remained true after ErrTooLarge saveMetadata failure")
	}
	if _, serr := w.Switch(q2.Path); serr != nil {
		t.Fatalf("Switch failed after oversized saveMetadata failure: %v", serr)
	}

	// 3. Write-time failure (missing file inside a read-only 0500 parent directory:
	// ReadOnly/savesItself returns true and saveMetadata succeeds on ErrNotExist,
	// then w.write fails with ErrPermission in atomicWrite) latches writeFailed.
	if os.Geteuid() != 0 {
		q3, cerr := w.Library().CreateQuery("sub-ro", "SELECT 'sub'")
		if cerr != nil {
			t.Fatal(cerr)
		}
		if _, oerr := w.Open(q3.Path); oerr != nil {
			t.Fatal(oerr)
		}
		w.Edited("SELECT 'edit before file removed and dir locked'", 0, 0)
		subDir := filepath.Dir(q3.Path)
		if rerr := os.Remove(q3.Path); rerr != nil {
			t.Fatal(rerr)
		}
		if perr := os.Chmod(subDir, 0o500); perr != nil {
			t.Fatal(perr)
		}
		t.Cleanup(func() { _ = os.Chmod(subDir, 0o750) })
		if ferr := w.Flush(); ferr == nil {
			t.Fatal("expected w.write failure when creating file inside 0500 directory")
		}
		if w.Autosaves() {
			t.Fatal("Autosaves remained true after w.write failure")
		}
		if _, serr := w.Switch(q2.Path); serr != nil {
			t.Fatalf("Switch failed after w.write failure: %v", serr)
		}
	}

	// 4. Permission failure (chmod 0200: writable so savesItself is true, unreadable so saveMetadata hits ErrPermission).
	if os.Geteuid() != 0 {
		q4, cerr := w.Library().CreateQuery(wb, "SELECT 'perm'")
		if cerr != nil {
			t.Fatal(cerr)
		}
		if _, oerr := w.Open(q4.Path); oerr != nil {
			t.Fatal(oerr)
		}
		w.Edited("SELECT 'edit before chmod 0200'", 0, 0)
		if perr := os.Chmod(q4.Path, 0o200); perr != nil {
			t.Fatal(perr)
		}
		t.Cleanup(func() { _ = os.Chmod(q4.Path, 0o600) })
		if ferr := w.Flush(); ferr == nil {
			t.Fatal("expected permission failure on unreadable 0200 file")
		}
		if w.Autosaves() {
			t.Fatal("Autosaves remained true after ErrPermission saveMetadata failure")
		}
		if _, serr := w.Switch(q2.Path); serr != nil {
			t.Fatalf("Switch failed after ErrPermission saveMetadata failure: %v", serr)
		}
	}

	// 5. Control for Darwin close semantics: replacing file with a directory ("is not a regular file")
	// keeps Autosaves() == true so close keeps the window open rather than auto-discarding.
	q5, err := w.Library().CreateQuery(wb, "SELECT 'dir-control'")
	if err != nil {
		t.Fatal(err)
	}
	if _, oerr := w.Open(q5.Path); oerr != nil {
		t.Fatal(oerr)
	}
	w.Edited("SELECT 'edited before mkdir'", 0, 0)
	if rerr := os.Remove(q5.Path); rerr != nil {
		t.Fatal(rerr)
	}
	if merr := os.Mkdir(q5.Path, 0o700); merr != nil {
		t.Fatal(merr)
	}
	if ferr := w.AutosaveNow(); ferr == nil {
		t.Fatal("expected AutosaveNow to fail when path is a directory")
	}
	if !w.Autosaves() {
		t.Fatal("directory-over-file error must keep Autosaves() == true for Darwin close guard")
	}
}

func TestWorkspaceConcurrentAutosavesNeverSelfConflict(t *testing.T) {
	dir := t.TempDir()
	w, _ := openLibraryWorkspace(t, dir)

	const (
		workers = 6
		rounds  = 40
	)
	var wg sync.WaitGroup
	errCh := make(chan error, workers*rounds)

	for g := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for r := range rounds {
				w.Edited(fmt.Sprintf("SELECT %d, %d", id, r), 0, 0)
				if err := w.AutosaveNow(); err != nil {
					errCh <- err
					return
				}
			}
		}(g)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent AutosaveNow produced false self-conflict or error: %v", err)
	}
	if w.ChangedOnDisk() {
		t.Fatal("concurrent AutosaveNow falsely set ChangedOnDisk")
	}
}

func TestWorkspaceLateEditChecksBase(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	path, key := w.Tab().File, w.DocKey()
	w.New()
	const external = "SELECT 5\n"
	if err := os.WriteFile(path, []byte(external), 0o600); err != nil {
		t.Fatal(err)
	}
	late := "SELECT 6"
	if got := w.EditedDoc(key, &late, 0, 0); got != path {
		t.Fatalf("missing warning for %q", path)
	}
	if _, body, err := store.ReadQuery(path); err != nil || body != external {
		t.Fatalf("disk text %q, err %v", body, err)
	}
}

func TestWorkspaceRestoresUnlinkedFolderText(t *testing.T) {
	lib, err := store.OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	opts := WorkspaceOptions{DB: db, Library: lib, TabID: "folder", Delay: time.Hour}
	w, err := OpenWorkspace(opts)
	if err != nil {
		t.Fatal(err)
	}
	w.Edited("SELECT 42", 0, 0)
	if err = w.Flush(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w, err = OpenWorkspace(opts)
		if err != nil {
			t.Fatal(err)
		}
		if w.Tab().File != "" || w.Tab().SQL != "SELECT 42" || !w.Dirty() {
			t.Fatalf("lost scratch buffer: %+v", w.Tab())
		}
		if err = os.WriteFile(filepath.Join(lib.Root, "added.sql"), []byte("SELECT 2"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkspaceSaveAsSnapshotIdentity(t *testing.T) {
	w, _ := openLibraryWorkspace(t, t.TempDir())
	original := w.FileID()
	path := filepath.Join(filepath.Dir(w.Tab().File), "copy.sql")
	if err := w.SaveAs(path, "", ""); err != nil {
		t.Fatal(err)
	}
	destination := w.FileID()
	if destination == original || destination == "" || w.Sidecars().PathOf(destination) != path {
		t.Fatal("Save As did not bind the new path")
	}
	w.Edited("SELECT 2", 0, 0)
	if err := w.Save(); err != nil {
		t.Fatal(err)
	}
	if err := w.SnapshotSaved(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Open(path); err != nil {
		t.Fatal(err)
	}
	if w.FileID() != destination || len(snapshotTexts(t, w, original)) != 0 || len(snapshotTexts(t, w, destination)) != 1 {
		t.Fatal("snapshot did not follow the copy")
	}
}
