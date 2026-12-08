//go:build darwin

package ui

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// countingTables is the fake backend counting tables.get calls and the
// ones made on the main thread.
type countingTables struct {
	*app.FakeBackend

	gets, onMain atomic.Int32
}

func (b *countingTables) GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	b.gets.Add(1)

	if objc.Send[bool](objc.Cls("NSThread"), "isMainThread") {
		b.onMain.Add(1)
	}

	return b.FakeBackend.GetTable(ctx, ref)
}

var githubNested = app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "github_nested"}

// schemaShell is a shell over a counting fake backend.
func schemaShell(t *testing.T) (*Shell, *countingTables) {
	t.Helper()

	be := &countingTables{FakeBackend: &app.FakeBackend{}}

	var (
		s   *Shell
		err error
	)

	dir := t.TempDir()

	onMain(t, func() {
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       be,
			Queries:       &stubQueryBackend{schema: nestedTestBQSchema()},
			Jobs:          &app.FakeBackend{},
			SpillDir:      dir,
		})
	})

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { onMain(t, func() { objc.Msg(s.Window, "close") }) })

	return s, be
}

// fixtureSchemaJSON is the canonical text of info's fixture schema.
func fixtureSchemaJSON(t *testing.T, info app.ObjectInfo) (string, *bigquery.Table) {
	t.Helper()

	tbl, err := (&app.FakeBackend{}).GetTable(t.Context(), info.ObjectRef())
	if err != nil {
		t.Fatal(err)
	}

	want, err := app.SchemaJSON(tbl.Schema.Fields)
	if err != nil {
		t.Fatal(err)
	}

	return want, tbl
}

// titled returns the Run of the item titled title in the menu that
// menu builds on the main thread, failing (off the main thread) if
// there is none.
func titled(t *testing.T, menu func() []appkit.MenuItem, title string) func() {
	t.Helper()

	var items []appkit.MenuItem

	onMain(t, func() { items = menu() })

	i := slices.IndexFunc(items, func(it appkit.MenuItem) bool { return it.Title == title })
	if i < 0 {
		t.Fatalf("no %q in %q", title, menuTitles(items))
	}

	return items[i].Run
}

// copyAndWait presets the pasteboard to a marker, runs fn on the main
// thread and waits for the copy to end; it returns the pasteboard.
func copyAndWait(t *testing.T, fn func()) string {
	t.Helper()

	var got string

	onMain(t, func() {
		appkit.CopyToPasteboard("-marker-")
		fn()
	})
	waitMain(t, "the copy", func() bool { return !copyBusy() })
	onMain(t, func() { got = appkit.PasteboardString() })

	return got
}

// The explorer's item copies a table the inspector never loaded with one
// tables.get, off the main thread; a second copy hits the cache.
func TestCopySchemaExplorerUncached(t *testing.T) {
	s, be := schemaShell(t)
	want, _ := fixtureSchemaJSON(t, githubNested)

	var before string

	onMain(t, func() { before = s.Inspector.Current().FullID() })

	for i := range 2 {
		got := copyAndWait(t, titled(t, func() []appkit.MenuItem { return s.objectMenu(githubNested, objectMenuOptions{}) }, copySchemaTitle))
		if got != want {
			t.Fatalf("copy %d: pasteboard %.80q, want the fixture's schema JSON", i+1, got)
		}

		if n := be.gets.Load(); n != 1 {
			t.Errorf("copy %d: %d tables.get calls, want 1", i+1, n)
		}
	}

	if n := be.onMain.Load(); n != 0 {
		t.Errorf("%d tables.get calls on the main thread", n)
	}

	onMain(t, func() {
		if got := s.Inspector.Current().FullID(); got != before {
			t.Errorf("the copy changed the inspector to %q", got)
		}
	})
}

