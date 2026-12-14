package picker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/search"
	"github.com/paulourio/bqui/internal/store"
)

func TestParseGrammarPrefixesAndExclusions(t *testing.T) {
	rest, g := parseGrammar("Orders job:AB1 -user:ann q:\"Group By\" w:fin l:env -j: -w: -q: -p: -ds: -tb: tb:daily j: past:1d")
	if !strings.HasPrefix(rest, "Orders ") || !strings.HasSuffix(rest, " tb:daily") {
		t.Fatalf("rest = %q", rest)
	}

	// The catalog reads the bare words and its own qualifiers; the job and
	// file matchers read the bare words alone.
	if got := search.Parse(rest, Grammar).Terms(); !slices.Equal(got, []search.Term{{Text: "orders"}, {Field: "l", Text: "env"}, {Field: "tb", Text: "daily"}}) {
		t.Errorf("rest terms = %+v", got)
	}

	if g.barePrompt != "Orders" {
		t.Errorf("bare prompt = %q", g.barePrompt)
	}

	if !slices.Equal(g.sql, []search.Term{{Field: "q", Text: "group by"}}) ||
		!g.dropProjects || !g.dropDatasets || !g.dropLeaves || !g.dropJobs || !g.dropQueries || !g.noSQL {
		t.Errorf("grammar = %+v", g)
	}

	r := g.apply(Request{Prompt: "x", Mode: All, Sources: AllSources}, rest)
	if g.window() != (search.Window{Since: 24 * time.Hour}) {
		t.Errorf("window = %+v", g.window())
	}

	var files []string
	for _, term := range g.files.Terms() {
		files = append(files, term.Field)
	}

	if !slices.Equal(files, []string{"j", "u", "w", "l", "tb", "past"}) {
		t.Errorf("file terms = %v", files)
	}

	// j: and tb: describe no common kind, so nothing is left; -j: and -w:
	// would drop the rest anyway.
	if r.Sources != 0 {
		t.Errorf("sources = %v", r.Sources)
	}

	// A prompt without Telescope's own terms passes through untouched.
	for _, p := range []string{"  Orders  ", "tb:Daily ds:sales", `"a b" -c`, "id:x sql:y", "l:env=prod"} {
		if rest, g := parseGrammar(p); rest != p || g.greps() {
			t.Errorf("parseGrammar(%q) = %q %+v", p, rest, g)
		}
	}
}

// TestTelescopeSourceNarrowing checks decision 2: a positive qualifier keeps
// only the sources that list what it describes, a negated one keeps them
// all, and one that none of the checked sources can use is left out with a
// note.
func TestTelescopeSourceNarrowing(t *testing.T) {
	tests := []struct {
		prompt  string
		sources Source
		want    Source
		note    string
	}{
		{"state:error", AllSources, Jobs, ""},
		{"l:x", AllSources, Catalog | Queries | Jobs, ""},
		{"-l:x", AllSources, AllSources, ""},
		{"w:fin", AllSources, Queries | Snapshots, ""},
		{"-state:x", AllSources, AllSources, ""},
		{"p:prod", AllSources, Catalog | Jobs, ""},
		{"ds:x", Catalog | Jobs, Catalog, ""},
		{"w:fin orders", Jobs, Jobs, "w: doesn't apply to jobs"},
		{"state:x orders", Catalog | Queries, Catalog | Queries, "state: doesn't apply to the catalog or queries"},
		{"past:1d", Catalog | Jobs, Catalog | Jobs, ""},
		{"past:1d", Jobs, Jobs, ""},
		// Qualifiers that describe no common kind say so.
		{"ds:sales state:error", Catalog | Jobs, 0, "ds: and state: never match the same item"},
		{"ds:sales state:error -j:x w:a", AllSources, 0, "ds:, state: and w: never match the same item"},
		{"ds:sales -state:error", Catalog | Jobs, Catalog, ""},
	}
	for _, tc := range tests {
		rest, g := parseGrammar(tc.prompt)
		r := g.apply(Request{Prompt: tc.prompt, Mode: All, Sources: tc.sources}, rest)
		if r.Sources != tc.want || g.note() != tc.note {
			t.Errorf("%q over %v: sources %v note %q, want %v %q", tc.prompt, tc.sources, r.Sources, g.note(), tc.want, tc.note)
		}
	}
}

func TestTelescopeHelp(t *testing.T) {
	help := Help()
	for _, want := range []string{
		"p:", "ds:", "tb:", "j: or job:", "u: or user:", "q:", "w:", "l: or label:", "state:", "past:", "between:",
		"-word hides", "-j: or -w: with no value", "-q: skips",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("Telescope help lacks %q:\n%s", want, help)
		}
	}

	if strings.Contains(help, "Not used here") {
		t.Errorf("Telescope help skips a prefix:\n%s", help)
	}
}

