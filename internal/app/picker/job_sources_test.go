package picker

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	"google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

type pickerJobPage struct {
	app.JobsBackend
	page bq.JobPage
}

func (p pickerJobPage) ListJobs(context.Context, bq.JobFilter) (*bq.JobPage, error) {
	return &p.page, nil
}

func TestJobSourcesUseMatchedSQL(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	ref := bq.JobRef{Project: "synthetic", Location: "synthetic", JobID: "query"}
	full := strings.Repeat("x", store.MaxRunTextBytes-5) + "tokenSuffix"
	local := "SELECT 42"
	listed := bq.JobRef{Project: ref.Project, Location: ref.Location, JobID: "listed-without-sql"}
	stored := "SELECT 17"
	noSQLRef := bq.JobRef{Project: ref.Project, Location: ref.Location, JobID: "load-job"}
	for _, r := range []store.Run{
		{JobID: ref.JobID, Location: ref.Location, Project: ref.Project, SQL: full},
		{SQL: local, Error: "synthetic validation failure"},
		{JobID: listed.JobID, Location: listed.Location, Project: listed.Project, SQL: stored},
	} {
		if rerr := db.RecordRun(t.Context(), r); rerr != nil {
			t.Fatal(rerr)
		}
	}
	api := pickerJobPage{page: bq.JobPage{NextPageToken: "next", Jobs: []*bigquery.JobListJobs{
		{
			JobReference:  &bigquery.JobReference{ProjectId: ref.Project, Location: ref.Location, JobId: ref.JobID},
			Configuration: &bigquery.JobConfiguration{JobType: "QUERY", Query: &bigquery.JobConfigurationQuery{Query: full}},
		},
		{
			JobReference:  &bigquery.JobReference{ProjectId: noSQLRef.Project, Location: noSQLRef.Location, JobId: noSQLRef.JobID},
			Configuration: &bigquery.JobConfiguration{JobType: "LOAD"},
		},
	}}}
	updates := make(chan Update, 32)
	s := New(Options{Workspace: ws, Filter: bq.JobFilter{Project: ref.Project}, Jobs: api, Loaded: []app.JobRow{{SQL: "unidentified"}, {Ref: listed, User: "synthetic-list-user"}}}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })
	search := func(q Request) Update {
		t.Helper()
		g := s.Search(q)
		timeout := time.After(5 * time.Second)
		for {
			select {
			case u := <-updates:
				if u.Generation == g && u.Done {
					return u
				}
			case <-timeout:
				t.Fatal("job search timed out")
			}
		}
	}
	for _, tc := range []struct {
		request  Request
		text     string
		openKind OpenKind
	}{
		{Request{Mode: SQL, Sources: Jobs, Prompt: "tokenSuffix"}, full, OpenJob},
		{Request{Mode: Metadata, Sources: Jobs, Prompt: "validation failure"}, local, OpenJobSQL},
		{Request{Mode: Metadata, Sources: Jobs, Prompt: "synthetic-list-user"}, stored, OpenJob},
		{Request{Mode: Names, Sources: Jobs, Prompt: "load-job"}, "", OpenInspectJob},
	} {
		u := search(tc.request)
		if len(u.Hits) != 1 {
			t.Fatalf("prompt %q got %d hits (%+v)", tc.request.Prompt, len(u.Hits), u.Hits)
		}
		text, terr := s.Text(t.Context(), u.Hits[0])
		if terr != nil || text != tc.text {
			t.Fatalf("prompt %q opened %d SQL bytes, expected %d (%v)", tc.request.Prompt, len(text), len(tc.text), terr)
		}
		act, rerr := s.ResolveOpen(t.Context(), u.Hits[0])
		if rerr != nil || act.Kind != tc.openKind || act.Text != tc.text {
			t.Fatalf("prompt %q ResolveOpen = %+v (%v), want kind %d", tc.request.Prompt, act, rerr, tc.openKind)
		}
	}

	// S8: local run under MaxRunTextBytes-3 resolves Text immediately without waiting for slow remote ListJobs.
	rd, err := db.OpenPickerReader(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	listedRunID, err := rd.JobRunID(t.Context(), listed.Project, listed.Location, listed.JobID)
	_ = rd.Close()
	if err != nil || listedRunID == 0 {
		t.Fatalf("JobRunID: %d %v", listedRunID, err)
	}
	slowAPI := &waitingJobs{seen: make(chan bq.JobFilter, 1), stopped: make(chan struct{})}
	s2 := New(Options{Workspace: ws, Filter: bq.JobFilter{Project: ref.Project}, Jobs: slowAPI}, func(Update) {})
	t.Cleanup(func() { s2.Close(); <-s2.Done() })
	shortHit := Hit{Key: Key{Source: Jobs, Project: listed.Project, Dataset: listed.Location, Name: listed.JobID}, RunID: listedRunID}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	text, err := s2.Text(ctx, shortHit)
	if err != nil || text != stored {
		t.Fatalf("S8 short local run waited on remote or failed: %q %v", text, err)
	}
}

