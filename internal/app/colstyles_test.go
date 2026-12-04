package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/colstyle"
	"github.com/paulourio/bqui/internal/store"
)

func openStyleDB(t *testing.T) *store.DB {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = db.Close() })

	return db
}

func quietLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

func styled(t testing.TB, cols ...string) colstyle.Styles {
	t.Helper()

	var s colstyle.Styles

	for i, c := range cols {
		var err error

		s, _, err = s.With(c, colstyle.Style{Align: colstyle.Aligns[1+i%3]})
		if err != nil {
			t.Fatal(err)
		}
	}

	return s
}

// holdWrites makes c's writer wait for release; started receives each
// job as it begins.
func holdWrites(c *ColumnStyles) (release func(), started <-chan styleJob) {
	ch, gate := make(chan styleJob, 64), make(chan struct{})
	apply := c.apply
	c.apply = func(j styleJob) error {
		ch <- j
		<-gate

		return apply(j)
	}

	var once sync.Once

	return func() { once.Do(func() { close(gate) }) }, ch
}

func TestColumnStylesPersist(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())
	want := styled(t, "total", "created_at")

	if err := c.Save("f1", want); err != nil {
		t.Fatal(err)
	}

	if !c.Wait(5 * time.Second) {
		t.Fatal("writes did not finish")
	}

	// A new keeper (a relaunch) reads the record from the database.
	got, err := NewColumnStyles(db, nil, quietLog()).Load(context.Background(), "f1")
	if err != nil || fmt.Sprint(got.Entries()) != fmt.Sprint(want.Entries()) {
		t.Fatalf("loaded %+v, %v", got.Entries(), err)
	}

	// Empty styles forget the key.
	if err := c.Save("f1", colstyle.Styles{}); err != nil {
		t.Fatal(err)
	}

	c.Wait(5 * time.Second)

	if data, _ := db.ColumnStyles(context.Background(), "f1"); data != nil {
		t.Fatalf("forgotten key still saved: %s", data)
	}
}

func TestColumnStylesLoadSeesQueuedWrite(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())
	release, started := holdWrites(c)

	defer release()

	if err := c.Save("busy", styled(t, "a")); err != nil {
		t.Fatal(err)
	}

	<-started // "busy" is in flight; the next saves stay queued

	want := styled(t, "x", "y")
	if err := c.Save("f", want); err != nil {
		t.Fatal(err)
	}

	// Evict "f" from memory so only the queue holds it.
	for i := range maxStyleKeysInMemory {
		c.mu.Lock()
		c.rememberLocked(fmt.Sprint("other", i), colstyle.Styles{})
		c.mu.Unlock()
	}

	got, err := c.Load(context.Background(), "f")
	if err != nil || got.Len() != 2 || got.Get("y") != want.Get("y") {
		t.Fatalf("Load = %+v, %v", got.Entries(), err)
	}
}

func TestColumnStylesCoalesce(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())
	release, started := holdWrites(c)

	if err := c.Save("busy", styled(t, "a")); err != nil {
		t.Fatal(err)
	}

	<-started

	for i := range 10 {
		if err := c.Save("f", styled(t, fmt.Sprint("col", i))); err != nil {
			t.Fatal(err)
		}
	}

	c.mu.Lock()
	queued := len(c.queue)
	c.mu.Unlock()

	if queued != 1 {
		t.Fatalf("%d queued writes for one key", queued)
	}

	release()
	c.Wait(5 * time.Second)

	got, _ := NewColumnStyles(db, nil, quietLog()).Load(context.Background(), "f")
	if got.Len() != 1 || got.Get("col9").IsZero() {
		t.Fatalf("saved %+v", got.Entries())
	}
}

func TestColumnStylesBacklog(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())
	release, _ := holdWrites(c)

	for i := range maxPendingStyleKeys {
		if err := c.Save(fmt.Sprint("k", i), styled(t, "a")); err != nil {
			t.Fatalf("key %d: %v", i+1, err)
		}
	}

	over := styled(t, "b")
	if err := c.Save("one-too-many", over); !errors.Is(err, ErrColumnStylesBacklog) {
		t.Fatalf("key %d: %v", maxPendingStyleKeys+1, err)
	}

	// The refused style still applies for the session.
	if got, _ := c.Load(context.Background(), "one-too-many"); got.Get("b") != over.Get("b") {
		t.Fatalf("refused style not kept in memory: %+v", got.Entries())
	}

	// A key already queued is replaced, not refused.
	if err := c.Save("k3", styled(t, "c")); err != nil {
		t.Fatalf("re-save of a queued key: %v", err)
	}

	if c.Wait(10 * time.Millisecond) {
		t.Fatal("Wait returned true while writes were held")
	}

	release()

	if !c.Wait(5 * time.Second) {
		t.Fatal("writes did not finish")
	}

	if data, _ := db.ColumnStyles(context.Background(), "one-too-many"); data != nil {
		t.Fatal("refused key was saved")
	}
}

