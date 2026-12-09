//go:build darwin

package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/bqconfig"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
	"github.com/paulourio/bqui/internal/store"
	"github.com/paulourio/bqui/internal/webkit"
)

func TestAllowEditorNavigation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		nav  webkit.Navigation
		want bool
	}{
		{"editor page", webkit.Navigation{URL: editorURL}, true},
		{"settings page", webkit.Navigation{URL: editor.SettingsURL}, true},
		{"editor download", webkit.Navigation{URL: editorURL, Download: true}, false},
		{"other scheme host", webkit.Navigation{URL: "bqui://help/index.html"}, false},
		{"file url", webkit.Navigation{URL: "file:///etc/passwd"}, false},
		{"http url", webkit.Navigation{URL: "http://example.com"}, false},
		{"non-link https", webkit.Navigation{URL: "https://example.com"}, false},
	}

	for _, c := range cases {
		if got := allowEditorNavigation(c.nav); got != c.want {
			t.Errorf("%s: allowEditorNavigation(%+v) = %v, want %v", c.name, c.nav, got, c.want)
		}
	}
}

func TestClipUTF8(t *testing.T) {
	t.Parallel()

	if got := clipUTF8("SELECT 1", 8); got != "SELECT 1" {
		t.Fatalf("short string clipped: %q", got)
	}

	// 4-byte emoji repeated; slicing at a non-boundary must back up cleanly.
	s := strings.Repeat("🔥", 3000)
	got := clipUTF8(s, maxSQLTipBytes)

	if len(got) > maxSQLTipBytes || !utf8.ValidString(got) {
		t.Fatalf("clipUTF8 produced invalid or oversized result: len=%d valid=%v", len(got), utf8.ValidString(got))
	}
}

func TestResultsScalesDuplicateColumnNames(t *testing.T) {
	fields := []results.Field{
		{Name: "amount", Type: results.TypeInt64},
		{Name: "amount", Type: results.TypeInt64},
	}

	m := &results.MemoryStore{}
	g := results.NewGrid(fields, m)
	results.AppendRows(g, m, [][]any{{int64(1), int64(100)}, {int64(5), int64(500)}, {int64(10), int64(1000)}})
	g.Finish(nil)

	var p *ResultsPane

	onMain(t, func() {
		p = gridPane(g, nil)
		p.setStyle(0, colstyle.Style{Background: colstyle.Background{Kind: colstyle.BackgroundMinAvgMax}})
		p.setStyle(1, colstyle.Style{Background: colstyle.Background{Kind: colstyle.BackgroundPercentiles}})
	})

	if !waitFor(5*time.Second, func() bool {
		var ready bool
		onMain(t, func() { ready = p.ScalesReady() })

		return ready
	}) {
		t.Fatal("ScalesReady() stayed false with duplicate column names")
	}

	onMain(t, func() {
		defer p.releaseShades()

		if len(p.scales.anchors) != 2 {
			t.Fatalf("len(anchors) = %d, want 2", len(p.scales.anchors))
		}

		a0, ok0 := p.scales.anchors[0]
		a1, ok1 := p.scales.anchors[1]
		if !ok0 || !ok1 || a0 == a1 {
			t.Fatalf("duplicate columns collided: a0=(%+v,%v) a1=(%+v,%v)", a0, ok0, a1, ok1)
		}
	})
}

type countingJobsBackend struct {
	app.FakeBackend
	getJobCalls atomic.Int32
}

func (c *countingJobsBackend) GetJob(ctx context.Context, ref bq.JobRef) (*bigquery.Job, error) {
	c.getJobCalls.Add(1)

	return c.FakeBackend.GetJob(ctx, ref)
}