func grammarJobRows() []app.JobRow {
	return []app.JobRow{
		{Ref: bq.JobRef{Project: "synthetic", Location: "US", JobID: "bquxjob_alpha1"}, User: "ann@example.com", State: "done", Type: "QUERY", SQL: "SELECT 1 FROM orders GROUP BY 1"},
		{Ref: bq.JobRef{Project: "synthetic", Location: "US", JobID: "bquxjob_beta2"}, User: "bob@example.com", State: "done", Type: "QUERY", SQL: "SELECT São FROM clients"},
		{Ref: bq.JobRef{Project: "synthetic", Location: "US", JobID: "bquxjob_gamma3"}, User: "ann@example.com", State: "error", Type: "LOAD"},
	}
}

func hitNames(u Update, source Source) []string {
	var out []string
	for _, h := range u.Hits {
		if h.Key.Source == source {
			out = append(out, h.Key.Name)
		}
	}
	slices.Sort(out)
	return out
}

func TestTelescopeJobPrefixes(t *testing.T) {
	updates := make(chan Update, 64)
	s := New(Options{Loaded: grammarJobRows()}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	tests := []struct {
		prompt string
		mode   Mode
		want   []string
	}{
		{"j:alpha", Names, []string{"bquxjob_alpha1"}},
		{"job:ALPHA", Names, []string{"bquxjob_alpha1"}},
		{"j:bquxjob", All, []string{"bquxjob_alpha1", "bquxjob_beta2", "bquxjob_gamma3"}},
		{"j:bquxjob -j:beta", Names, []string{"bquxjob_alpha1", "bquxjob_gamma3"}},
		{"u:ann", All, []string{"bquxjob_alpha1", "bquxjob_gamma3"}},
		{"user:bob", Names, []string{"bquxjob_beta2"}},
		{"-user:ann", Names, []string{"bquxjob_beta2"}},
		{"u:ann j:gamma", Names, []string{"bquxjob_gamma3"}},
		// q: greps job SQL, ignoring accents.
		{`q:"group by"`, All, []string{"bquxjob_alpha1"}},
		{"q:sao", All, []string{"bquxjob_beta2"}},
		{"q:select -q:orders", All, []string{"bquxjob_beta2"}},
		{"q:select clients", All, []string{"bquxjob_beta2"}},
		{"j:beta q:select", Names, []string{"bquxjob_beta2"}},
		// -j: drops jobs; -q: skips SQL bodies.
		{"bquxjob -j:", All, nil},
		{"orders", SQL, []string{"bquxjob_alpha1"}},
		{"orders -q:", SQL, nil},
		{"alpha -q:", All, []string{"bquxjob_alpha1"}},
		// A dropped prefix stays text: "id:alpha" names no job.
		{"id:alpha", Names, nil},
		// An empty qualifier being typed adds nothing.
		{"alpha j:", Names, []string{"bquxjob_alpha1"}},
	}
	for _, tc := range tests {
		u := runSessionSearch(t, s, updates, Request{Prompt: tc.prompt, Mode: tc.mode, Sources: AllSources})
		if got := hitNames(u, Jobs); !slices.Equal(got, tc.want) {
			t.Errorf("%q (mode %d) jobs = %v, want %v", tc.prompt, tc.mode, got, tc.want)
		}
	}
}

func TestTelescopeQueryPrefixes(t *testing.T) {
	f := newLibraryFixture(t)
	lib := f.workspace.Library()
	for _, b := range []struct{ book, name, body string }{
		{"finance", "revenue", "SELECT amount FROM ledger GROUP BY region"},
		{"marketing", "campaigns", "SELECT clicks FROM ads"},
	} {
		wb, err := lib.CreateWorkbook(b.book, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(wb.Path, b.name+".sql"), []byte(b.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.workspace.Edited("SELECT 'open tab' FROM ledger", 1, 1)

	base := func(names []string) []string {
		// Query keys are paths: compare their base names.
		out := make([]string, 0, len(names))
		for _, n := range names {
			out = append(out, strings.TrimSuffix(filepath.Base(n), ".sql"))
		}
		return out
	}
	open, _ := f.workspace.CurrentQuery()
	openName := strings.TrimSuffix(filepath.Base(open.Path), ".sql")

	tests := []struct {
		prompt string
		want   []string
	}{
		{"w:finance", []string{"revenue"}},
		{"w:FIN rev", []string{"revenue"}},
		{"w:market -w:finance", []string{"campaigns"}},
		{`q:"group by"`, []string{"revenue"}},
		{"q:ledger", []string{"revenue", openName}},
		{"q:ledger w:finance", []string{"revenue"}},
		{"q:from -q:ledger", []string{"campaigns"}},
		{"revenue -w:", nil},
		{"campaigns -q:", []string{"campaigns"}},
	}
	for _, tc := range tests {
		u := f.search(t, Request{Prompt: tc.prompt, Mode: All, Sources: Queries | Jobs})
		got := base(hitNames(u, Queries))
		slices.Sort(got)
		got = slices.Compact(got)
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q queries = %v, want %v (%s)", tc.prompt, got, want, u.Note)
		}
	}
}

func TestTelescopeCatalogKindExclusions(t *testing.T) {
	entries := []app.ExplorerEntry{
		{Info: app.ObjectInfo{Kind: app.KindProject, Project: "sales-prod"}},
		{Info: app.ObjectInfo{Kind: app.KindDataset, Project: "sales-prod", Dataset: "sales_raw"}},
		{Info: app.ObjectInfo{Kind: app.KindTable, Project: "sales-prod", Dataset: "sales_raw", Name: "sales_orders", TableType: "TABLE"}},
	}
	updates := make(chan Update, 64)
	s := New(Options{Explorer: app.ExplorerSnapshot{Objects: entries}}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })

	kinds := func(u Update) []catalog.SearchObjectKind {
		var out []catalog.SearchObjectKind
		for _, h := range u.Hits {
			if h.Key.Source == Catalog {
				out = append(out, h.Key.Kind)
			}
		}
		slices.Sort(out)
		return out
	}
	all := []catalog.SearchObjectKind{catalog.SearchKindDataset, catalog.SearchKindProject, catalog.SearchKindTable}
	slices.Sort(all)

	tests := []struct {
		prompt string
		want   []catalog.SearchObjectKind
	}{
		{"sales", all},
		{"sales -p:", []catalog.SearchObjectKind{catalog.SearchKindDataset, catalog.SearchKindTable}},
		{"sales -ds:", []catalog.SearchObjectKind{catalog.SearchKindProject, catalog.SearchKindTable}},
		{"sales -tb:", []catalog.SearchObjectKind{catalog.SearchKindDataset, catalog.SearchKindProject}},
		{"sales -p: -ds: -tb:", nil},
	}
	for _, tc := range tests {
		u := runSessionSearch(t, s, updates, Request{Prompt: tc.prompt, Mode: Names, Sources: Catalog})
		got := kinds(u)
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%q kinds = %v, want %v", tc.prompt, got, want)
		}
	}

	// j:, w: and windows rule the catalog out.
	for _, p := range []string{"sales j:x", "sales w:x", "q:sales", "sales past:1d"} {
		if u := runSessionSearch(t, s, updates, Request{Prompt: p, Mode: All, Sources: AllSources}); len(kinds(u)) != 0 {
			t.Errorf("%q kept catalog hits %v", p, kinds(u))
		}
	}
}

func TestHighlightSpans(t *testing.T) {
	cut := func(text string, spans []ByteSpan) []string {
		var out []string
		for _, s := range spans {
			out = append(out, text[s.Start:s.End])
		}
		return out
	}

	tests := []struct {
		name string
		r    Request
		text string
		want []string
	}{
		{"ascii", Request{Prompt: "ORD"}, "orders_daily_orders", []string{"ord", "ord"}},
		{"accent in text", Request{Prompt: "cartao"}, "descrição do cartão", []string{"cartão"}},
		{"accent in prompt", Request{Prompt: "ção"}, "descricao do cartao", []string{"cao"}},
		{"nfd", Request{Prompt: "nao"}, "na\u0303o sim", []string{"na\u0303o"}},
		{"qualifier value", Request{Prompt: "j:beta2"}, "bquxjob_beta2", []string{"beta2"}},
		{"tb value", Request{Prompt: "ds:sales tb:daily"}, "sales_daily", []string{"sales", "daily"}},
		{"several terms", Request{Prompt: `orders "per day"`}, "orders per day", []string{"orders", "per day"}},
		{"overlap merges", Request{Prompt: "abc bcd"}, "xabcdx", []string{"abcd"}},
		{"touching merges", Request{Prompt: "ab cd"}, "abcd", []string{"abcd"}},
		{"negated bolds nothing", Request{Prompt: "-orders"}, "orders", nil},
		{"negated beside positive", Request{Prompt: "day -orders"}, "orders day", []string{"day"}},
		{"empty prompt", Request{}, "orders", nil},
		{"regex", Request{Prompt: "o.d", Mode: SQL, Regex: true}, "orders", []string{"ord"}},
		{"empty regex match", Request{Prompt: "x*", Mode: SQL, Regex: true}, "axxb", []string{"xx"}},
		{"emoji", Request{Prompt: "café"}, "🦉 cafe", []string{"cafe"}},
	}
	for _, tc := range tests {
		got := cut(tc.text, NewHighlighter(tc.r).Spans(tc.text))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: spans of %q in %q = %q, want %q", tc.name, tc.r.Prompt, tc.text, got, tc.want)
		}
	}

	// The span cap: just under it every match shows, across it the rest
	// stays plain.
	h := NewHighlighter(Request{Prompt: "x"})
	under := strings.Repeat("x-", MaxHighlightSpans)
	if n := len(h.Spans(under)); n != MaxHighlightSpans {
		t.Errorf("%d matches under the cap gave %d spans", MaxHighlightSpans, n)
	}
	if n := len(h.Spans(under + strings.Repeat("x-", 10))); n != MaxHighlightSpans {
		t.Errorf("past the cap: %d spans, want %d", n, MaxHighlightSpans)
	}

	// The scan cap: a match inside the first MaxHighlightBytes bolds, one
	// past it does not.
	long := strings.Repeat("-", MaxHighlightBytes-3) + "abc" + strings.Repeat("-", 10) + "abc"
	spans := NewHighlighter(Request{Prompt: "abc"}).Spans(long)
	if len(spans) != 1 || spans[0].End != MaxHighlightBytes {
		t.Errorf("scan cap spans = %+v", spans)
	}
	if spans := NewHighlighter(Request{Prompt: "abc"}).Spans(strings.Repeat("-", MaxHighlightBytes-2) + "abc"); len(spans) != 0 {
		t.Errorf("a match across the scan cap bolded: %+v", spans)
	}

	// The term cap.
	many := make([]string, MaxHighlightTerms+2)
	for i := range many {
		many[i] = string(rune('a' + i))
	}
	if n := len(NewHighlighter(Request{Prompt: strings.Join(many, " ")}).terms); n != MaxHighlightTerms {
		t.Errorf("term cap: %d terms", n)
	}

	// Cuts splits the text around the spans.
	text := "sales_daily"
	cuts := Cuts(text, NewHighlighter(Request{Prompt: "daily"}).Spans(text))
	if !slices.Equal(cuts, []Cut{{Text: "sales_"}, {Text: "daily", Bold: true}}) {
		t.Errorf("cuts = %+v", cuts)
	}
	if Cuts(text, nil) != nil {
		t.Error("cuts without spans")
	}
}

