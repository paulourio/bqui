package picker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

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
		if h.Key.Source == Queries && (h.Path != q.Path || h.Key.FileID != id || h.Line != 2 || h.Column != 6 || h.Start != 7) {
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

func TestHeapAndIncrementalNegativeControl(t *testing.T) {
	r := ranked{index: map[Key]int{}}
	for i := range resultLimit + 9 {
		h := Hit{Key: Key{Source: Queries, Name: strconv.Itoa(i)}, Score: i}
		r.offer(h)
	}
	r.offer(Hit{Key: Key{Source: Queries, Name: "99"}, Score: 999})
	hits := r.sorted()
	if len(hits) != resultLimit || hits[0].Score != 999 || hits[len(hits)-1].Score != 9 {
		t.Fatal(hits)
	}
	var memo rejected
	q := Request{Mode: Names, Prompt: "od"}
	memo.begin(q, 20000)
	memo.reject(19999)
	q.Prompt = "odr"
	memo.begin(q, 20000)
	if !memo.skip(19999) || len(memo.bits) != 313 {
		t.Fatal("lost prefix rejections")
	}
	q.Prompt = "o"
	memo.begin(q, 20000)
	if memo.skip(19999) {
		t.Fatal("backspace kept stale rejection")
	}
}

func TestMetadataProjectionBound(t *testing.T) {
	// The final column crosses the projection budget by one byte.
	m := &catalog.TableMeta{Schema: []catalog.ColumnMeta{{Name: "nest", Fields: []catalog.ColumnMeta{{Name: "leaf", Type: "STRING"}}}}}
	full, ok := projectTable(m, 4096)
	if !ok || !strings.Contains(full.fields, "nest.leaf") {
		t.Fatal(full)
	}
	if _, ok = projectTable(m, len(full.fields)); !ok {
		t.Fatal("rejected exact size")
	}
	if _, ok = projectTable(m, len(full.fields)-1); ok {
		t.Fatal("accepted oversized projection")
	}
}

type waitingJobs struct {
	app.JobsBackend
	seen    chan bq.JobFilter
	stopped chan struct{}
}

func (f *waitingJobs) ListJobs(ctx context.Context, filter bq.JobFilter) (*bq.JobPage, error) {
	f.seen <- filter
	<-ctx.Done()
	close(f.stopped)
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
	body, used, err := store.PickerQuery(t.Context(), p, store.MaxQueryBytes)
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
	window, err := store.QueryPreview(p, int(used)-len(body), h.previewOffset, previewBytes, true)
	if err != nil || len(window) > previewBytes || !strings.Contains(window, "marker") {
		t.Fatalf("range read missed match, %d bytes, %v", len(window), err)
	}
}

func TestLiteralRangesAgreeWithRegex(t *testing.T) {
	for _, text := range []string{"Kelvin vs kelvin", "ſame SAMe", "Σ σ ς", "İ I ı i", "ababaababac", "é😀é", string([]byte{255, 255, 'x'}), "aaaaaaaax"} {
		for _, query := range []string{"k", "sam", "Σ", "σ", "s", "i", "ababa", "ababac", "é😀", "�", "aaaax", "missing"} {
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
}

// Cancel at a known progress checkpoint so the test exercises a superseded
// request inside a read or match, independently of scheduler timing.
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
	line := strings.Repeat("λ", 3*matchChunk) + "tail"
	path := filepath.Join(t.TempDir(), "synthetic.sql")
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	newContext := func() *cancelAtCheckpoint {
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		return &cancelAtCheckpoint{ctx, cancel, 2}
	}
	if _, _, err := store.PickerQuery(newContext(), path, store.MaxQueryBytes); !errors.Is(err, context.Canceled) {
		t.Fatalf("file read continued after cancellation: %v", err)
	}
	for _, regex := range []bool{false, true} {
		m, err := compile(Request{Mode: SQL, Prompt: "tail", Regex: regex})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.contentMatch(newContext(), line, Hit{}); ok {
			t.Fatalf("superseded request matched the tail, regex=%t", regex)
		}
		h, ok := m.contentMatch(t.Context(), line, Hit{})
		if !ok || h.Start != len(line)-4 || h.End != len(line) {
			t.Fatalf("full search range %d..%d, regex=%t", h.Start, h.End, regex)
		}
	}
}