// Open Job shows the results, Job info and the inspector from one GetJob:
// the inspector takes the results run's job (feedOpenedJob).
func TestOpenJobSharesSingleGetJobRPC(t *testing.T) {
	be := &countingJobsBackend{}
	ref := bq.JobRef{Project: app.FakeProject, JobID: "job_seed_001", Location: "US"} // a fake job with statistics

	lib, err := store.OpenLibrary(filepath.Join(t.TempDir(), "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	w, err := app.OpenWorkspace(app.WorkspaceOptions{Library: lib, InitialSQL: "SELECT 0", Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	var s *Shell

	onMain(t, func() {
		var err error
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       be,
			Queries:       be,
			Jobs:          be,
			Workspace:     w,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Cleanup(func() { onMain(t, s.Close) })

	onMain(t, func() { s.OpenJob(ref, "SELECT 1") })

	var loaded bool

	if !waitFor(5*time.Second, func() bool {
		// ShowsJob is false after a failed load: the job loaded.
		onMain(t, func() { loaded = s.Inspector.ShowsJob(ref) && s.Inspector.JobLoaded() && s.Job.Rows() > 0 })

		return loaded
	}) {
		t.Fatal("the inspector and Job info did not show the job")
	}

	time.Sleep(100 * time.Millisecond)

	if got := be.getJobCalls.Load(); got != 1 {
		t.Fatalf("GetJob called %d times for Open Job, want 1", got)
	}
}

func TestDocTablesVisibilityGating(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer s.Close()

		s.SelectSidebar(SidebarExplorer)
		s.SelectTab(TabResults)

		// The table groups live in the Current Query section: visible while
		// it is open, whichever section was revealed last, and not once it
		// is folded.
		if !s.docTablesVisible() {
			t.Error("docTablesVisible = false with Current Query open and the Results tab")
		}

		current := s.unified.idOf(sectionPrefix + "current")
		s.unified.onCollapse(current)

		if s.docTablesVisible() {
			t.Error("docTablesVisible = true with Current Query folded")
		}

		s.unified.onExpand(current)

		s.SelectSidebar(SidebarWorkbooks)

		if !s.docTablesVisible() {
			t.Error("docTablesVisible = false with Workbooks sidebar and unfolded groups")
		}

		s.Workbooks.restoreTableGroups([]string{"destination", "reference", "temp"})

		if s.docTablesVisible() {
			t.Error("docTablesVisible = true with all table groups folded")
		}

		s.Workbooks.resetTableFolds()

		if !s.docTablesVisible() {
			t.Error("docTablesVisible = false after resetTableFolds")
		}
	})
}

func TestSettingsTOMLReadOnlyAndClosedWindowsFallback(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[ui\nbroken = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loader, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(cfgPath))
	if err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		be := &app.FakeBackend{}
		s, err := NewShell(Options{
			Deterministic: true,
			Backend:       be,
			Queries:       be,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
			Config:        loader,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		s.ShowPreferences()
		defer objc.Msg(s.PreferencesWindow(), "orderOut:", objc.Nil)

		p := s.prefs

		// Broken TOML has ReadOnly != "" (list disabled) but Unwritable == false
		// so the user can edit and repair it in TOML view.
		if p.view.ReadOnly == "" {
			t.Fatal("expected ReadOnly message for broken TOML")
		}
		if p.view.Unwritable {
			t.Fatal("broken TOML unexpectedly marked Unwritable")
		}

		p.modes.Select(settingsModeTOML)
		p.showTOML(0)
		if p.tomlReadOnly {
			t.Error("broken editable TOML locked read-only in TOML view")
		}

		// Oversized file sets Unwritable == true; refreshFromDisk and reloadTOML
		// must lock the TOML view read-only.
		big := strings.Repeat("# a\n", (bqconfig.MaxFileBytes/4)+16)
		if err := os.WriteFile(cfgPath, []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
		p.refreshFromDisk()
		if !p.view.Unwritable || !p.tomlReadOnly {
			t.Errorf("oversized file: Unwritable=%v tomlReadOnly=%v, want true, true", p.view.Unwritable, p.tomlReadOnly)
		}

		// Restoring broken-but-writable TOML and reloading unlocks TOML view.
		if err := os.WriteFile(cfgPath, []byte("[ui\nbroken = true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.reloadTOML()
		if p.view.Unwritable || p.tomlReadOnly {
			t.Errorf("after reloadTOML of writable broken TOML: Unwritable=%v tomlReadOnly=%v, want false, false", p.view.Unwritable, p.tomlReadOnly)
		}

		// Closing all editor windows leaves a.Main() == nil; prefsWindow helpers
		// must fall back to p.s without panicking.
		prevWindows, prevLast := s.windows, s.last
		s.windows = nil
		s.last = nil
		defer func() {
			s.windows = prevWindows
			s.last = prevLast
		}()

		if s.Main() != nil {
			t.Fatal("expected Main() == nil when all windows removed")
		}
		if got := p.shell(); got != s {
			t.Fatalf("p.shell() = %p, want fallback %p", got, s)
		}
		p.followOpenQuery()
		_, _ = p.env(0)
		p.shell().StopComposeAgents()
	})
}

func TestChildPathPropagationToLSPAndCompose(t *testing.T) {
	got := appendChildPathDirs([]string{"/custom/bin", ""}, "/custom/bin:relative/dir:/opt/homebrew/bin:/usr/local/bin:/opt/homebrew/bin")
	want := []string{"/custom/bin", "/opt/homebrew/bin", "/usr/local/bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("appendChildPathDirs = %v, want %v", got, want)
	}

	binDir := t.TempDir()
	fakeGcloud := filepath.Join(binDir, "gcloud")
	if err := os.WriteFile(fakeGcloud, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var curPath atomic.Pointer[string]
	empty := ""
	curPath.Store(&empty)

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte("[ui.compose]\npath = [\"/explicit/bin\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loader, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(cfgPath))
	if err != nil {
		t.Fatal(err)
	}

	onMain(t, func() {
		be := &app.FakeBackend{}
		s, err := NewShell(Options{
			Deterministic: true,
			Backend:       be,
			Queries:       be,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
			Config:        loader,
			ChildPath:     func() string { return *curPath.Load() },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		if s.Editor.Configured().GcloudPath != "" {
			t.Fatalf("initial GcloudPath = %q, want empty", s.Editor.Configured().GcloudPath)
		}

		updated := binDir + string(os.PathListSeparator) + "/opt/extra/bin"
		curPath.Store(&updated)
		s.RefreshChildPath()

		if got := s.Editor.Configured().GcloudPath; got != fakeGcloud {
			t.Errorf("after RefreshChildPath GcloudPath = %q, want %q", got, fakeGcloud)
		}

		composePath := s.compose.Settings().Path
		if !slices.Contains(composePath, "/explicit/bin") || !slices.Contains(composePath, binDir) || !slices.Contains(composePath, "/opt/extra/bin") {
			t.Errorf("compose Settings.Path = %v, want /explicit/bin, %s, /opt/extra/bin", composePath, binDir)
		}
	})
}