// A table without columns copies nothing and says so.
func TestCopySchemaNoColumns(t *testing.T) {
	s, _ := schemaShell(t)
	info := app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "america_health_rankings", Name: "america_health_rankings"}

	got := copyAndWait(t, titled(t, func() []appkit.MenuItem { return s.objectMenu(info, objectMenuOptions{}) }, copySchemaTitle))
	if got != "-marker-" {
		t.Errorf("pasteboard %.80q, want the marker kept", got)
	}

	want := "Nothing copied: " + info.FullID() + " has no columns."

	onMain(t, func() {
		recent := s.Bar.Recent()
		if !slices.ContainsFunc(recent, func(m app.StatusMessage) bool { return m.Text == want && m.Level == app.StatusError }) {
			t.Errorf("status %+v, want error %q", recent, want)
		}
	})
}

// recordItem is the outline handle of the top-level RECORD field name
// (0: none).
func recordItem(p *InspectorPane, name string) uint64 {
	for _, id := range p.schemaSrc.children[0] {
		if f := p.schemaSrc.fields[id]; f.Name == name && len(f.Children) > 0 {
			return id
		}
	}

	return 0
}

func TestSchemaTabItems(t *testing.T) {
	s, _ := schemaShell(t)
	want, tbl := fixtureSchemaJSON(t, githubNested)
	p := s.Inspector

	var item uint64

	onMain(t, func() {
		p.ShowTable(githubNested, tbl)
		item = recordItem(p, "repository")

		titles := menuTitles(p.schemaMenu(item))
		if len(titles) < 3 || !slices.Equal(titles[len(titles)-3:], []string{"-", copyFieldTitle, copySchemaTitle}) {
			t.Errorf("schema menu %q, want the JSON copies last", titles)
		}
	})

	if item == 0 {
		t.Fatal("no RECORD field repository in the schema tab")
	}

	tabMenu := func() []appkit.MenuItem { return p.schemaMenu(item) }

	got := copyAndWait(t, titled(t, tabMenu, copySchemaTitle))
	if got != want {
		t.Errorf("Copy Schema as JSON: %.80q, want the fixture's schema JSON", got)
	}

	got = copyAndWait(t, titled(t, tabMenu, copyFieldTitle))

	var f bigquery.TableFieldSchema
	if err := json.Unmarshal([]byte(got), &f); err != nil || f.Name != "repository" || len(f.Fields) == 0 {
		t.Errorf("Copy Field as JSON: %.80q (%v), want the repository RECORD", got, err)
	}

	// p.table outlives the table while a job (a placeholder) or a model
	// shows, whose rows may fill the schema tab: no items then. The rows
	// and p.table are kept, so only the kind decides.
	onMain(t, func() {
		for _, kind := range []app.NodeKind{app.KindPlaceholder, app.KindModel} {
			p.current.Kind = kind

			if items := p.schemaJSONItems(item); items != nil {
				t.Errorf("%v: %q", kind, menuTitles(items))
			}
		}

		p.current.Kind = app.KindView // control: a view has them

		if items := p.schemaJSONItems(item); len(items) != 3 {
			t.Errorf("view: %q", menuTitles(items))
		}
	})
}

// Refresh Metadata and Refresh All Metadata drop the cached table, so
// the next copy fetches the schema again instead of copying a stale one.
func TestCopySchemaAfterRefresh(t *testing.T) {
	s, be := schemaShell(t)
	want, _ := fixtureSchemaJSON(t, githubNested)
	menu := func() []appkit.MenuItem { return s.objectMenu(githubNested, objectMenuOptions{}) }

	for i, step := range []struct {
		name    string
		refresh func()
	}{
		{"first copy", func() {}},
		{"after Refresh Metadata", func() { s.RefreshMetadata(githubNested) }},
		{"after Refresh All Metadata", s.RefreshAllMetadata},
	} {
		onMain(t, step.refresh)

		if got := copyAndWait(t, titled(t, menu, copySchemaTitle)); got != want {
			t.Fatalf("%s: pasteboard %.80q", step.name, got)
		}

		if n := be.gets.Load(); n != int32(i+1) {
			t.Errorf("%s: %d tables.get calls, want %d", step.name, n, i+1)
		}
	}
}
