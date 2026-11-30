package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/store"
)

// holdChartPicks makes c's writer wait for release before each job; the
// returned channel receives once per job started.
func holdChartPicks(t *testing.T, c *ChartPicks) (release func(), started <-chan struct{}) {
	t.Helper()

	gate, begun := make(chan struct{}), make(chan struct{}, 64)
	apply := c.apply
	c.apply = func(j chartPicksJob) error {
		begun <- struct{}{}
		<-gate

		return apply(j)
	}

	closed := false
	release = func() {
		if !closed {
			closed = true
			close(gate)
		}
	}
	t.Cleanup(func() {
		release()
		c.Wait(5 * time.Second)
	})

	return release, begun
}

func waitPicks(t *testing.T, c *ChartPicks) {
	t.Helper()

	if !c.Wait(5 * time.Second) {
		t.Fatal("chart picks writes did not finish")
	}
}

func loadData(t *testing.T, c *ChartPicks, fileID string) (string, bool) {
	t.Helper()

	data, ok, err := c.Load(context.Background(), fileID)
	if err != nil {
		t.Fatal(err)
	}

	return string(data), ok
}

func (c *ChartPicks) pendingJobs() (queued, pending int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.queue), c.pending
}

func picksWorkspace(t *testing.T) (*Workspace, *ChartPicks, *store.DB) {
	t.Helper()

	w, db := openLibraryWorkspace(t, t.TempDir())

	c := w.ChartPicks()
	if c == nil {
		t.Fatal("no chart picks writer with a database")
	}

	return w, c, db
}

func TestChartPicksSaveLoad(t *testing.T) {
	_, c, _ := picksWorkspace(t)

	if _, ok := loadData(t, c, "f"); ok {
		t.Fatal("picks before a save")
	}

	if err := c.Save("f", "", []byte(`{"x":"day"}`)); err != nil {
		t.Fatal(err)
	}

	waitPicks(t, c)

	if got, ok := loadData(t, c, "f"); !ok || got != `{"x":"day"}` {
		t.Fatalf("loaded %q, %v", got, ok)
	}

	c.Forget("f")
	waitPicks(t, c)

	if _, ok := loadData(t, c, "f"); ok {
		t.Fatal("picks after Forget")
	}
}

func TestChartPicksSizeCap(t *testing.T) {
	_, c, _ := picksWorkspace(t)

	if err := c.Save("f", "", bytes.Repeat([]byte("a"), store.MaxChartPicksBytes+1)); !errors.Is(err, store.ErrChartPicksTooLarge) {
		t.Fatalf("over the cap: %v", err)
	}

	if _, pending := c.pendingJobs(); pending != 0 {
		t.Fatal("an oversize save was queued")
	}

	if err := c.Save("f", "", bytes.Repeat([]byte("a"), store.MaxChartPicksBytes)); err != nil {
		t.Fatalf("at the cap: %v", err)
	}

	waitPicks(t, c)

	if got, ok := loadData(t, c, "f"); !ok || len(got) != store.MaxChartPicksBytes {
		t.Fatalf("loaded %d bytes, %v", len(got), ok)
	}
}

// TestChartPicksBacklog holds the writer: maxPendingChartPicks saves are
// accepted (one in flight), the next fails with ErrChartPicksBacklog.
func TestChartPicksBacklog(t *testing.T) {
	_, c, _ := picksWorkspace(t)
	release, started := holdChartPicks(t, c)

	for i := range maxPendingChartPicks {
		if err := c.Save("f"+strconv.Itoa(i), "", []byte("{}")); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}

		if i == 0 {
			<-started
		}
	}

	if err := c.Save("one-too-many", "", []byte("{}")); !errors.Is(err, ErrChartPicksBacklog) {
		t.Fatalf("over the backlog: %v", err)
	}

	if c.Wait(10 * time.Millisecond) {
		t.Fatal("Wait returned true while writes were held")
	}

	release()
	waitPicks(t, c)

	for i := range maxPendingChartPicks {
		if _, ok := loadData(t, c, "f"+strconv.Itoa(i)); !ok {
			t.Errorf("f%d not kept", i)
		}
	}
}

