package picker

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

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

func TestPickerQueryDeduplicationMetadataAndResolveOpen(t *testing.T) {
	f := newLibraryFixture(t)
	cur, _ := f.workspace.CurrentQuery()
	dir := filepath.Dir(cur.Path)

	// Closed query matching across name, metadata, and SQL must deduplicate by Path (C1).
	p := filepath.Join(dir, "synthetic-query.sql")
	q := store.SavedQuery{
		Path:           p,
		ID:             "synthetic-original",
		Project:        "synthetic-project",
		DefaultDataset: "synthetic_dataset",
		Labels:         map[string]string{"environment": "synthetic_label"},
	}
	if err := store.WriteQuery(q, "SELECT\n  'synthetic-query marker'"); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"synthetic", q.Project, q.DefaultDataset, "synthetic_label"} {
		h := f.one(t, Request{Mode: Metadata, Sources: Queries, Prompt: text})
		if h.FileID != q.ID || !strings.Contains(h.Excerpt, text) {
			t.Fatal(h)
		}
	}
	// C3: queryMetadata omits "title  " when Title is empty.
	if metaText := queryMetadata("wb", store.SavedQuery{}); strings.Contains(metaText, "title") {
		t.Fatalf("C3: empty title emitted: %q", metaText)
	}
	allHit := f.one(t, Request{Mode: All, Sources: Queries, Prompt: "synthetic-query"})
	if allHit.Key.FileID != "" || allHit.Key.Name != p {
		t.Fatalf("C1 query key: %+v", allHit.Key)
	}

	sqlHit := f.one(t, Request{Mode: SQL, Sources: Queries, Prompt: "marker"})
	act, err := f.session.ResolveOpen(t.Context(), sqlHit)
	if err != nil || act.Kind != OpenQuery || act.Path != p || act.Line != 2 || act.Column <= 1 {
		t.Fatalf("ResolveOpen SQL query: %+v %v", act, err)
	}
	nameHit := f.one(t, Request{Mode: Names, Sources: Queries, Prompt: "synthetic-query"})
	actName, err := f.session.ResolveOpen(t.Context(), nameHit)
	if err != nil || actName.Kind != OpenQuery || actName.Path != p || actName.Line != 0 {
		t.Fatalf("ResolveOpen name query: %+v %v", actName, err)
	}

	// C8: malformed header must fail ReadPickerQuery and NOT emit workbook metadata hit.
	badPath := filepath.Join(dir, "malformed-query.sql")
	if werr := os.WriteFile(badPath, []byte("/* bqui\n[unclosed\n*/\nSELECT 1"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	badRes := f.search(t, Request{Mode: Metadata, Sources: Queries, Prompt: "synthetic"})
	for _, h := range badRes.Hits {
		if h.Path == badPath {
			t.Fatalf("C8: malformed query emitted workbook hit: %+v", h)
		}
	}

	// Catalog ResolveOpen returns OpenInspectCatalog.
	catObj := catalog.SearchHit{Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"}
	catAct, err := f.session.ResolveOpen(t.Context(), Hit{Key: Key{Source: Catalog, Kind: catalog.SearchKindTable, Project: "p", Dataset: "d", Name: "t"}, Object: catObj})
	if err != nil || catAct.Kind != OpenInspectCatalog || !reflect.DeepEqual(catAct.Object, catObj) {
		t.Fatalf("ResolveOpen catalog: %+v %v", catAct, err)
	}
}

func TestPickerSnapshotVisibilityAndLongHeader(t *testing.T) {
	f := newLibraryFixture(t)
	cur, _ := f.workspace.CurrentQuery()
	p := filepath.Join(filepath.Dir(cur.Path), "synthetic-long.sql")
	const id = "synthetic-long"
	if err := os.WriteFile(p, []byte("/* bqui\n#"+strings.Repeat("x", 60<<10)+"\nid = \""+id+"\"\n*/\nSELECT 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.addSnapshot(t, id, "SELECT 'older version'")
	f.addSnapshot(t, id, "SELECT 'newer version'")
	old := f.one(t, Request{Mode: SQL, Sources: Snapshots, Prompt: "older version"})
	act, err := f.session.ResolveOpen(t.Context(), old)
	if err != nil || act.Kind != OpenSnapshot || !strings.Contains(act.Text, "older version") {
		t.Fatalf("ResolveOpen snapshot: %+v %v", act, err)
	}
	f.workspace.SetSnapshotKeep(1)
	if _, err := f.session.Preview(t.Context(), old); !errors.Is(err, store.ErrSnapshotGone) {
		t.Fatalf("hidden preview: %v", err)
	}
	if _, err := f.session.Text(t.Context(), old); !errors.Is(err, store.ErrSnapshotGone) {
		t.Fatalf("hidden open: %v", err)
	}
	if _, err := f.session.ResolveOpen(t.Context(), old); !errors.Is(err, store.ErrSnapshotGone) {
		t.Fatalf("hidden ResolveOpen: %v", err)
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

// A listed query's metadata title is the name the library tree shows when
// its header has none: a.bq.sql under [".bq.sql"] is "a", not the "a.bq"
// that ReadPickerQuery's filepath.Ext default gives. A header title and a
// custom title still win; a.sql is the control, where both rules agree.
func TestMetadataTitleFollowsTheTree(t *testing.T) {
	for _, c := range []struct {
		name        string
		q           store.Query
		headerTitle string
		want        string
	}{
		{"multi-dot default", store.Query{Name: "a", Path: "/lib/a.bq.sql"}, "a.bq", "a"},
		{"sql default", store.Query{Name: "a", Path: "/lib/a.sql"}, "a", "a"},
		{"header title", store.Query{Name: "a", Path: "/lib/a.bq.sql"}, "Revenue", "Revenue"},
		{"custom title", store.Query{Name: "a", Title: "Custom", Path: "/lib/a.bq.sql"}, "a.bq", "Custom"},
	} {
		if got := metadataTitle(makeFileName(c.q), store.SavedQuery{Title: c.headerTitle}); got != c.want {
			t.Errorf("%s: title %q, want %q", c.name, got, c.want)
		}
	}
}
