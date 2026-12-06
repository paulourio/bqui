package picker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/store"
)

type libraryFixture struct {
	workspace *app.Workspace
	db        *store.DB
	session   *Session
	updates   chan Update
}

func newLibraryFixture(t *testing.T) libraryFixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "synthetic.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	l, err := store.OpenLibrary(dir, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: l, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })
	ch := make(chan Update, 64)
	s := New(Options{Workspace: w}, func(u Update) { ch <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })
	return libraryFixture{w, db, s, ch}
}

func (f libraryFixture) search(t *testing.T, r Request) Update {
	t.Helper()
	gen := f.session.Search(r)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case u := <-f.updates:
			if u.Done && u.Generation == gen {
				return u
			}
		case <-deadline:
			t.Fatal("timed out waiting for picker results")
		}
	}
}

func (f libraryFixture) one(t *testing.T, r Request) Hit {
	t.Helper()
	u := f.search(t, r)
	if len(u.Hits) != 1 {
		t.Fatalf("want one match for %q, got %d (%s)", r.Prompt, len(u.Hits), u.Note)
	}
	return u.Hits[0]
}

func (f libraryFixture) addSnapshot(t *testing.T, id, text string) {
	t.Helper()
	added, err := f.db.AddSnapshot(t.Context(), id, store.SnapshotSave, text, time.Now(), store.DefaultSnapshotLimits)
	if err != nil || !added {
		t.Fatalf("add snapshot = %t, %v", added, err)
	}
}

