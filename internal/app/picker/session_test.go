package picker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/store"
)

func TestSearchAcrossSources(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib, err := store.OpenLibrary(dir, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })
	q, ok := w.CurrentQuery()
	if !ok {
		t.Fatal("missing fixture query")
	}
	id := w.FileID()
	w.Edited("SELECT\n  '🦉needle.value'", 2, 1)
	_, err = db.AddSnapshot(t.Context(), id, store.SnapshotSave, "SELECT 'needle.value' AS archived", time.Now(), store.DefaultSnapshotLimits)
	if err != nil {
		t.Fatal(err)
	}
	ref := bq.JobRef{Project: "synthetic-project", Location: "test", JobID: "synthetic-job"}
	row := app.JobRow{Ref: ref, SQL: "SELECT 'needle.value'", Type: "QUERY"}
	err = db.RecordRun(t.Context(), store.Run{JobID: ref.JobID, Location: ref.Location, Project: ref.Project, SQL: row.SQL, Started: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	updates := make(chan Update, 64)
	session := New(Options{Workspace: w, Loaded: []app.JobRow{row}}, func(u Update) { updates <- u })
	t.Cleanup(func() {
		session.Close()
		select {
		case <-session.Done():
		case <-time.After(5 * time.Second):
			t.Error("workers survived close")
		}
	})
	search := func(r Request) Update {
		t.Helper()
		gen := session.Search(r)
		deadline := time.After(5 * time.Second)
		for {
			select {
			case u := <-updates:
				if u.Generation == gen && u.Done {
					return u
				}
			case <-deadline:
				t.Fatal("timed out waiting for results")
			}
		}
	}
	got := search(Request{Mode: SQL, Sources: AllSources, Prompt: "needle.value"})
	if len(got.Hits) != 3 {
		t.Fatalf("hits: %+v", got)
	}
	for _, h := range got.Hits {
		if h.Key.Source == Queries && (h.Path != q.Path || h.Key.FileID != "" || h.FileID != id || h.Line != 2 || h.Column != 6 || h.Start != 7) {
			t.Fatalf("editor hit: %+v", h)
		}
		if h.Key.Source == Snapshots {
			text, e := session.Text(t.Context(), h)
			if e != nil || !strings.Contains(text, "archived") {
				t.Fatalf("snapshot %q %v", text, e)
			}
			limits := store.DefaultSnapshotLimits
			limits.Keep = 1
			if _, e = db.AddSnapshot(t.Context(), id, store.SnapshotSave, "SELECT 2", time.Now(), limits); e != nil {
				t.Fatal(e)
			}
			if _, e = session.Text(t.Context(), h); !errors.Is(e, store.ErrSnapshotGone) {
				t.Fatalf("evicted snapshot returned %v", e)
			}
		}
	}
	gone := search(Request{Mode: SQL, Sources: Snapshots, Prompt: "needleXvalue"})
	if len(gone.Hits) != 0 {
		t.Fatal(gone)
	}
	invalid := search(Request{Mode: SQL, Sources: Queries, Prompt: "[", Regex: true})
	if invalid.Note == "" {
		t.Fatal("invalid regex accepted")
	}
	for _, p := range []string{"s", "sy", "syn", "zzzz"} {
		session.Search(Request{Mode: Names, Sources: Jobs, Prompt: p})
	}
	last := search(Request{Mode: Names, Sources: Jobs, Prompt: "syjb"})
	if len(last.Hits) != 1 || last.Hits[0].Key.Job() != ref {
		t.Fatalf("latest search: %+v", last)
	}
}

func TestHeapAndJobTieBreak(t *testing.T) {
	r := newRanked()
	for i := range resultLimit + 9 {
		h := Hit{Key: Key{Source: Queries, Name: strconv.Itoa(i)}, Score: i}
		r.offer(h)
	}
	r.offer(Hit{Key: Key{Source: Queries, Name: "99"}, Score: 999})
	hits := r.sorted()
	if len(hits) != resultLimit || hits[0].Score != 999 || hits[len(hits)-1].Score != 9 {
		t.Fatal(hits)
	}

	// Remote full-SQL job hit (RunID==0) replaces local truncated hit (RunID!=0)
	// on equal score while preserving RunID.
	jr := newRanked()
	jk := Key{Source: Jobs, Project: "p", Dataset: "US", Name: "job1"}
	jr.offer(Hit{Key: jk, Title: "job1", Score: 2000, Field: SQLField, Excerpt: "local", RunID: 7})
	jr.offer(Hit{Key: jk, Title: "job1", Score: 2000, Field: SQLField, Excerpt: "remote", RunID: 0})
	jh := jr.sorted()
	if len(jh) != 1 || jh[0].Excerpt != "remote" || jh[0].RunID != 7 {
		t.Fatalf("job tie-break: %+v", jh)
	}
}

func TestMetadataProjectionBoundAndOmittedDescription(t *testing.T) {
	m := &catalog.TableMeta{Schema: []catalog.ColumnMeta{{Name: "nest", Fields: []catalog.ColumnMeta{{Name: "leaf", Type: "STRING"}}}}}
	full, ok := projectTable(m, 4096)
	if !ok || !strings.Contains(full.fields, "nest.leaf") {
		t.Fatal(full)
	}
	if strings.Contains(full.fields, "description") {
		t.Fatalf("C3: emitted empty description: %q", full.fields)
	}
	if _, ok = projectTable(m, len(full.fields)); !ok {
		t.Fatal("rejected exact size")
	}
	if _, ok = projectTable(m, len(full.fields)-1); ok {
		t.Fatal("accepted oversized projection")
	}

	withDesc := &catalog.TableMeta{FriendlyName: "Friendly", Description: "Desc"}
	proj, ok := projectTable(withDesc, 4096)
	if !ok || !strings.Contains(proj.fields, "description  Friendly Desc\n") {
		t.Fatalf("expected description line, got %q (ok=%t)", proj.fields, ok)
	}
}

func TestCompilePromptLimit(t *testing.T) {
	if _, err := compile(Request{Prompt: strings.Repeat("a", 1024), Mode: SQL}); err != nil {
		t.Fatalf("1024-byte prompt rejected: %v", err)
	}
	if _, err := compile(Request{Prompt: strings.Repeat("a", 1025), Mode: SQL}); err == nil {
		t.Fatal("1025-byte prompt accepted")
	}
}

func TestWriteFieldsDepthLimit(t *testing.T) {
	makeNested := func(maxDepth int) []catalog.ColumnMeta {
		cols := []catalog.ColumnMeta{{Name: "leaf", Type: "STRING"}}
		for d := maxDepth; d > 0; d-- {
			cols = []catalog.ColumnMeta{{Name: fmt.Sprintf("l%d", d), Fields: cols}}
		}
		return cols
	}
	if _, ok := projectTable(&catalog.TableMeta{Schema: makeNested(64)}, 1<<20); !ok {
		t.Fatal("depth 64 rejected")
	}
	if _, ok := projectTable(&catalog.TableMeta{Schema: makeNested(65)}, 1<<20); ok {
		t.Fatal("depth 65 accepted")
	}
}

func TestNameScoreCamelCase(t *testing.T) {
	m, err := compile(Request{Prompt: "gUN", Mode: Names})
	if err != nil {
		t.Fatal(err)
	}
	camel := m.nameScore("getUserName")
	flat := m.nameScore("getusername")
	if camel <= flat {
		t.Fatalf("camelCase score %d did not beat flat %d", camel, flat)
	}
}

type waitingJobs struct {
	app.JobsBackend
	seen    chan bq.JobFilter
	stopped chan struct{}
	// once closes stopped at the first cancelled call; a later call (a
	// fetch the session's Close cancels) must not close it again.
	once sync.Once
}

func (f *waitingJobs) ListJobs(ctx context.Context, filter bq.JobFilter) (*bq.JobPage, error) {
	select {
	case f.seen <- filter:
	default:
	}
	<-ctx.Done()
	f.once.Do(func() { close(f.stopped) })
	return nil, ctx.Err()
}

func TestWindowCancellation(t *testing.T) {
	makeWindow := func() (*Session, *waitingJobs) {
		api := &waitingJobs{seen: make(chan bq.JobFilter, 2), stopped: make(chan struct{})}
		s := New(Options{Jobs: api, Filter: bq.JobFilter{Project: "synthetic", AllUsers: true}}, func(Update) {})
		s.Search(Request{Sources: Jobs, Mode: Names})
		select {
		case f := <-api.seen:
			if f.Limit != 50 || !f.AllUsers || f.Project != "synthetic" {
				t.Fatal(f)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing remote page")
		}
		t.Cleanup(s.Close)
		return s, api
	}
	one, a := makeWindow()
	two, b := makeWindow()
	for _, text := range []string{"ab", "abc", "a", "x"} {
		one.Search(Request{Prompt: text, Sources: Jobs})
	}
	one.Close()
	select {
	case <-one.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("first window did not release its workers")
	}
	select {
	case <-a.stopped:
	default:
		t.Fatal("remote fetch survived close")
	}
	select {
	case <-b.stopped:
		t.Fatal("closing first window cancelled second")
	default:
	}
	two.Close()
	<-two.Done()
}

func TestDistantQueryPreview(t *testing.T) {
	p := filepath.Join(t.TempDir(), "synthetic.sql")
	line := strings.Repeat("♥", 1<<14) + "marker"
	sql := strings.Repeat("SELECT 1\n", 2000) + line
	header := "/* bqui\nid = \"synthetic\"\n*/\n"
	if err := os.WriteFile(p, []byte(header+sql), 0o600); err != nil {
		t.Fatal(err)
	}
	_, body, _, err := store.ReadPickerQuery(p, store.MaxQueryBytes, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := compile(Request{Mode: SQL, Prompt: "marker"})
	if err != nil {
		t.Fatal(err)
	}
	h, ok := m.contentMatch(t.Context(), body, Hit{Field: SQLField})
	if !ok || h.Line != 2001 {
		t.Fatal(h)
	}
	_, fullBody, err := store.ReadQuery(p)
	if err != nil {
		t.Fatal(err)
	}
	window, err := previewMemory(t.Context(), fullBody, h)
	if err != nil || !strings.Contains(window, "marker") {
		t.Fatalf("preview missed match, %d bytes, %v", len(window), err)
	}
}

func TestPreviewUTF8Cut(t *testing.T) {
	// Place a 4-byte rune straddling byte previewBytes (8192) inside a matching line.
	prefix := strings.Repeat("a", previewBytes-2) + "🦉" + "tail"
	got, err := previewMemory(t.Context(), prefix, Hit{Line: 1, previewOffset: 0, previewLine: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("C9: previewMemory emitted replacement rune at cut: %q", got[max(0, len(got)-16):])
	}

	// Also verify previewLines trims a trailing incomplete rune on a previewBytes-sized window.
	cutBuf := strings.Repeat("b", previewBytes-2) + "🦉"[:2]
	got2, err := previewLines(t.Context(), cutBuf, Hit{Line: 1, previewLine: 1})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(got2, utf8.RuneError) {
		t.Fatalf("C9: previewLines emitted replacement rune at cut: %q", got2[max(0, len(got2)-16):])
	}
}

func TestLiteralRangesAgreeWithRegex(t *testing.T) {
	for _, text := range []string{"Kelvin vs kelvin", "ſame SAMe", "Σ σ ς", "ababaababac", "é😀é", string([]byte{255, 255, 'x'}), "aaaaaaaax"} {
		for _, query := range []string{"k", "sam", "Σ", "σ", "s", "i", "ababa", "ababac", "é😀", "\ufffd", "aaaax", "missing"} {
			m, err := compile(Request{Prompt: query, Mode: SQL})
			if err != nil {
				t.Fatal(err)
			}
			start, end := m.lineMatch(t.Context(), text)
			want := regexp.MustCompile("(?i:" + regexp.QuoteMeta(query) + ")").FindStringIndex(text)
			if want == nil {
				if start >= 0 {
					t.Fatal(query, text, start)
				}
				continue
			}
			if start != want[0] || end != want[1] {
				t.Fatalf("%q in %q: %d..%d, want %v", query, text, start, end, want)
			}
		}
	}
	// İ (U+0130, NFD 'I' + U+0307) folds to 'I', matching "i" at bytes 0..2.
	m, err := compile(Request{Prompt: "i", Mode: SQL})
	if err != nil {
		t.Fatal(err)
	}
	if start, end := m.lineMatch(t.Context(), "İ I ı i"); start != 0 || end != 2 {
		t.Fatalf(`"i" in "İ I ı i": got %d..%d, want 0..2`, start, end)
	}
}

func TestLiteralAccentFoldingAndByteSpans(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		prompt    string
		wantMatch string
		wantLine  int
		wantCol   int
	}{
		{"nfc_nao_by_ascii", "SELECT 'não' AS flag", "nao", "não", 1, 9},
		{"nfd_nao_by_ascii", "SELECT 'na\u0303o' AS flag", "nao", "na\u0303o", 1, 9},
		{"ascii_by_accented", "SELECT 'nao' AS flag", "não", "nao", 1, 9},
		{"nfd_trailing_mark_kept", "na\u0303o", "na", "na\u0303", 1, 1},
		{"desc_cao_second_line", "line 1\ndescrição do cartão", "cao", "ção", 2, 7},
		{"desc_cartao_ascii", "line 1\ndescrição do cartão", "cartao", "cartão", 2, 14},
		{"emoji_before_accent", "🦉 café", "cafe", "café", 1, 4},
		{"sao_paulo_mixed_case", "Cidade: São Paulo", "SAO PAULO", "São Paulo", 1, 9},
		{"bare_combining_mark", "a\u0301bc", "\u0301", "\u0301", 1, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := compile(Request{Prompt: tc.prompt, Mode: SQL})
			if err != nil {
				t.Fatal(err)
			}
			h, ok := m.contentMatch(t.Context(), tc.text, Hit{Field: SQLField})
			if !ok {
				t.Fatalf("prompt %q did not match %q", tc.prompt, tc.text)
			}
			lines := strings.Split(tc.text, "\n")
			gotSub := lines[h.Line-1][h.Start:h.End]
			if gotSub != tc.wantMatch || h.Line != tc.wantLine || h.Column != tc.wantCol {
				t.Fatalf("got sub=%q line=%d col=%d (start=%d end=%d), want sub=%q line=%d col=%d",
					gotSub, h.Line, h.Column, h.Start, h.End, tc.wantMatch, tc.wantLine, tc.wantCol)
			}
		})
	}

	// Bare combining mark must not match plain ASCII text.
	markMatcher, err := compile(Request{Prompt: "\u0301", Mode: SQL})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := markMatcher.contentMatch(t.Context(), "plain ascii", Hit{}); ok {
		t.Fatal("bare combining mark matched plain ASCII")
	}

	// nameScore accent-insensitivity (exact, prefix, subsequence).
	nm, err := compile(Request{Prompt: "avaliacao", Mode: Names})
	if err != nil {
		t.Fatal(err)
	}
	if score := nm.nameScore("Avaliação"); score != 10000 {
		t.Fatalf("exact accent nameScore = %d, want 10000", score)
	}
	if score := nm.nameScore("Avaliação_mensal"); score != 8000 {
		t.Fatalf("prefix accent nameScore = %d, want 8000", score)
	}
	if score := nm.nameScore("relatorio_avaliação"); score < 3000 {
		t.Fatalf("subsequence accent nameScore = %d, want >= 3000", score)
	}
	nmAcc, err := compile(Request{Prompt: "avaliação", Mode: Names})
	if err != nil {
		t.Fatal(err)
	}
	if score := nmAcc.nameScore("avaliacao"); score != 10000 {
		t.Fatalf("accented prompt on ASCII nameScore = %d, want 10000", score)
	}
}

func TestCatalogMetadataAccentFoldingAndBudget(t *testing.T) {
	tables := []*catalog.TableMeta{
		{
			Ref:          catalog.TableRef{Project: "proj", Dataset: "fin", Table: "transacoes_cartao"},
			Type:         catalog.TableTypeTable,
			FriendlyName: "Transações de Cartão",
			Description:  "Registros que não foram cancelados em São Paulo",
			Labels:       map[string]string{"regiao": "são_paulo"},
			Schema: []catalog.ColumnMeta{
				{Name: "valor_liquido", Type: "NUMERIC", Description: "Valor líquido após dedução"},
				{
					Name: "cliente",
					Type: "RECORD",
					Fields: []catalog.ColumnMeta{
						{Name: "situacao", Type: "STRING", Description: "Situação cadastral: não confirmado"},
					},
				},
			},
		},
		{
			Ref:         catalog.TableRef{Project: "proj", Dataset: "fin", Table: "pure_ascii"},
			Type:        catalog.TableTypeTable,
			Description: "Plain English table",
			Schema:      []catalog.ColumnMeta{{Name: "amount", Type: "INT64", Description: "Net amount"}},
		},
	}

	s, searchFn := newCatalogSession(t, tables)

	// Pure-ASCII table must not allocate a folded copy; non-ASCII table must.
	asciiProj, ok := projectTable(tables[1], 4096)
	if !ok || asciiProj.folded != "" {
		t.Fatalf("pure-ASCII table allocated folded copy: ok=%v folded=%q", ok, asciiProj.folded)
	}
	ptProj, ok := projectTable(tables[0], 4096)
	if !ok || ptProj.folded == "" {
		t.Fatalf("accented table missing folded copy: ok=%v", ok)
	}
	// Budget cap must account for both fields and folded.
	if _, ok := projectTable(tables[0], len(ptProj.fields)+len(ptProj.folded)); !ok {
		t.Fatal("rejected exact combined fields+folded budget")
	}
	if _, ok := projectTable(tables[0], len(ptProj.fields)+len(ptProj.folded)-1); ok {
		t.Fatal("accepted oversized combined fields+folded budget")
	}

	// Search accented descriptions, nested column descriptions, and labels with ASCII queries.
	for _, tc := range []struct {
		prompt   string
		wantPath string
		wantWord string
	}{
		{"nao foram", "description", "não foram"},
		{"deducao", "valor_liquido", "dedução"},
		{"nao confirmado", "cliente.situacao", "não confirmado"},
		{"sao_paulo", "labels.regiao", "são_paulo"},
		{"dedução", "valor_liquido", "dedução"},
		{"SAO PAULO", "description", "São Paulo"},
	} {
		u := searchFn(Request{Mode: Metadata, Sources: Catalog, Prompt: tc.prompt})
		if len(u.Hits) != 1 || u.Hits[0].MetadataPath != tc.wantPath {
			t.Fatalf("prompt %q: hits=%+v, want path %q", tc.prompt, u.Hits, tc.wantPath)
		}
		if !strings.Contains(u.Hits[0].Excerpt, tc.wantWord) {
			t.Fatalf("prompt %q: excerpt %q missing %q", tc.prompt, u.Hits[0].Excerpt, tc.wantWord)
		}
		prev, err := s.Preview(t.Context(), u.Hits[0])
		if err != nil || !strings.Contains(prev, tc.wantWord) {
			t.Fatalf("prompt %q: preview %q (%v) missing %q", tc.prompt, prev, err, tc.wantWord)
		}
	}

	// Typing an accented query in Names mode also finds ASCII catalog table names.
	nameRes := searchFn(Request{Mode: Names, Sources: Catalog, Prompt: "cartão"})
	if len(nameRes.Hits) != 1 || nameRes.Hits[0].Object.Name != "transacoes_cartao" {
		t.Fatalf("accented Names search for ASCII table: %+v", nameRes.Hits)
	}
}

// Cancel at a known progress checkpoint so the test exercises a superseded
// request inside a match, independently of scheduler timing.
type cancelAtCheckpoint struct {
	context.Context
	stop      context.CancelFunc
	remaining int
}

func (c *cancelAtCheckpoint) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.stop()
	}
	return c.Context.Err()
}

