//go:build darwin

package ui

import (
	"context"
	"iter"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// ordersRun runs the fake 25,000-row orders query, paged and spilled
// into dir.
func ordersRun(t *testing.T, dir string) *app.Run {
	t.Helper()

	rn := app.NewRunner(app.RunnerOptions{Backend: &app.FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: dir})
	r := rn.Start(bq.QueryRequest{SQL: "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 25000"})
	<-r.Done()

	return r
}

func spills(t *testing.T, dir string) int {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "bqui-result-*.spill"))
	if err != nil {
		t.Fatal(err)
	}

	return len(files)
}

func gridLines(n int64) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for l := range n {
			if !yield(l) {
				return
			}
		}
	}
}

// ndjsonReq copies every loaded line of r's grid as NDJSON.
func ndjsonReq(r *app.Run) app.CopyRequest {
	g := r.Snapshot().Grid
	_, lines, _ := g.Size()

	return app.CopyRequest{Kind: app.CopyNDJSON, Grid: g, Lines: gridLines(lines)}
}

// gatedBuilds swaps buildCopy for one whose NDJSON builds wait for open
// (or their cancellation), counting the cancelled ones.
func gatedBuilds(t *testing.T) (open chan struct{}, cancelled *atomic.Int32, started chan struct{}) {
	t.Helper()

	open, started, cancelled = make(chan struct{}), make(chan struct{}, 8), &atomic.Int32{}

	orig := buildCopy
	buildCopy = func(ctx context.Context, req app.CopyRequest) app.CopyResult {
		if req.Kind == app.CopyNDJSON {
			started <- struct{}{}

			select {
			case <-open:
			case <-ctx.Done():
				cancelled.Add(1)
			}
		}

		return orig(ctx, req)
	}

	t.Cleanup(func() { buildCopy = orig })

	return open, cancelled, started
}

// TestCopyCancelsOlder checks a new copy cancels the running one, which
// releases its hold, and only the newer lands.
func TestCopyCancelsOlder(t *testing.T) {
	dir := t.TempDir()
	r := ordersRun(t, dir)
	_, cancelled, started := gatedBuilds(t)

	if n := spills(t, dir); n != 1 {
		t.Fatalf("spill files = %d", n)
	}

	want := app.BuildCopy(context.Background(), app.CopyRequest{Kind: app.CopyRowJSON, Grid: r.Snapshot().Grid, Line: 0}).Text

	clearPasteboard(t)
	onMain(t, func() { startCopy(objc.Main, nil, copyJob{run: r, req: ndjsonReq(r)}) })
	<-started
	onMain(t, func() {
		startCopy(objc.Main, nil, copyJob{run: r, req: app.CopyRequest{Kind: app.CopyRowJSON, Grid: r.Snapshot().Grid, Line: 0}})
	})
	waitMain(t, "the newer copy", func() bool { return appkit.PasteboardString() == want })

	if cancelled.Load() != 1 {
		t.Errorf("cancelled builds = %d, want 1", cancelled.Load())
	}

	// Both holds are back: Close frees the spill file at once.
	waitMain(t, "no copy running", func() bool { return !copyBusy() })
	r.Close()

	if n := spills(t, dir); n != 0 {
		t.Errorf("spill files after Close = %d", n)
	}
}