func TestPickerQueryActivation(t *testing.T) {
	f := newLibraryFixture(t)
	cur, _ := f.workspace.CurrentQuery()
	p := filepath.Join(filepath.Dir(cur.Path), "synthetic-query.sql")
	q := store.SavedQuery{Path: p, ID: "synthetic-original", Project: "synthetic-project", DefaultDataset: "synthetic_dataset", Labels: map[string]string{"environment": "synthetic_label"}}
	if err := store.WriteQuery(q, "SELECT 'original marker'"); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{q.Project, q.DefaultDataset, "synthetic_label"} {
		h := f.one(t, Request{Mode: Metadata, Sources: Queries, Prompt: text})
		if h.FileID != q.ID || !strings.Contains(h.Excerpt, text) {
			t.Fatal(h)
		}
	}
	for _, r := range []Request{{Mode: Names, Sources: Queries, Prompt: "synthetic-query"}, {Mode: SQL, Sources: Queries, Prompt: "original marker"}} {
		t.Run(r.Prompt, func(t *testing.T) {
			if err := store.WriteQuery(q, "SELECT 'original marker'"); err != nil {
				t.Fatal(err)
			}
			h := f.one(t, r)
			doc, err := f.session.ReadQuery(t.Context(), h)
			if err != nil {
				t.Fatal(err)
			}
			changed := q
			changed.ID = "synthetic-replacement"
			if err = store.WriteQuery(changed, "SELECT 'different query'"); err != nil {
				t.Fatal(err)
			}
			if _, err = f.session.Preview(t.Context(), h); !errors.Is(err, store.ErrPickerQueryChanged) {
				t.Fatalf("stale preview: %v", err)
			}
			if _, err = f.session.ReadQuery(t.Context(), h); !errors.Is(err, store.ErrPickerQueryChanged) {
				t.Fatalf("stale selection: %v", err)
			}
			if _, err = f.workspace.OpenPickerDocument(doc); !errors.Is(err, store.ErrPickerQueryChanged) {
				t.Fatalf("file replaced after read: %v", err)
			}
			if f.workspace.Tab().File != cur.Path {
				t.Fatal("activation switched to a replaced file")
			}
		})
	}
	h := f.one(t, Request{Mode: SQL, Sources: Queries, Prompt: "different query"})
	doc, err := f.session.ReadQuery(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	if switched, openErr := f.workspace.OpenPickerDocument(doc); openErr != nil || !switched {
		t.Fatalf("open current selection: %v, %v", switched, openErr)
	}
	f.workspace.Edited("SELECT 'unsaved text'", 1, 1)
	h = f.one(t, Request{Mode: SQL, Sources: Queries, Prompt: "unsaved text"})
	doc, err = f.session.ReadQuery(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	f.workspace.Edited("SELECT 'newer edit'", 1, 1)
	if switched, err := f.workspace.OpenPickerDocument(doc); err != nil || switched || !strings.Contains(f.workspace.Tab().SQL, "newer edit") {
		t.Fatalf("active query lost its newer edit: %v, %v", switched, err)
	}
}

func TestPickerSnapshotVisibilityAndLongHeader(t *testing.T) {
	f := newLibraryFixture(t)
	cur, _ := f.workspace.CurrentQuery()
	p := filepath.Join(filepath.Dir(cur.Path), "synthetic-long.sql")
	const id = "synthetic-long"
	if err := os.WriteFile(p, []byte("/* bqui\n#"+strings.Repeat("x", 64<<10)+"\nid = \""+id+"\"\n*/\nSELECT 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.addSnapshot(t, id, "SELECT 'older version'")
	f.addSnapshot(t, id, "SELECT 'newer version'")
	old := f.one(t, Request{Mode: SQL, Sources: Snapshots, Prompt: "older version"})
	f.workspace.SetSnapshotKeep(1)
	if _, err := f.session.Preview(t.Context(), old); !errors.Is(err, store.ErrSnapshotGone) {
		t.Fatalf("hidden preview: %v", err)
	}
	if _, err := f.session.Text(t.Context(), old); !errors.Is(err, store.ErrSnapshotGone) {
		t.Fatalf("hidden open: %v", err)
	}
	f.one(t, Request{Mode: Names, Sources: Snapshots, Prompt: "synthetic-long"})
	f.workspace.SetSnapshotKeep(0)
	if u := f.search(t, Request{Mode: Names, Sources: Snapshots}); len(u.Hits) != 0 {
		t.Fatal(u)
	}
}

func TestPickerQueryReadBudget(t *testing.T) {
	f := newLibraryFixture(t)
	limits := store.DefaultFindLimits
	store.DefaultFindLimits.MaxBytes = 100
	t.Cleanup(func() { store.DefaultFindLimits = limits })
	for _, b := range []struct{ book, body string }{
		{"aaa-synthetic", "/* bqui\n[malformed header\n*/\n" + strings.Repeat("x", 64)},
		{"bbb-synthetic", "SELECT 'late marker' " + strings.Repeat("x", 50)},
	} {
		wb, err := f.workspace.Library().CreateWorkbook(b.book, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(wb.Path, "test.sql"), []byte(b.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.workspace.Edited("SELECT 'editor marker'", 1, 1)
	h := f.one(t, Request{Mode: SQL, Sources: Queries, Prompt: "marker"})
	if !strings.Contains(h.Excerpt, "editor marker") {
		t.Fatal(h.Excerpt)
	}
	u := f.search(t, Request{Mode: SQL, Sources: Queries, Prompt: "late marker"})
	if len(u.Hits) != 0 || !strings.Contains(u.Note, "byte limit") {
		t.Fatal(u)
	}
}

func TestPickerLegacyQueryIdentity(t *testing.T) {
	f := newLibraryFixture(t)
	cur, _ := f.workspace.CurrentQuery()
	p := filepath.Join(filepath.Dir(cur.Path), "synthetic-legacy.sql")
	if err := os.WriteFile(p, []byte("SELECT 'legacy'"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := f.one(t, Request{Mode: Names, Sources: Queries, Prompt: "synthetic-legacy"})
	doc, err := f.session.ReadQuery(t.Context(), h)
	if err != nil {
		t.Fatal(err)
	}
	if switched, openErr := f.workspace.OpenPickerDocument(doc); openErr != nil || !switched {
		t.Fatal(switched, openErr)
	}
	id := f.workspace.FileID()
	if id == "" {
		t.Fatal("no session identity for legacy document")
	}
	f.workspace.Edited("SELECT 'my edit'", 1, 1)
	if err = f.workspace.Save(); err != nil {
		t.Fatal(err)
	}
	meta, text, err := store.ReadQuery(p)
	if err != nil || meta.ID != id || !strings.Contains(text, "my edit") {
		t.Fatal(meta.ID, text, err)
	}
}