func TestCancelLargeQuery(t *testing.T) {
	body := strings.Repeat(strings.Repeat("λ", matchChunk)+"\n", 3) + "tail"
	newContext := func() *cancelAtCheckpoint {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		return &cancelAtCheckpoint{ctx, cancel, 2}
	}
	for _, regex := range []bool{false, true} {
		m, err := compile(Request{Mode: SQL, Prompt: "tail", Regex: regex})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.contentMatch(newContext(), body, Hit{}); ok {
			t.Fatalf("superseded request matched the tail, regex=%t", regex)
		}
		h, ok := m.contentMatch(t.Context(), body, Hit{})
		if !ok || h.Line != 4 || h.Start != 0 || h.End != 4 {
			t.Fatalf("full search hit %+v, ok=%t, regex=%t", h, ok, regex)
		}
	}
}

func newCatalogSession(t *testing.T, tables []*catalog.TableMeta) (*Session, func(Request) Update) {
	t.Helper()
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	for _, tbl := range tables {
		cs.PutTable(tbl)
	}
	updates := make(chan Update, 64)
	s := New(Options{Catalog: cs}, func(u Update) { updates <- u })
	t.Cleanup(func() { s.Close(); <-s.Done() })
	search := func(r Request) Update {
		t.Helper()
		gen := s.Search(r)
		deadline := time.After(5 * time.Second)
		for {
			select {
			case u := <-updates:
				if u.Generation == gen && u.Done {
					return u
				}
			case <-deadline:
				t.Fatal("timed out waiting for catalog search")
			}
		}
	}
	return s, search
}