// TestCopyReplacedRun checks a copy holding a run that then closes still
// lands whole, and a copy started after Close copies nothing and says so
// (control).
func TestCopyReplacedRun(t *testing.T) {
	dir := t.TempDir()
	r := ordersRun(t, dir)
	open, _, started := gatedBuilds(t)
	req := ndjsonReq(r)

	want := app.BuildCopy(context.Background(), req).Text
	if rows, _, _ := r.Snapshot().Grid.Size(); strings.Count(want, "\n") != int(rows) || spills(t, dir) != 1 {
		t.Fatalf("expected copy has %d lines", strings.Count(want, "\n"))
	}

	clearPasteboard(t)
	onMain(t, func() { startCopy(objc.Main, nil, copyJob{run: r, req: req}) })
	<-started

	r.Close() // returns: the copy holds the results

	if n := spills(t, dir); n != 1 {
		t.Fatalf("spill files while the copy holds the run = %d", n)
	}

	close(open)
	waitMain(t, "the copy of the closed run", func() bool { return appkit.PasteboardString() == want })
	waitMain(t, "no copy running", func() bool { return !copyBusy() })

	if n := spills(t, dir); n != 0 {
		t.Errorf("spill files after the copy = %d", n)
	}

	var notes, errs []string

	clearPasteboard(t)
	onMain(t, func() {
		startCopy(objc.Main, func(m string) { notes = append(notes, m) }, copyJob{
			run:         r,
			req:         ndjsonReq(r),
			NotifyError: func(m string) { errs = append(errs, m) },
		})
	})
	time.Sleep(100 * time.Millisecond)
	onMain(t, func() {
		if got := appkit.PasteboardString(); got != "-marker-" || len(notes) != 0 || len(errs) != 1 || !strings.Contains(errs[0], "results were discarded") {
			t.Errorf("copy after Close: pasteboard %.30q, notes %q, errs %q", got, notes, errs)
		}
	})

	// Refusal from BuildCopy (empty Text, non-empty Msg) also routes to NotifyError.
	origBuild := buildCopy
	buildCopy = func(context.Context, app.CopyRequest) app.CopyResult {
		return app.CopyResult{Msg: "Nothing copied: refused."}
	}
	defer func() { buildCopy = origBuild }()

	notes, errs = nil, nil
	r2 := ordersRun(t, dir)
	defer r2.Close()

	onMain(t, func() {
		startCopy(objc.Main, func(m string) { notes = append(notes, m) }, copyJob{
			run:         r2,
			req:         ndjsonReq(r2),
			NotifyError: func(m string) { errs = append(errs, m) },
		})
	})
	waitMain(t, "refused copy", func() bool { return !copyBusy() })
	onMain(t, func() {
		if len(notes) != 0 || len(errs) != 1 || errs[0] != "Nothing copied: refused." {
			t.Errorf("refused copy: notes %q, errs %q", notes, errs)
		}
	})
}

// TestCopyShowsCopying checks a copy running past 250 ms says so, and
// then says it copied.
func TestCopyShowsCopying(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	open, _, started := gatedBuilds(t)

	var notes []string

	onMain(t, func() {
		startCopy(objc.Main, func(m string) { notes = append(notes, m) }, copyJob{run: r, req: ndjsonReq(r)})
	})
	<-started
	waitMain(t, "Copying…", func() bool { return len(notes) == 1 && notes[0] == "Copying…" })
	close(open)
	waitMain(t, "the outcome", func() bool { return len(notes) == 2 && notes[1] == "Copied." })
}

// TestCopyWindowClosed checks a copy whose window closed before it landed
// (its post skips the landing): the app no longer counts it as running,
// and the pasteboard keeps what it had.
func TestCopyWindowClosed(t *testing.T) {
	dir := t.TempDir()
	r := ordersRun(t, dir)

	defer r.Close()

	closedWindow := func(func()) {} // a closed window's Shell.main

	onMain(t, func() {
		appkit.CopyToPasteboard("before the copy")
		startCopy(closedWindow, nil, copyJob{run: r, req: ndjsonReq(r)})
	})

	deadline := time.Now().Add(10 * time.Second)

	for busy := true; busy; {
		onMain(t, func() { busy = copyBusy() })

		if busy && time.Now().After(deadline) {
			t.Fatal("the copy still counts as running after its window closed")
		}

		time.Sleep(10 * time.Millisecond)
	}

	var got string

	onMain(t, func() { got = appkit.PasteboardString() })

	if got != "before the copy" {
		t.Errorf("pasteboard %.40q, want it unchanged", got)
	}
}
