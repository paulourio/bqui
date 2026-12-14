package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func waitSidecars(t *testing.T, k *Sidecars) {
	t.Helper()

	if !k.Wait(5 * time.Second) {
		t.Fatal("sidecar writes did not finish")
	}
}

// queryFile writes an empty query file in dir and returns its path.
func queryFile(t *testing.T, dir, name string) string {
	t.Helper()

	p := filepath.Join(dir, name+".sql")
	if err := os.WriteFile(p, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return p
}

func readSidecarT(t *testing.T, queryPath string) (store.Sidecar, bool) {
	t.Helper()

	sc, exists, err := store.ReadSidecar(queryPath)
	if err != nil {
		t.Fatal(err)
	}

	return sc, exists
}

func loadT(t *testing.T, k *Sidecars, id string) store.Sidecar {
	t.Helper()

	sc, err := k.Load(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}

	return sc
}

func TestSidecarsSetWritesBothSections(t *testing.T) {
	k := NewSidecars(nil, quietLog())
	q := queryFile(t, t.TempDir(), "q")
	k.Bind("f", q)

	if sc := loadT(t, k, "f"); !sc.IsEmpty() {
		t.Fatalf("a query without a sidecar loaded %+v", sc)
	}

	if err := k.Set("f", SectionStyles, []byte(`{"v":1}`)); err != nil {
		t.Fatal(err)
	}

	if err := k.Set("f", SectionChart, []byte(`{"v":1,"type":"bar"}`)); err != nil {
		t.Fatal(err)
	}

	// Reads see the change before it is written.
	if sc := loadT(t, k, "f"); string(sc.Chart) != `{"v":1,"type":"bar"}` {
		t.Errorf("loaded chart %s", sc.Chart)
	}

	waitSidecars(t, k)

	sc, exists := readSidecarT(t, q)
	if !exists || string(sc.Styles) != `{"v":1}` || string(sc.Chart) != `{"v":1,"type":"bar"}` {
		t.Fatalf("file = %+v (exists %v)", sc, exists)
	}

	// Removing both sections removes the file.
	_ = k.Set("f", SectionStyles, nil)
	_ = k.Set("f", SectionChart, nil)
	waitSidecars(t, k)

	if _, exists := readSidecarT(t, q); exists {
		t.Error("an empty sidecar left its file")
	}
}

// TestSidecarsSetBeforeLoad keeps the file's other section: a change made
// before the sidecar was read is merged over the file when written.
func TestSidecarsSetBeforeLoad(t *testing.T) {
	q := queryFile(t, t.TempDir(), "q")
	if err := store.WriteSidecar(q, store.Sidecar{Styles: []byte(`{"v":1,"columns":[]}`)}); err != nil {
		t.Fatal(err)
	}

	k := NewSidecars(nil, quietLog())
	k.Bind("f", q)

	if err := k.Set("f", SectionChart, []byte(`{"v":1}`)); err != nil {
		t.Fatal(err)
	}

	waitSidecars(t, k)

	if sc, _ := readSidecarT(t, q); string(sc.Styles) != `{"v":1,"columns":[]}` || string(sc.Chart) != `{"v":1}` {
		t.Fatalf("file = %+v", sc)
	}

	if sc := loadT(t, k, "f"); string(sc.Styles) != `{"v":1,"columns":[]}` {
		t.Errorf("loaded %+v", sc)
	}
}

func TestSidecarsUnboundQuery(t *testing.T) {
	k := NewSidecars(nil, quietLog())

	if err := k.Set("f", SectionChart, []byte(`{}`)); !errors.Is(err, ErrNoQueryFile) {
		t.Errorf("Set of an unbound query: %v", err)
	}

	if sc := loadT(t, k, "f"); !sc.IsEmpty() {
		t.Errorf("unbound load = %+v", sc)
	}
}

// TestSidecarsMovesEarlierRecords: records an earlier version kept in the
// database move into the sidecar on the first load, and leave the
// database once written.
func TestSidecarsMovesEarlierRecords(t *testing.T) {
	ctx := context.Background()
	db := openStyleDB(t)
	at := time.Now()

	if err := db.SaveColumnStyles(ctx, "f", []byte(`{"v":1,"columns":[]}`), at); err != nil {
		t.Fatal(err)
	}

	if err := db.SaveChartPicks(ctx, "f", []byte(`{"v":1}`), at); err != nil {
		t.Fatal(err)
	}

	k := NewSidecars(db, quietLog())

	// Unbound: the records are read, not moved.
	if sc := loadT(t, k, "f"); string(sc.Chart) != `{"v":1}` || string(sc.Styles) != `{"v":1,"columns":[]}` {
		t.Fatalf("unbound load = %+v", sc)
	}

	q := queryFile(t, t.TempDir(), "q")
	k.Bind("f", q)

	if sc := loadT(t, k, "f"); string(sc.Chart) != `{"v":1}` {
		t.Fatalf("bound load = %+v", sc)
	}

	waitSidecars(t, k)

	if sc, exists := readSidecarT(t, q); !exists || string(sc.Styles) != `{"v":1,"columns":[]}` || string(sc.Chart) != `{"v":1}` {
		t.Fatalf("file = %+v", sc)
	}

	if b, _ := db.ColumnStyles(ctx, "f"); b != nil {
		t.Error("the styles record was kept")
	}

	if _, ok, _ := db.LoadChartPicks(ctx, "f"); ok {
		t.Error("the picks record was kept")
	}

	// A sidecar that exists wins over a record (the control: nothing
	// moves).
	if err := db.SaveColumnStyles(ctx, "g", []byte(`{"v":1,"old":true}`), at); err != nil {
		t.Fatal(err)
	}

	q2 := queryFile(t, filepath.Dir(q), "q2")
	if err := store.WriteSidecar(q2, store.Sidecar{Chart: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}

	k.Bind("g", q2)

	if sc := loadT(t, k, "g"); sc.Styles != nil {
		t.Errorf("a record was merged into an existing sidecar: %+v", sc)
	}
}

// TestSidecarsNeverOverwriteUnreadable keeps a sidecar it cannot read as
// it is; changes apply for the session only.
func TestSidecarsNeverOverwriteUnreadable(t *testing.T) {
	q := queryFile(t, t.TempDir(), "q")
	bad := []byte(`{"v":1, oops`)

	if err := os.MkdirAll(filepath.Dir(store.SidecarPath(q)), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(store.SidecarPath(q), bad, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, loadFirst := range []bool{true, false} {
		k := NewSidecars(nil, quietLog())
		k.Bind("f", q)

		if loadFirst {
			if _, err := k.Load(context.Background(), "f"); !errors.Is(err, store.ErrSidecarUnreadable) {
				t.Errorf("load: %v", err)
			}

			if err := k.Set("f", SectionChart, []byte(`{}`)); !errors.Is(err, store.ErrSidecarUnreadable) {
				t.Errorf("set after the load: %v", err)
			}
		} else if err := k.Set("f", SectionChart, []byte(`{}`)); err != nil {
			t.Errorf("set before the load: %v", err) // not known yet
		}

		waitSidecars(t, k)

		if b, _ := os.ReadFile(store.SidecarPath(q)); string(b) != string(bad) {
			t.Fatalf("loadFirst %v: the unreadable sidecar was overwritten: %s", loadFirst, b)
		}
	}
}

// TestSidecarsMoveTakesPendingWrite moves a query while a write is
// pending: whichever runs first, the sidecar ends at the new path with
// the change, and none is left at the old one.
func TestSidecarsMoveTakesPendingWrite(t *testing.T) {
	dir := t.TempDir()
	q := queryFile(t, dir, "q")
	to := filepath.Join(dir, "moved.sql")

	k := NewSidecars(nil, quietLog())
	k.Bind("f", q)
	_ = k.Set("f", SectionChart, []byte(`{"v":1}`))
	waitSidecars(t, k)

	k.io.Lock() // hold the writer
	_ = k.Set("f", SectionChart, []byte(`{"v":2}`))

	moved := make(chan error)

	go func() {
		moved <- k.Move(q, func() (string, error) {
			if err := os.Rename(q, to); err != nil {
				return "", err
			}

			return to, os.Rename(store.SidecarPath(q), store.SidecarPath(to))
		})
	}()

	k.io.Unlock()

	if err := <-moved; err != nil {
		t.Fatal(err)
	}

	waitSidecars(t, k)

	if _, exists := readSidecarT(t, q); exists {
		t.Error("a sidecar was left at the old path")
	}

	if sc, _ := readSidecarT(t, to); string(sc.Chart) != `{"v":2}` {
		t.Errorf("moved sidecar = %s", sc.Chart)
	}

	if k.PathOf("f") != to {
		t.Errorf("bound to %q", k.PathOf("f"))
	}

	// Later changes go to the new path.
	_ = k.Set("f", SectionChart, []byte(`{"v":3}`))
	waitSidecars(t, k)

	if sc, _ := readSidecarT(t, to); string(sc.Chart) != `{"v":3}` {
		t.Errorf("after the move = %s", sc.Chart)
	}

	// A failed move changes nothing.
	if err := k.Move(to, func() (string, error) { return "", errors.New("refused") }); err == nil || k.PathOf("f") != to {
		t.Errorf("failed move: %v, bound to %q", err, k.PathOf("f"))
	}
}

// TestSidecarsCopyWritesPending: a copy has the changes not yet written.
func TestSidecarsCopyWritesPending(t *testing.T) {
	dir := t.TempDir()
	q := queryFile(t, dir, "q")
	dup := filepath.Join(dir, "dup.sql")

	k := NewSidecars(nil, quietLog())
	k.Bind("f", q)

	k.io.Lock()
	_ = k.Set("f", SectionChart, []byte(`{"v":1}`)) // queued behind the held writer
	k.io.Unlock()

	err := k.Copy(q, func() error {
		b, err := os.ReadFile(store.SidecarPath(q))
		if err != nil {
			return err
		}

		return os.WriteFile(store.SidecarPath(dup), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}

	waitSidecars(t, k)

	if sc, _ := readSidecarT(t, dup); string(sc.Chart) != `{"v":1}` {
		t.Errorf("copy = %s", sc.Chart)
	}
}

// TestSidecarsRemoveDropsPending: no write puts a sidecar back after its
// query (or workbook) went to the Trash.
func TestSidecarsRemoveDropsPending(t *testing.T) {
	dir := t.TempDir()
	wb := filepath.Join(dir, "wb")

	if err := os.Mkdir(wb, 0o700); err != nil {
		t.Fatal(err)
	}

	q := queryFile(t, wb, "q")
	k := NewSidecars(nil, quietLog())
	k.Bind("f", q)

	k.io.Lock()
	_ = k.Set("f", SectionChart, []byte(`{"v":1}`))

	removed := make(chan error)

	go func() {
		removed <- k.Remove(wb, func() error { return os.RemoveAll(wb) })
	}()

	k.io.Unlock()

	if err := <-removed; err != nil {
		t.Fatal(err)
	}

	waitSidecars(t, k)

	if _, err := os.Stat(wb); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the workbook came back: %v", err)
	}
}

// TestSidecarsBacklog holds the writer: maxPendingSidecars queries'
// changes queue, the next query's is refused (kept in memory), and a
// query already queued takes more changes.
func TestSidecarsBacklog(t *testing.T) {
	dir := t.TempDir()
	k := NewSidecars(nil, quietLog())

	k.io.Lock()

	for i := range maxPendingSidecars + 1 {
		id := strconv.Itoa(i)
		k.Bind(id, queryFile(t, dir, "q"+id))

		err := k.Set(id, SectionChart, []byte(`{}`))

		switch {
		case i < maxPendingSidecars && err != nil:
			t.Errorf("save %d: %v", i, err)
		case i == maxPendingSidecars && !errors.Is(err, ErrSidecarBacklog):
			t.Errorf("save past the bound: %v", err)
		}
	}

	if err := k.Set("0", SectionStyles, []byte(`{}`)); err != nil {
		t.Errorf("a queued query's second change: %v", err)
	}

	k.io.Unlock()
	waitSidecars(t, k)

	if sc := loadT(t, k, strconv.Itoa(maxPendingSidecars)); sc.Chart == nil {
		t.Error("the refused change was not kept in memory")
	}
}

func TestSidecarsBounds(t *testing.T) {
	dir := t.TempDir()
	k := NewSidecars(nil, quietLog())

	for i := range maxSidecarsInMemory + 10 {
		id := strconv.Itoa(i)
		k.Bind(id, queryFile(t, dir, "q"+id))
		loadT(t, k, id)
	}

	if n := k.order.Len(); n > maxSidecarsInMemory || len(k.entries) != n {
		t.Errorf("%d sidecars in memory (map %d), bound %d", n, len(k.entries), maxSidecarsInMemory)
	}

	for i := range maxSidecarBindings + 10 {
		k.Bind("id"+strconv.Itoa(i), filepath.Join(dir, "x.sql"))
	}

	if n := k.idOrder.Len(); n != maxSidecarBindings || len(k.ids) != n {
		t.Errorf("%d bindings (map %d), bound %d", n, len(k.ids), maxSidecarBindings)
	}

	if k.PathOf("id0") != "" || k.PathOf("id"+strconv.Itoa(maxSidecarBindings+9)) == "" {
		t.Error("the oldest binding was kept or the newest dropped")
	}
}

// TestSidecarsForgetRereads: after Forget the file is read again (a
// change made outside the app shows), and the file stays.
func TestSidecarsForgetRereads(t *testing.T) {
	q := queryFile(t, t.TempDir(), "q")
	k := NewSidecars(nil, quietLog())
	k.Bind("f", q)
	_ = k.Set("f", SectionChart, []byte(`{"v":1}`))
	waitSidecars(t, k)

	if err := store.WriteSidecar(q, store.Sidecar{Chart: []byte(`{"v":9}`)}); err != nil {
		t.Fatal(err)
	}

	if sc := loadT(t, k, "f"); string(sc.Chart) != `{"v":1}` {
		t.Errorf("memory = %s, want the session's copy", sc.Chart)
	}

	k.Forget()

	if sc := loadT(t, k, "f"); string(sc.Chart) != `{"v":9}` {
		t.Errorf("after Forget = %s", sc.Chart)
	}
}

func TestSidecarsNil(t *testing.T) {
	var k *Sidecars

	k.Bind("f", "p")
	k.Forget()

	if k.PathOf("f") != "" || !k.Wait(time.Millisecond) {
		t.Error("nil keeper")
	}

	if sc, err := k.Load(context.Background(), "f"); err != nil || !sc.IsEmpty() {
		t.Error("nil keeper loaded")
	}

	if err := k.Set("f", SectionChart, []byte(`{}`)); err != nil {
		t.Error(err)
	}

	ran := 0
	_ = k.Move("a", func() (string, error) { ran++; return "b", nil })
	_ = k.Copy("a", func() error { ran++; return nil })
	_ = k.Remove("a", func() error { ran++; return nil })

	if ran != 3 {
		t.Errorf("nil keeper ran %d file operations, want 3", ran)
	}
}

// TestSidecarsRemoveForgetsIdentity: after Remove, a new query at the same
// path gets a new identity (no runs, snapshots or past results of the
// old one, across restarts too), and Set on the removed ID writes no
// sidecar.
func TestSidecarsRemoveForgetsIdentity(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	lib, err := store.OpenLibrary(filepath.Join(dir, "libs"), "default")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lib.Close)

	sc := NewSidecars(db, quietLog())
	w, err := OpenWorkspace(WorkspaceOptions{
		DB:       db,
		Library:  lib,
		Sidecars: sc,
	})
	if err != nil {
		t.Fatal(err)
	}

	firstPath := w.Tab().File
	trashedID := w.FileID()
	if firstPath == "" || trashedID == "" {
		t.Fatalf("initial query missing: path=%q id=%q", firstPath, trashedID)
	}

	// Run a query on Untitled-1.sql so it has a fresh run by alice@example.com.
	now := time.Now()
	w.Finished(RunSnapshot{
		ID:      1,
		Kind:    RunKindQuery,
		SQL:     "SELECT 'secret_from_trashed_query'",
		State:   RunDone,
		Started: now.Add(-time.Minute),
		Elapsed: time.Second,
		Job:     &bq.JobRef{Project: "proj", Location: "US", JobID: "job_trashed_1"},
	}, "proj", trashedID)
	// Record user_email directly via RecordRun to avoid waiting on the async goroutine.
	if rerr := db.RecordRun(context.Background(), store.Run{
		Started:  now.Add(-30 * time.Second),
		Project:  "proj",
		JobID:    "job_trashed_2",
		Location: "US",
		SQL:      "SELECT 'secret_from_trashed_query'",
		State:    "done",
		Elapsed:  time.Second,
		FileID:   trashedID,
		FilePath: firstPath,
		User:     "alice@example.com",
	}); rerr != nil {
		t.Fatal(rerr)
	}

	// Trash Untitled-1.sql via Sidecars.Remove (exact UI trash flow).
	if rerr := sc.Remove(firstPath, func() error { return os.Remove(firstPath) }); rerr != nil {
		t.Fatal(rerr)
	}
	lib.Invalidate()

	// Defect Part A: Post-remove Sidecars.Set(trashedID) must not write an orphan .bqui.json.
	if serr := sc.Set(trashedID, SectionChart, []byte(`{"kind":"bar","x":"x"}`)); serr != nil && !errors.Is(serr, ErrNoQueryFile) {
		t.Fatal(serr)
	}
	waitSidecars(t, sc)
	orphanSidecar := store.SidecarPath(firstPath)
	if _, statErr := os.Stat(orphanSidecar); statErr == nil {
		t.Errorf("Sidecars.Set after Sidecars.Remove recreated orphan sidecar on disk at %s", orphanSidecar)
		_ = os.Remove(orphanSidecar)
	}

	// Defect Part B: Create a brand-new Untitled-1.sql (⌘N) in the same workbook.
	wb := filepath.Base(filepath.Dir(firstPath))
	created, err := w.NewQuery(wb, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if created.Path != firstPath {
		t.Fatalf("expected reused path %s, got %s", firstPath, created.Path)
	}
	newIDInSession := w.FileID()
	if newIDInSession == trashedID {
		t.Errorf("in-session NewQuery at %s inherited trashed query fileID %q", created.Path, trashedID)
	}

	runs, _, err := w.FileRuns(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if last, ok := LatestQueryRun(runs); ok {
		user, _ := w.RunUser(context.Background())
		if OpensPastRun(last, user, now) {
			t.Errorf("brand-new Untitled-1.sql inherited trashed query's runs (%d runs, job=%s) and OpensPastRun=true",
				len(runs), last.JobID)
		}
	}

	// Also verify cold restart (fresh Sidecars instance reading SQLite file_identities).
	w2, err := OpenWorkspace(WorkspaceOptions{
		DB:       db,
		Library:  lib,
		TabID:    "cold-window",
		Sidecars: NewSidecars(db, quietLog()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w2.Open(created.Path); err != nil {
		t.Fatal(err)
	}
	if w2.FileID() == trashedID {
		t.Errorf("after restart, SQLite file_identities still bound %s to trashed fileID %q", created.Path, trashedID)
	}
}