func TestCatalogNameScope(t *testing.T) {
	const project, dataset = "scope_project", "scope_dataset"
	s, search := newCatalogSession(t, []*catalog.TableMeta{{
		Ref:  catalog.TableRef{Project: project, Dataset: dataset, Table: "scope_table"},
		Type: catalog.TableTypeTable,
	}})
	c := s.opts.Catalog
	c.PutProjects([]catalog.ProjectSummary{{ID: project}})
	c.PutDatasetList(project, []catalog.DatasetSummary{{Ref: catalog.DatasetRef{Project: project, Dataset: dataset}}})
	c.PutModelList(project, dataset, []catalog.ObjectSummary{{Name: "scope_model"}})
	c.PutRoutineList(project, dataset, []catalog.ObjectSummary{{Name: "scope_routine"}})

	for _, restricted := range []bool{true, false} {
		update := search(Request{Prompt: "scope", Mode: Names, Sources: Catalog, TableObjectsOnly: restricted})
		kinds := map[catalog.SearchObjectKind]bool{}
		for _, hit := range update.Hits {
			kinds[hit.Key.Kind] = true
		}
		want := map[catalog.SearchObjectKind]bool{
			catalog.SearchKindTable: true, catalog.SearchKindDataset: true, catalog.SearchKindModel: true,
		}
		if !restricted {
			want[catalog.SearchKindProject] = true
			want[catalog.SearchKindRoutine] = true
		}
		if !maps.Equal(kinds, want) {
			t.Errorf("TableObjectsOnly=%v: got %v, want %v", restricted, kinds, want)
		}
	}
}