// TestChartPicksSupersede saves one file many times while the writer is
// held: the queue does not grow and the newest picks win.
func TestChartPicksSupersede(t *testing.T) {
	_, c, _ := picksWorkspace(t)
	release, started := holdChartPicks(t, c)

	if err := c.Save("other", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}

	<-started

	for i := range 3 * maxPendingChartPicks {
		if err := c.Save("f", "", []byte(strconv.Itoa(i))); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}

	c.Touch("f", "")
	c.Touch("f", "")

	if queued, pending := c.pendingJobs(); queued != 2 || pending != 3 {
		t.Fatalf("queued %d, pending %d; want 2 (save, touch) and 3", queued, pending)
	}

	release()
	waitPicks(t, c)

	if got, _ := loadData(t, c, "f"); got != strconv.Itoa(3*maxPendingChartPicks-1) {
		t.Fatalf("kept %q", got)
	}
}

// TestChartPicksSupersedeStopsAtCopy keeps a save queued before a copy:
// the copy must see it, so a later save queues behind the copy.
func TestChartPicksSupersedeStopsAtCopy(t *testing.T) {
	_, c, _ := picksWorkspace(t)
	_, started := holdChartPicks(t, c)

	c.Touch("held", "")
	<-started

	_ = c.Save("f", "", []byte("1"))
	c.Copy("from.sql", "to.sql")
	_ = c.Save("f", "", []byte("2"))

	if queued, _ := c.pendingJobs(); queued != 3 {
		t.Fatalf("queued %d, want 3", queued)
	}
}

// TestChartPicksReadsSeeWrites loads while the writer is held: a queued
// save, an in-flight save and a queued forget decide over the store.
func TestChartPicksReadsSeeWrites(t *testing.T) {
	_, c, _ := picksWorkspace(t)
	release, started := holdChartPicks(t, c)

	if err := c.Save("f", "", []byte("in flight")); err != nil {
		t.Fatal(err)
	}

	<-started

	if got, ok := loadData(t, c, "f"); !ok || got != "in flight" {
		t.Fatalf("in flight: %q, %v", got, ok)
	}

	_ = c.Save("f", "", []byte("queued"))

	if got, ok := loadData(t, c, "f"); !ok || got != "queued" {
		t.Fatalf("queued: %q, %v", got, ok)
	}

	c.Forget("f")

	if _, ok := loadData(t, c, "f"); ok {
		t.Fatal("picks with a forget queued")
	}

	release()
	waitPicks(t, c)

	if _, ok := loadData(t, c, "f"); ok {
		t.Fatal("picks after the forget ran")
	}
}

// TestChartPicksResetDropsQueued resets while saves are queued: no
// record is left. A Reset that clears the table at once (without
// dropping the queue) lets the queued saves land after the clear.
func TestChartPicksResetDropsQueued(t *testing.T) {
	_, c, db := picksWorkspace(t)
	release, started := holdChartPicks(t, c)

	_ = c.Save("f0", "", []byte("{}"))

	<-started

	_ = c.Save("f1", "", []byte("{}"))
	_ = c.Save("f2", "", []byte("{}"))

	c.Reset()

	if _, ok := loadData(t, c, "f1"); ok {
		t.Error("picks with a reset queued")
	}

	release()
	waitPicks(t, c)

	for _, id := range []string{"f0", "f1", "f2"} {
		if _, ok, _ := db.LoadChartPicks(context.Background(), id); ok {
			t.Errorf("%s kept after Reset", id)
		}
	}

	// Saves after the reset are kept.
	_ = c.Save("f3", "", []byte("{}"))
	waitPicks(t, c)

	if _, ok := loadData(t, c, "f3"); !ok {
		t.Fatal("save after Reset lost")
	}
}

