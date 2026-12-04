//go:build darwin

package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/editor"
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

func TestOpenJobDocSharesSingleGetJobRPC(t *testing.T) {
	be := &countingJobsBackend{}

	var s *Shell

	onMain(t, func() {
		var err error
		s, err = NewShell(Options{
			Deterministic: true,
			Backend:       be,
			Queries:       be,
			Jobs:          be,
			SpillDir:      t.TempDir(),
			Settings:      &store.Settings{BillingProject: app.FakeProject},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Cleanup(func() { onMain(t, s.Close) })

	onMain(t, func() {
		s.OpenJobDoc(app.JobRow{
			Ref:  bq.JobRef{Project: app.FakeProject, JobID: "job-shared-1", Location: "US"},
			Type: "QUERY",
			SQL:  "SELECT 1",
		})
	})

	if !waitFor(5*time.Second, func() bool { return be.getJobCalls.Load() >= 1 }) {
		t.Fatal("GetJob was not called")
	}

	time.Sleep(100 * time.Millisecond)

	if got := be.getJobCalls.Load(); got != 1 {
		t.Fatalf("GetJob called %d times for OpenJobDoc, want 1", got)
	}
}

func TestDocTablesVisibilityGating(t *testing.T) {
	onMain(t, func() {
		s := newTablesShell(t)
		defer s.Close()

		s.SelectSidebar(SidebarExplorer)
		s.SelectTab(TabResults)

		if s.docTablesVisible() {
			t.Error("docTablesVisible = true with Explorer sidebar and Results tab")
		}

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