func TestMatchingUsesEditorLinesAndUnicodeNames(t *testing.T) {
	for _, prompt := range []string{"ς", "ςection"} {
		m, err := compile(Request{Mode: Names, Prompt: prompt})
		if err != nil || m.nameScore("Σection") == 0 {
			t.Fatalf("name %q did not match: %v", prompt, err)
		}
	}
	m, err := compile(Request{Mode: SQL, Regex: true, Prompt: "marker$"})
	if err != nil {
		t.Fatal(err)
	}
	h, found := m.contentMatch(t.Context(), "first\r\n🦉marker\r\n", Hit{Field: SQLField})
	if !found || h.Line != 2 || h.Column != 3 || h.Start != 4 || h.End != 10 || h.Excerpt != "🦉marker" {
		t.Fatalf("CRLF match %+v, found %t", h, found)
	}
	if _, ok := m.contentMatch(t.Context(), "marker\r", Hit{}); ok {
		t.Fatal("treated a standalone carriage return as CRLF")
	}
}

func TestMetadataContinuationKeepsOwner(t *testing.T) {
	table := &catalog.TableMeta{Schema: []catalog.ColumnMeta{{Name: "nested", Fields: []catalog.ColumnMeta{{Name: "leaf", Description: "A heading\nsecond  line\nthird"}}}}}
	projection, ok := projectTable(table, 4096)
	if !ok {
		t.Fatal("projection exceeded limit")
	}
	if _, fits := projectTable(table, len(projection.fields)-1); fits {
		t.Fatal("continuation prefix did not count towards projection limit")
	}
	m, err := compile(Request{Mode: Metadata, Prompt: "second  line"})
	if err != nil {
		t.Fatal(err)
	}
	h, ok := m.contentMatch(t.Context(), projection.fields, Hit{Field: MetadataField, Key: Key{Source: Catalog}})
	if !ok || h.MetadataPath != "nested.leaf" {
		t.Fatalf("continuation owner %q, matched %t", h.MetadataPath, ok)
	}
}

// TestJobsFollowProjectQualifier checks that p: filters jobs by their
// project, leaves the job matcher the bare words, and that ds: and tb:,
// which name catalog objects, drop jobs. The grep modes read the prompt
// literally, so p: there filters nothing and matches no job.
func TestJobsFollowProjectQualifier(t *testing.T) {
	alpha := bq.JobRef{Project: "alpha-proj", Location: "US", JobID: "job_orders_a"}
	beta := bq.JobRef{Project: "beta-proj", Location: "US", JobID: "job_orders_b"}
	updates := make(chan Update, 32)
	s := New(Options{Loaded: []app.JobRow{{Ref: alpha, SQL: "SELECT 1"}, {Ref: beta, SQL: "SELECT 2"}}}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	for _, tc := range []struct {
		prompt string
		mode   Mode
		want   []string
	}{
		{"p:alpha", All, []string{"job_orders_a"}},
		{"p:alpha orders", Names, []string{"job_orders_a"}},
		{"-p:alpha orders", All, []string{"job_orders_b"}},
		{"p:ALPHA q:select", All, []string{"job_orders_a"}},
		{"p:alpha nomatch", All, nil},
		{"p:alpha", Metadata, nil},
		{"orders", Names, []string{"job_orders_a", "job_orders_b"}},
		{"ds:sales orders", All, nil},
		{"tb:orders", All, nil},
		{"-tb:x orders", Names, []string{"job_orders_a", "job_orders_b"}},
	} {
		u := runSessionSearch(t, s, updates, Request{Prompt: tc.prompt, Mode: tc.mode, Sources: Jobs | Catalog})
		var got []string
		for _, h := range u.Hits {
			if h.Key.Source == Jobs && !slices.Contains(got, h.Key.Name) {
				got = append(got, h.Key.Name)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q (mode %d): jobs %v, want %v", tc.prompt, tc.mode, got, tc.want)
		}
	}
}