func TestColumnStylesTooLarge(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())

	cols := make([]string, 0, colstyle.MaxColumns)
	for i := range colstyle.MaxColumns {
		cols = append(cols, fmt.Sprintf("%0100d", i))
	}

	// Building the styles drops the oldest columns until the record fits
	// colstyle.MaxBytes, so the save goes through and stays in bounds.
	s := styled(t, cols...)
	if s.Len() >= colstyle.MaxColumns || s.Get(cols[len(cols)-1]).IsZero() {
		t.Fatalf("%d columns kept", s.Len())
	}

	if err := c.Save("f", s); err != nil {
		t.Fatal(err)
	}

	c.Wait(5 * time.Second)

	if data, _ := db.ColumnStyles(context.Background(), "f"); len(data) == 0 || len(data) > colstyle.MaxBytes {
		t.Fatalf("saved %d bytes", len(data))
	}
}

func TestColumnStylesTouchHourly(t *testing.T) {
	db := openStyleDB(t)
	ctx := context.Background()
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	if err := db.SaveColumnStyles(ctx, "f", []byte(`{"v":1,"columns":[{"name":"a","align":"left"}]}`), start); err != nil {
		t.Fatal(err)
	}

	c := NewColumnStyles(db, nil, quietLog())

	var touches atomic.Int32

	apply := c.apply
	c.apply = func(j styleJob) error {
		if j.op == styleTouch {
			touches.Add(1)
		}

		return apply(j)
	}

	now := start
	c.now = func() time.Time { return now }

	for _, step := range []time.Duration{0, time.Minute, 58 * time.Minute, time.Minute, time.Minute} {
		now = now.Add(step)

		if _, err := c.Load(ctx, "f"); err != nil {
			t.Fatal(err)
		}

		c.Wait(5 * time.Second)
	}

	// Loads at 0 (from disk), 1, 59, 60 and 61 minutes: touched at 0 and 60.
	if n := touches.Load(); n != 2 {
		t.Fatalf("%d touches, want 2", n)
	}
}

func TestColumnStylesReset(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())
	release, started := holdWrites(c)

	if err := c.Save(previewKey, styled(t, "a")); err != nil {
		t.Fatal(err)
	}

	<-started // in flight: Reset must still leave nothing behind

	c.Reset()
	release()

	if !c.Wait(5 * time.Second) {
		t.Fatal("writes did not finish")
	}

	if data, _ := db.ColumnStyles(context.Background(), previewKey); data != nil {
		t.Fatalf("write in flight survived Reset: %s", data)
	}

	if got, _ := c.Load(context.Background(), previewKey); got.Len() != 0 {
		t.Fatalf("memory survived Reset: %+v", got.Entries())
	}
}

func TestColumnStylesWithoutDB(t *testing.T) {
	c := NewColumnStyles(nil, nil, quietLog())

	for i := range maxPendingStyleKeys * 2 {
		if err := c.Save(fmt.Sprint("k", i), styled(t, "a")); err != nil {
			t.Fatal(err)
		}
	}

	if got, err := c.Load(context.Background(), "k0"); err != nil || got.Len() != 1 {
		t.Fatalf("memory-only load: %+v, %v", got.Entries(), err)
	}

	<-c.CleanUnused()
}

// TestColumnStylesCleanBeside runs the launch cleanup while saves queue:
// both finish and neither waits for the other to drain.
func TestColumnStylesCleanBeside(t *testing.T) {
	db := openStyleDB(t)
	ctx := context.Background()
	old := time.Now().Add(-store.ColumnStylesUnused - time.Hour)

	for i := range 600 {
		if err := db.SaveColumnStyles(ctx, fmt.Sprint("old", i), []byte(`{}`), old); err != nil {
			t.Fatal(err)
		}
	}

	c := NewColumnStyles(db, nil, quietLog())
	done := c.CleanUnused()

	for i := range 8 {
		if err := c.Save(fmt.Sprint("new", i), styled(t, "a")); err != nil {
			t.Fatal(err)
		}
	}

	<-done

	if !c.Wait(5 * time.Second) {
		t.Fatal("writes did not finish")
	}

	for i := range 8 {
		if data, _ := db.ColumnStyles(ctx, fmt.Sprint("new", i)); data == nil {
			t.Fatalf("new%d not saved", i)
		}
	}

	if data, _ := db.ColumnStyles(ctx, "old0"); data != nil {
		t.Fatal("unused record not cleaned")
	}
}

// TestColumnStylesRace runs Save, Load and Reset together (go test
// -race).
func TestColumnStylesRace(t *testing.T) {
	db := openStyleDB(t)
	c := NewColumnStyles(db, nil, quietLog())

	var wg sync.WaitGroup

	for g := range 4 {
		wg.Go(func() {
			for i := range 200 {
				key := fmt.Sprint("k", (g*7+i)%20)

				switch i % 10 {
				case 0:
					c.Reset()
				case 1, 2, 3:
					if _, err := c.Load(context.Background(), key); err != nil {
						t.Error(err)
					}
				default:
					if err := c.Save(key, styled(t, fmt.Sprint("c", i%5))); err != nil && !errors.Is(err, ErrColumnStylesBacklog) {
						t.Error(err)
					}
				}
			}
		})
	}

	wg.Wait()

	if !c.Wait(10 * time.Second) {
		t.Fatal("writes did not finish")
	}
}