func TestCatalogMetadataCasePreviewAndShards(t *testing.T) {
	startDay := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	tables := make([]*catalog.TableMeta, 0, 110)
	for i := range 105 {
		name := "Events_" + startDay.AddDate(0, 0, i).Format("20060102")
		col := "old_col"
		if i == 104 {
			col = "newest_shard_col"
		}
		tables = append(tables, &catalog.TableMeta{
			Ref:    catalog.TableRef{Project: "ProjA", Dataset: "DsOne", Table: name},
			Type:   catalog.TableTypeTable,
			Schema: []catalog.ColumnMeta{{Name: col, Type: "STRING"}},
		})
	}
	tables = append(tables,
		&catalog.TableMeta{
			Ref:         catalog.TableRef{Project: "ProjA", Dataset: "DsOne", Table: "MyTable"},
			Type:        catalog.TableTypeTable,
			Description: "target_desc_marker",
			Schema:      []catalog.ColumnMeta{{Name: "col_one", Type: "INT64"}},
		},
		&catalog.TableMeta{
			Ref:    catalog.TableRef{Project: "ProjA", Dataset: "DsOne", Table: "bad_20251301"},
			Type:   catalog.TableTypeTable,
			Schema: []catalog.ColumnMeta{{Name: "bad_date_col", Type: "STRING"}},
		},
		&catalog.TableMeta{
			Ref:    catalog.TableRef{Project: "ProjA", Dataset: "DsOne", Table: "view_20250101"},
			Type:   catalog.TableTypeView,
			Schema: []catalog.ColumnMeta{{Name: "view_col", Type: "STRING"}},
		},
	)

	s, search := newCatalogSession(t, tables)

	// C7: backtick-stripped qualified match beats 3000-i fallback.
	qual := search(Request{Mode: Names, Sources: Catalog, Prompt: "`DsOne.MyTable`"})
	if len(qual.Hits) == 0 || qual.Hits[0].Object.Name != "MyTable" || qual.Hits[0].Score < 8000 {
		t.Fatalf("C7 backtick/qualified score failed: %+v", qual.Hits)
	}

	// C4 + C14: Metadata search populates fieldCache; NameField preview returns
	// summary while MetadataField preview returns metadata projection (case-insensitive).
	metaHit := search(Request{Mode: Metadata, Sources: Catalog, Prompt: "target_desc_marker"})
	if len(metaHit.Hits) != 1 || metaHit.Hits[0].Key.Project != "proja" || metaHit.Hits[0].Key.Dataset != "dsone" || metaHit.Hits[0].Key.Name != "mytable" {
		t.Fatalf("C4 metadata hit key mismatch: %+v", metaHit.Hits)
	}
	metaPrev, err := s.Preview(t.Context(), metaHit.Hits[0])
	if err != nil || !strings.Contains(metaPrev, "target_desc_marker") {
		t.Fatalf("C4/C14 metadata preview failed: %q %v", metaPrev, err)
	}
	nameHit := search(Request{Mode: Names, Sources: Catalog, Prompt: "MyTable"})
	if len(nameHit.Hits) == 0 {
		t.Fatal("missing MyTable name hit")
	}
	namePrev, err := s.Preview(t.Context(), nameHit.Hits[0])
	if err != nil || strings.Contains(namePrev, "target_desc_marker") || !strings.Contains(namePrev, "ProjA.DsOne.MyTable") {
		t.Fatalf("C14 NameField preview leaked metadata or missed summary: %q %v", namePrev, err)
	}

	// C7: 105 shards collapse to a single SearchKindShardGroup (keeping newest shard metadata).
	shardMeta := search(Request{Mode: Metadata, Sources: Catalog, Prompt: "newest_shard_col"})
	if len(shardMeta.Hits) != 1 || shardMeta.Hits[0].Key.Kind != catalog.SearchKindShardGroup || shardMeta.Hits[0].Object.Name != "Events_" || shardMeta.Hits[0].Object.NewestShard != "Events_20250415" {
		t.Fatalf("C7 shard collapse metadata hit: %+v", shardMeta.Hits)
	}
	oldShardMeta := search(Request{Mode: Metadata, Sources: Catalog, Prompt: "old_col"})
	if len(oldShardMeta.Hits) != 0 {
		t.Fatalf("C7 old shard metadata was not collapsed: %+v", oldShardMeta.Hits)
	}
	shardPrev, err := s.Preview(t.Context(), shardMeta.Hits[0])
	if err != nil || !strings.Contains(shardPrev, "newest_shard_col") {
		t.Fatalf("C7 shard group preview failed: %q %v", shardPrev, err)
	}
	allEvents := search(Request{Mode: All, Sources: Catalog, Prompt: "Events"})
	shardGroups := 0
	for _, h := range allEvents.Hits {
		if h.Key.Kind == catalog.SearchKindShardGroup {
			shardGroups++
		}
	}
	if shardGroups != 1 || len(allEvents.Hits) > 5 {
		t.Fatalf("C7 shards flooded or failed to deduplicate: %d groups, %d total", shardGroups, len(allEvents.Hits))
	}

	// Invalid MM/DD and non-table VIEW must not collapse as shard groups.
	bad := search(Request{Mode: Metadata, Sources: Catalog, Prompt: "bad_date_col"})
	if len(bad.Hits) != 1 || bad.Hits[0].Key.Kind != catalog.SearchKindTable {
		t.Fatalf("invalid date collapsed: %+v", bad.Hits)
	}
	vw := search(Request{Mode: Metadata, Sources: Catalog, Prompt: "view_col"})
	if len(vw.Hits) != 1 || vw.Hits[0].Key.Kind != catalog.SearchKindTable {
		t.Fatalf("view collapsed: %+v", vw.Hits)
	}
}

