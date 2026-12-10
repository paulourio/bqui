package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func TestSetUserKeysMultilineArrayAndLiteralString(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	initial := `[ui.catalog]
exclude_projects = [
  "[not-a-header]",
  "agent = 'wrong'",
]
note = '''
[ui.compose]
agent = "literal"
'''

[ui.compose]
agent = "kiro"
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SetUserKeys(cfgPath, "ui.compose", []UserKey{{Name: "agent", Value: "codex"}}); err != nil {
		t.Fatalf("SetUserKeys failed: %v", err)
	}

	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	var decoded struct {
		UI struct {
			Catalog struct {
				ExcludeProjects []string `toml:"exclude_projects"`
				Note            string   `toml:"note"`
			} `toml:"catalog"`
			Compose struct {
				Agent string `toml:"agent"`
			} `toml:"compose"`
		} `toml:"ui"`
	}
	if _, err := toml.Decode(string(b), &decoded); err != nil {
		t.Fatalf("toml.Decode failed: %v\n%s", err, b)
	}

	if decoded.UI.Compose.Agent != "codex" {
		t.Errorf("agent = %q, want codex", decoded.UI.Compose.Agent)
	}

	if len(decoded.UI.Catalog.ExcludeProjects) != 2 || decoded.UI.Catalog.ExcludeProjects[0] != "[not-a-header]" {
		t.Errorf("exclude_projects corrupted: %v", decoded.UI.Catalog.ExcludeProjects)
	}

	if !strings.Contains(decoded.UI.Catalog.Note, "[ui.compose]") {
		t.Errorf("literal multiline note corrupted: %q", decoded.UI.Catalog.Note)
	}
}

func TestSidecarsRemoveDirClearsChildIdentities(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	wb := filepath.Join(dir, "wb")
	if err = os.MkdirAll(wb, 0o700); err != nil {
		t.Fatal(err)
	}

	qPath := filepath.Join(wb, "q1.sql")
	if err = os.WriteFile(qPath, []byte("SELECT 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	oldID, err := db.FileIdentity(ctx, qPath)
	if err != nil {
		t.Fatal(err)
	}

	sc := NewSidecars(db, quietLog())
	sc.Bind(oldID, qPath)

	if err = sc.Remove(wb, func() error { return os.RemoveAll(wb) }); err != nil {
		t.Fatal(err)
	}

	if got := sc.IDOf(qPath); got != "" {
		t.Errorf("in-memory IDOf(%q) after dir Remove = %q, want \"\"", qPath, got)
	}

	newID, err := db.FileIdentity(ctx, qPath)
	if err != nil {
		t.Fatal(err)
	}

	if newID == oldID {
		t.Errorf("SQLite FileIdentity after dir Remove reused old ID %q", oldID)
	}
}

func TestWorkspaceFinishRunsDrainsQueue(t *testing.T) {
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

	w, err := OpenWorkspace(WorkspaceOptions{DB: db, Library: lib, TabID: "w-1", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	sib, err := w.Sibling("w-2", w.Workbook())
	if err != nil {
		t.Fatal(err)
	}

	sib.Finished(RunSnapshot{
		ID:      1,
		Kind:    RunKindQuery,
		SQL:     "SELECT 'sib_run_drains'",
		State:   RunDone,
		Started: time.Now(),
		Job:     &bq.JobRef{Project: "p", Location: "US", JobID: "sib_job_1"},
	}, "p", sib.FileID())

	w.FinishRuns(2 * time.Second)

	runs, err := db.SearchRuns(context.Background(), "sib_run_drains", 10)
	if err != nil {
		t.Fatal(err)
	}

	if len(runs) != 1 || runs[0].JobID != "sib_job_1" {
		t.Fatalf("runs = %+v, want sib_job_1", runs)
	}
}

func TestExplorerRefreshCleansSearchOverlayAndDatasetLoadReoverlays(t *testing.T) {
	gate := &gatedExplorerBackend{
		Backend:    seedBackend(),
		tblStarted: make(chan struct{}, 1),
		tblRelease: make(chan struct{}),
	}
	l := newUILoop(t)
	e := NewExplorer(gate, l.post, l.changed)
	t.Cleanup(e.Close)

	done := make(chan SearchStatus, 16)
	fs := &fakeSearch{hits: map[string][]catalog.SearchHit{
		"t1x": {
			{Kind: catalog.SearchKindTable, Project: "p1", Dataset: "d1", Name: "t1", TableType: catalog.TableTypeTable},
		},
	}}

	l.do(func() {
		e.SetCatalogSearch(fs, func(st SearchStatus) {
			if st.Phase == catalog.SearchPhaseDone {
				done <- st
			}
		})
		e.SetProjects([]string{"p1"})
	})

	p1 := find(t, e, l, "p1", "", "")
	expandAndWait(t, e, l, p1)

	d1 := find(t, e, l, "p1", "d1", "")
	l.do(func() { e.Expand(d1) })
	<-gate.tblStarted

	l.do(func() { e.SetFilter("t1x") })
	if st := waitSearch(t, done); st.Matches != 1 {
		t.Fatalf("matches = %d, want 1", st.Matches)
	}

	close(gate.tblRelease)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		l.do(func() { ok = e.Loaded(d1) })
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	var found bool
	l.do(func() { _, found = e.Find("p1", "d1", "t1") })
	if !found {
		t.Fatalf("catalog search hit p1.d1.t1 missing after loadDataset")
	}

	// Verify Refresh while filter is active cleans search maps and re-overlays hits.
	l.do(func() { e.Refresh(p1) })
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var ok bool
		l.do(func() { ok = e.Loaded(p1) })
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	l.do(func() {
		if _, ok := e.Find("p1", "d1", "t1"); !ok {
			t.Errorf("catalog search hit p1.d1.t1 vanished after Refresh(p1)")
		}
		e.SetFilter("")
		if len(e.search.added) != 0 || len(e.search.holders) != 0 {
			t.Errorf("search maps not empty after clearing filter: added=%d holders=%d", len(e.search.added), len(e.search.holders))
		}
	})
}