// TestChartPicksCopyReadsIDs duplicates the open query: Copy reads both
// file IDs from the files on the writer.
func TestChartPicksCopyReadsIDs(t *testing.T) {
	w, c, _ := picksWorkspace(t)

	q, ok := w.CurrentQuery()
	if !ok {
		t.Fatal("no open query")
	}

	dup, err := w.Library().DuplicateQuery(q)
	if err != nil {
		t.Fatal(err)
	}

	dupID, err := store.QueryID(dup.Path)
	if err != nil || dupID == "" || dupID == w.FileID() {
		t.Fatalf("duplicate ID %q, %v", dupID, err)
	}

	_ = c.Save(w.FileID(), "", []byte(`{"y":["n"]}`))
	c.Copy(q.Path, dup.Path)
	waitPicks(t, c)

	if got, ok := loadData(t, c, dupID); !ok || got != `{"y":["n"]}` {
		t.Fatalf("copied %q, %v", got, ok)
	}

	// A missing file copies nothing and does not stop the writer.
	c.Copy(filepath.Join(t.TempDir(), "gone.sql"), dup.Path)
	_ = c.Save("after", "", []byte("{}"))
	waitPicks(t, c)

	if _, ok := loadData(t, c, "after"); !ok {
		t.Fatal("writer stopped after a failed copy")
	}
}

func TestChartPicksForJob(t *testing.T) {
	_, c, db := picksWorkspace(t)
	ctx := context.Background()

	if err := db.RecordRun(ctx, store.Run{Started: time.Now(), Project: "p", JobID: "j", SQL: "SELECT 1", State: "done", FileID: "f"}); err != nil {
		t.Fatal(err)
	}

	if id, _, ok, err := c.ForJob(ctx, "p", "j"); err != nil || id != "f" || ok {
		t.Fatalf("before a save: %q, %v, %v", id, ok, err)
	}

	_ = c.Save("f", "", []byte("picks"))

	if id, data, ok, err := c.ForJob(ctx, "p", "j"); err != nil || id != "f" || !ok || string(data) != "picks" {
		t.Fatalf("after a save: %q, %q, %v, %v", id, data, ok, err)
	}

	if id, _, ok, err := c.ForJob(ctx, "p", "unknown"); err != nil || id != "" || ok {
		t.Fatalf("unknown job: %q, %v, %v", id, ok, err)
	}

	waitPicks(t, c)

	if _, data, ok, err := c.ForJob(ctx, "p", "j"); err != nil || !ok || string(data) != "picks" {
		t.Fatalf("from the store: %q, %v, %v", data, ok, err)
	}
}

// TestChartPicksClean runs the launch pass: picks of a query in the
// library stay, picks of an absent ID are marked gone. A gone record
// still loads for an open file (it is present after all), but History
// (ForJob) no longer uses it; the control is a job of the present query.
func TestChartPicksClean(t *testing.T) {
	ctx := context.Background()
	w, c, db := picksWorkspace(t)

	q, _ := w.CurrentQuery()
	paths := map[string]string{w.FileID(): q.Path, "absent": filepath.Join(filepath.Dir(q.Path), "absent.sql")}

	for _, id := range []string{w.FileID(), "absent"} {
		_ = c.Save(id, paths[id], []byte(id))

		if err := db.RecordRun(ctx, store.Run{Started: time.Now(), Project: "p", JobID: id, SQL: "SELECT 1", State: "done", FileID: id}); err != nil {
			t.Fatal(err)
		}
	}

	waitPicks(t, c) // the cleanup runs beside the queue: let the saves land first

	// The cleanup marks only records used before it started; start it a
	// second later than now so the saves just made count as before.
	run := c.cleanRun
	c.cleanRun = func(lib *store.Library, at time.Time) { run(lib, at.Add(time.Second)) }

	c.Clean(w.Library())
	waitPicks(t, c)

	if p, ok, _ := db.LoadChartPicks(ctx, "absent"); !ok || p.GoneSince.IsZero() {
		t.Fatalf("absent record %+v, %v; want marked gone", p, ok)
	}

	if got, ok := loadData(t, c, "absent"); !ok || got != "absent" {
		t.Fatalf("an open file's gone picks: %q, %v", got, ok)
	}

	if _, _, ok, err := c.ForJob(ctx, "p", "absent"); ok || err != nil {
		t.Fatalf("History used gone picks: %v, %v", ok, err)
	}

	if _, data, ok, err := c.ForJob(ctx, "p", w.FileID()); !ok || err != nil || string(data) != w.FileID() {
		t.Fatalf("control: History of a present query: %q, %v, %v", data, ok, err)
	}
}