func TestCatalogBudgetAndSkipBehavior(t *testing.T) {
	// C2: a deep/oversized table is skipped while smaller tables continue.
	deepCols := []catalog.ColumnMeta{{Name: "leaf", Type: "STRING"}}
	for d := 65; d > 0; d-- {
		deepCols = []catalog.ColumnMeta{{Name: fmt.Sprintf("d%d", d), Fields: deepCols}}
	}
	_, searchSkip := newCatalogSession(t, []*catalog.TableMeta{
		{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: "deep_tbl"}, Schema: deepCols},
		{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: "small_tbl"}, Schema: []catalog.ColumnMeta{{Name: "small_marker", Type: "STRING"}}},
	})
	skipRes := searchSkip(Request{Mode: Metadata, Sources: Catalog, Prompt: "small_marker"})
	if len(skipRes.Hits) != 1 || !strings.Contains(skipRes.Note, "(partial)") {
		t.Fatalf("C2 skip failed: hits=%+v note=%q", skipRes.Hits, skipRes.Note)
	}

	// C13 / Q6: exact 32 MiB budget complete catalog is NOT partial; one more table makes it partial.
	makeSizedTable := func(name string, targetTotal int) *catalog.TableMeta {
		overhead := len("p") + len("d") + len(name) + 256
		// line emitted by projectTable: "col  STRING  <desc>\n"
		prefixLen := len("col  STRING  ") + len("\n")
		descLen := targetTotal - overhead - prefixLen
		return &catalog.TableMeta{
			Ref:    catalog.TableRef{Project: "p", Dataset: "d", Table: name},
			Schema: []catalog.ColumnMeta{{Name: "col", Type: "STRING", Description: strings.Repeat("x", descLen)}},
		}
	}
	half := metadataBudget / 2
	t1 := makeSizedTable("t1", half)
	t2 := makeSizedTable("t2", metadataBudget-half)
	_, searchExact := newCatalogSession(t, []*catalog.TableMeta{t1, t2})
	exactRes := searchExact(Request{Mode: Metadata, Sources: Catalog, Prompt: "STRING"})
	if len(exactRes.Hits) != 2 || strings.Contains(exactRes.Note, "(partial)") {
		t.Fatalf("C13 exact budget marked partial: hits=%d note=%q", len(exactRes.Hits), exactRes.Note)
	}

	t3 := &catalog.TableMeta{Ref: catalog.TableRef{Project: "p", Dataset: "d", Table: "t3"}, Schema: []catalog.ColumnMeta{{Name: "c", Type: "STRING"}}}
	_, searchOver := newCatalogSession(t, []*catalog.TableMeta{t1, t2, t3})
	overRes := searchOver(Request{Mode: Metadata, Sources: Catalog, Prompt: "STRING"})
	if !strings.Contains(overRes.Note, "(partial)") {
		t.Fatalf("C13/Q6 over budget not marked partial: note=%q", overRes.Note)
	}
}