// TestGrepSQLKeepsQueryText: Grep SQL searches the typed text as is: a
// regex with "u:" still searches queries, and a literal "-1" is
// highlighted rather than read as a negated term.
func TestGrepSQLKeepsQueryText(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	libDir := filepath.Join(dir, "queries")
	if err = os.MkdirAll(libDir, 0o700); err != nil {
		t.Fatal(err)
	}
	qPath := filepath.Join(libDir, "audit.sql")
	sqlBody := "-- u:alice@example.com\nSELECT -1 AS sentinel FROM t\n"
	if err = os.WriteFile(qPath, []byte(sqlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := store.OpenFolder(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lib.Close()
	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Flush() }()

	// 1. User chooses Grep SQL + Regex and searches for `u:[a-z]+@example\.com`
	u := runSyncSessionSearch(t, Options{Workspace: ws}, Request{
		Prompt:  `u:[a-z]+@example\.com`,
		Mode:    SQL,
		Sources: Queries,
		Regex:   true,
	})
	if len(u.Hits) == 0 {
		t.Errorf("Grep SQL + Regex for %q returned 0 hits on %q because parseGrammar stripped u: and disabled Queries source!",
			`u:[a-z]+@example\.com`, sqlBody)
	}

	// 2. User chooses literal Grep SQL for `SELECT -1` and checks highlighted spans.
	req := Request{Prompt: "SELECT -1", Mode: SQL, Sources: Queries, Regex: false}
	uLit := runSyncSessionSearch(t, Options{Workspace: ws}, req)
	if len(uLit.Hits) != 1 {
		t.Fatalf("expected 1 literal SQL hit, got %d", len(uLit.Hits))
	}
	hl := NewHighlighter(req)
	cell := uLit.Hits[0].Cells().Match
	spans := hl.Spans(cell)
	var bolded []string
	for _, s := range spans {
		bolded = append(bolded, cell[s.Start:s.End])
	}
	t.Logf("cell=%q bolded=%q", cell, bolded)
	if !slices.Contains(bolded, "SELECT -1") {
		t.Errorf("Grep SQL highlighter failed to highlight literal %q in %q; bolded=%q (treated -1 as negated grammar term)",
			"SELECT -1", cell, bolded)
	}
}