func TestChartPicksNil(t *testing.T) {
	if NewChartPicks(nil, &store.Library{}, nil) != nil {
		t.Fatal("a writer without a database")
	}

	var c *ChartPicks

	if err := c.Save("f", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}

	if data, ok, err := c.Load(context.Background(), "f"); data != nil || ok || err != nil {
		t.Fatal("nil writer loaded picks")
	}

	if _, _, ok, err := c.ForJob(context.Background(), "p", "j"); ok || err != nil {
		t.Fatal("nil writer found a job")
	}

	c.Forget("f")
	c.Touch("f", "")
	c.Copy("a", "b")
	c.Clean(&store.Library{})
	c.Reset()

	if !c.Wait(time.Millisecond) {
		t.Fatal("nil writer waits")
	}
}

// TestChartPicksWithoutLibrary saves nothing: previews and unlinked
// buffers keep picks in memory only.
func TestChartPicksWithoutLibrary(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	c := NewChartPicks(db, nil, nil)
	if err := c.Save("f", "", []byte("{}")); err != nil {
		t.Fatal(err)
	}

	waitPicks(t, c)

	if _, ok := loadData(t, c, "f"); ok {
		t.Fatal("picks saved without a library")
	}
}

func TestWorkspaceSharesChartPicks(t *testing.T) {
	w, c, _ := picksWorkspace(t)

	sib, err := w.Sibling("second", "")
	if err != nil {
		t.Fatal(err)
	}

	if sib.ChartPicks() != c {
		t.Fatal("a sibling workspace has its own chart picks writer")
	}

	plain, err := OpenWorkspace(WorkspaceOptions{Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	if plain.ChartPicks() != nil {
		t.Fatal("a chart picks writer without a database")
	}
}

// TestChartPicksLibraryOfFile keeps a file the library's tree shows under
// the library's name, and any other file under "" (never marked gone):
// outside the library, in a workbook subfolder, in a hidden workbook, a
// hidden file, a linked workbook, no path. Touch moves a record when
// its file moved.
func TestChartPicksLibraryOfFile(t *testing.T) {
	w, c, db := picksWorkspace(t)
	q, _ := w.CurrentQuery()
	root := w.Library().Root

	if err := os.Symlink(filepath.Dir(q.Path), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct{ path, want string }{
		"in":        {q.Path, store.DefaultLibrary},
		"outside":   {filepath.Join(t.TempDir(), "x.sql"), ""},
		"subfolder": {filepath.Join(filepath.Dir(q.Path), "sub", "x.sql"), ""},
		"hiddenwb":  {filepath.Join(root, ".wb", "x.sql"), ""},
		"hidden":    {filepath.Join(filepath.Dir(q.Path), ".x.sql"), ""},
		"linked":    {filepath.Join(root, "linked", filepath.Base(q.Path)), ""},
		"none":      {"", ""},
	}

	for id, tc := range cases {
		if err := c.Save(id, tc.path, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}

	waitPicks(t, c)

	for id, tc := range cases {
		if p, ok, _ := db.LoadChartPicks(context.Background(), id); !ok || p.Library != tc.want {
			t.Errorf("%s: library %q, %v; want %q", id, p.Library, ok, tc.want)
		}
	}

	c.Touch("in", cases["outside"].path)
	c.Touch("outside", q.Path)
	waitPicks(t, c)

	for id, want := range map[string]string{"in": "", "outside": store.DefaultLibrary} {
		if p, _, _ := db.LoadChartPicks(context.Background(), id); p.Library != want {
			t.Errorf("after Touch %s: library %q, want %q", id, p.Library, want)
		}
	}
}

// holdClean makes c's cleanup wait for release; it returns how many
// cleanups started.
func holdClean(t *testing.T, c *ChartPicks) (release func(), runs *atomic.Int32) {
	t.Helper()

	gate, n := make(chan struct{}), &atomic.Int32{}
	run := c.cleanRun
	c.cleanRun = func(lib *store.Library, at time.Time) {
		n.Add(1)
		<-gate
		run(lib, at)
	}

	var once sync.Once

	release = func() { once.Do(func() { close(gate) }) }
	t.Cleanup(func() {
		release()
		c.Wait(5 * time.Second)
	})

	return release, n
}

// drained waits until the queue is empty and nothing is applied.
func drained(t *testing.T, c *ChartPicks) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		c.mu.Lock()
		idle := c.done == nil
		c.mu.Unlock()

		if idle {
			return
		}
	}

	t.Fatal("the queue did not drain")
}

// TestChartPicksCleanBesideQueue holds the launch cleanup: it takes no
// queue slot (16 saves fit beside it, the 17th is the backlog), saves are
// written while it runs, a second Clean is skipped, and Wait waits for it.
func TestChartPicksCleanBesideQueue(t *testing.T) {
	w, c, _ := picksWorkspace(t)
	releaseClean, runs := holdClean(t, c)
	releaseApply, started := holdChartPicks(t, c)

	c.Clean(w.Library())
	c.Clean(w.Library())

	for i := range maxPendingChartPicks {
		if err := c.Save("f"+strconv.Itoa(i), "", []byte("{}")); err != nil {
			t.Fatalf("save %d beside the cleanup: %v", i, err)
		}

		if i == 0 {
			<-started
		}
	}

	if err := c.Save("one-too-many", "", []byte("{}")); !errors.Is(err, ErrChartPicksBacklog) {
		t.Fatalf("over the backlog: %v", err)
	}

	releaseApply()
	drained(t, c)

	if _, ok := loadData(t, c, "f15"); !ok {
		t.Fatal("saves waited for the cleanup")
	}

	if c.Wait(10 * time.Millisecond) {
		t.Fatal("Wait returned true while the cleanup runs")
	}

	releaseClean()
	waitPicks(t, c)

	if n := runs.Load(); n != 1 {
		t.Fatalf("%d cleanups ran, want 1", n)
	}
}

// TestChartPicksForgetBesideFullQueue fills the save slots while the
// writer is held: Forget and Copy still queue (their own bound) and run.
func TestChartPicksForgetBesideFullQueue(t *testing.T) {
	w, c, _ := picksWorkspace(t)
	release, started := holdChartPicks(t, c)

	q, _ := w.CurrentQuery()

	dup, err := w.Library().DuplicateQuery(q)
	if err != nil {
		t.Fatal(err)
	}

	dupID, _ := store.QueryID(dup.Path)

	if err := c.Save(w.FileID(), q.Path, []byte("copied")); err != nil {
		t.Fatal(err)
	}

	<-started

	for i := 1; i < maxPendingChartPicks; i++ {
		if err := c.Save("f"+strconv.Itoa(i), "", []byte("{}")); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
	}

	if err := c.Save("full", "", []byte("{}")); !errors.Is(err, ErrChartPicksBacklog) {
		t.Fatalf("control: save slots not full: %v", err)
	}

	c.Forget("f3")
	c.Copy(q.Path, dup.Path)

	if _, ok := loadData(t, c, "f3"); ok {
		t.Fatal("picks with a forget queued")
	}

	release()
	waitPicks(t, c)

	if _, ok := loadData(t, c, "f3"); ok {
		t.Fatal("the forget was dropped")
	}

	if got, ok := loadData(t, c, dupID); !ok || got != "copied" {
		t.Fatalf("the copy was dropped: %q, %v", got, ok)
	}
}

// TestChartPicksSlotMoves supersedes a queued save with a forget of the
// same file and back: the job changes kind and the counts follow.
func TestChartPicksSlotMoves(t *testing.T) {
	_, c, _ := picksWorkspace(t)
	release, started := holdChartPicks(t, c)

	c.Touch("held", "")
	<-started

	_ = c.Save("f", "", []byte("1"))
	c.Forget("f")

	if queued, pending := c.pendingJobs(); queued != 1 || pending != 1 || c.pendingCtl != 1 {
		t.Fatalf("after the forget: queued %d, pending %d, control %d", queued, pending, c.pendingCtl)
	}

	_ = c.Save("f", "", []byte("2"))

	if queued, pending := c.pendingJobs(); queued != 1 || pending != 2 || c.pendingCtl != 0 {
		t.Fatalf("after the save: queued %d, pending %d, control %d", queued, pending, c.pendingCtl)
	}

	release()
	waitPicks(t, c)

	if got, _ := loadData(t, c, "f"); got != "2" {
		t.Fatalf("kept %q", got)
	}

	if _, pending := c.pendingJobs(); pending != 0 || c.pendingCtl != 0 {
		t.Fatalf("counts after the drain: %d, %d", pending, c.pendingCtl)
	}
}

// TestChartPicksTouchWithoutPath touches a library record with no path
// (a result opened from History): it stays in the library. The control
// touches it with an outside path.
func TestChartPicksTouchWithoutPath(t *testing.T) {
	w, c, db := picksWorkspace(t)
	q, _ := w.CurrentQuery()
	ctx := context.Background()

	_ = c.Save("f", q.Path, []byte("{}"))
	waitPicks(t, c)

	c.Touch("f", "")
	c.Touch("missing", "")
	waitPicks(t, c)

	p, ok, _ := db.LoadChartPicks(ctx, "f")
	if !ok || p.Library != store.DefaultLibrary {
		t.Fatalf("after a touch without a path: %+v, %v", p, ok)
	}

	if _, ok, _ := db.LoadChartPicks(ctx, "missing"); ok {
		t.Fatal("a touch created a record")
	}

	c.Touch("f", filepath.Join(t.TempDir(), "x.sql"))
	waitPicks(t, c)

	if p, _, _ := db.LoadChartPicks(ctx, "f"); p.Library != "" {
		t.Fatalf("control: library %q after an outside touch", p.Library)
	}
}

// A save without a path (a History result whose query is not open) keeps
// the record's library, as a touch does; the control, a save from a file
// outside the library, moves it out.
func TestChartPicksSaveWithoutPath(t *testing.T) {
	w, c, db := picksWorkspace(t)
	q, _ := w.CurrentQuery()
	ctx := context.Background()

	_ = c.Save("f", q.Path, []byte("{}"))
	_ = c.Save("new", "", []byte("{}"))
	waitPicks(t, c)

	_ = c.Save("f", "", []byte(`{"v":1}`))
	waitPicks(t, c)

	p, ok, _ := db.LoadChartPicks(ctx, "f")
	if !ok || p.Library != store.DefaultLibrary || string(p.Data) != `{"v":1}` {
		t.Fatalf("after a save without a path: %+v, %v", p, ok)
	}

	if p, ok, _ := db.LoadChartPicks(ctx, "new"); !ok || p.Library != "" {
		t.Fatalf("a first save without a path: %+v, %v", p, ok)
	}

	_ = c.Save("f", filepath.Join(t.TempDir(), "x.sql"), []byte("{}"))
	waitPicks(t, c)

	if p, _, _ := db.LoadChartPicks(ctx, "f"); p.Library != "" {
		t.Fatalf("control: library %q after a save from outside", p.Library)
	}
}