func TestCloseConcurrentReads(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "race.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib, err := store.OpenLibrary(dir, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	w, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Flush() })
	q, _ := w.CurrentQuery()
	opts := bqconfig.DefaultLSPOptions()
	opts.CacheDir = t.TempDir()
	opts.BigQueryAPIEnabled = false
	cs, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	for range 20 {
		s := New(Options{Workspace: w, Catalog: cs}, func(Update) {})
		var wg sync.WaitGroup
		hit := Hit{Key: Key{Source: Queries, Name: q.Path}, Path: q.Path, Field: SQLField, Line: 1, Column: 1}
		for range 4 {
			wg.Go(func() {
				_, _ = s.Preview(t.Context(), hit)
				_, _ = s.Text(t.Context(), hit)
				_, _ = s.ResolveOpen(t.Context(), hit)
			})
		}
		s.Close()
		wg.Wait()
		<-s.Done()
	}
}

func BenchmarkPickerRequests(b *testing.B) {
	lib := &store.Library{Root: b.TempDir()}
	var firstPath string
	for book := range 8 {
		dir := filepath.Join(lib.Root, fmt.Sprintf("synthetic-book-%02d", book))
		if err := os.Mkdir(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		for i := range 128 {
			name, body := fmt.Sprintf("synthetic-query-%03d.sql", i), "/* bqui\ntitle = \"marker in header\"\n*/\nSELECT 1\n"
			if i == 127 {
				name, body = "synthetic-target.sql", body+"-- synthetic_marker\n"
			}
			p := filepath.Join(dir, name)
			if firstPath == "" {
				firstPath = p
			}
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				b.Fatal(err)
			}
		}
	}
	db, err := store.Open(filepath.Join(b.TempDir(), "synthetic.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if err = db.SaveTab(b.Context(), store.Tab{ID: app.DefaultTabID, File: firstPath}); err != nil {
		b.Fatal(err)
	}
	workspace, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib})
	if err != nil {
		b.Fatal(err)
	}
	defer workspace.Flush()
	for _, tc := range []struct {
		name, prompt string
		mode         Mode
	}{{"name", "stgt", Names}, {"content", "synthetic_marker", SQL}, {"absent", "synthetic_absent_marker", SQL}} {
		b.Run(tc.name, func(b *testing.B) {
			updates := make(chan Update, 64)
			session := New(Options{Workspace: workspace}, func(u Update) { updates <- u })
			defer func() { session.Close(); <-session.Done() }()
			run := func(prompt string) {
				gen := session.Search(Request{Mode: tc.mode, Sources: Queries, Prompt: prompt})
				for u := range updates {
					if u.Generation == gen && u.Done {
						return
					}
				}
			}
			run("")
			for b.Loop() {
				run(tc.prompt)
			}
		})
	}
}
