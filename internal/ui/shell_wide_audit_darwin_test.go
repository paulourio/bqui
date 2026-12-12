//go:build darwin

package ui

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// TestShellWideAudit runs a Storage result of 120 columns and of 449 in
// the whole window and times what a person does with it (shellAudit). It
// prints each step and how much slower the wide result is; with 3.7 times
// the columns, more than about 4 times grows faster than the width. It
// asserts nothing. Run on the target:
//
//	BQUI_WIDE_AUDIT=1 ./internal_ui.test -test.run ShellWideAudit -test.v
func TestShellWideAudit(t *testing.T) {
	if os.Getenv("BQUI_WIDE_AUDIT") == "" {
		t.Skip("set BQUI_WIDE_AUDIT=1 to time a wide result in the whole window")
	}

	const rows = 1_200_000

	types := []string{"FLOAT", "FLOAT", "INTEGER", "FLOAT", "INTEGER"}
	shapes := []scrollProbeShape{
		{name: "120 cols", cols: 118, nullRate: 0.6, storage: true, rows: rows, types: types},
		{name: "449 cols", cols: 447, nullRate: 0.6, storage: true, rows: rows, types: types},
	}

	if os.Getenv("BQUI_AUDIT_WIDE_ONLY") != "" {
		shapes = shapes[1:]
	}

	shellAudit(t, shapes)
}

// TestShellLargeAudit runs results with large records in the whole
// window: arrays of hundreds of elements, arrays of structs, records of
// over 1 MB, alone and beside hundreds of scalar columns. It times the
// same steps as TestShellWideAudit against a plain wide control and
// asserts nothing. BQUI_AUDIT_SHAPES picks shapes by name (comma-separated).
//
//	BQUI_LARGE_AUDIT=1 ./internal_ui.test -test.run ShellLargeAudit -test.v
func TestShellLargeAudit(t *testing.T) {
	if os.Getenv("BQUI_LARGE_AUDIT") == "" {
		t.Skip("set BQUI_LARGE_AUDIT=1 to time large records in the whole window")
	}

	types := []string{"FLOAT", "FLOAT", "INTEGER", "FLOAT", "INTEGER"}
	floats := func(k, n int) []probeNested {
		out := make([]probeNested, k)
		for i := range out {
			out[i] = probeNested{kind: "floats", n: n}
		}

		return out
	}

	shapes := []scrollProbeShape{
		// The control: scalars only.
		{name: "scalar-449", cols: 447, nullRate: 0.6, storage: true, rows: 1_000_000, types: types},
		// 20 arrays of up to 300 floats beside 40 scalars: about 36 KB and
		// 150 to 300 lines a record.
		{name: "arrays-300", cols: 40, nullRate: 0.3, storage: true, rows: 1_000_000, types: types, nested: floats(20, 300)},
		// The same arrays beside 400 scalars.
		{name: "wide+arrays", cols: 400, nullRate: 0.6, storage: true, rows: 1_000_000, types: types, nested: floats(20, 300)},
		// Records of about 1.3 MB: two arrays of up to 20k structs and a
		// 200 KB string, past the 10,000 lines a row shows.
		{
			name: "mb-records", cols: 20, nullRate: 0.3, storage: true, rows: 20_000, types: types,
			nested: []probeNested{{kind: "structs", n: 20_000}, {kind: "structs", n: 20_000}, {kind: "text", n: 200_000}},
		},
	}

	if only := os.Getenv("BQUI_AUDIT_SHAPES"); only != "" {
		shapes = slices.DeleteFunc(shapes, func(s scrollProbeShape) bool { return !slices.Contains(strings.Split(only, ","), s.name) })
	}

	shellAudit(t, shapes)
}

// shellAudit runs each shape in a fresh window and times what a person
// does with it: the first rows, scrolling the grid (small steps, pages, a
// far jump and sideways), Select All, a row in the inspector, the next
// window of rows, text size, the JSON and Chart tabs, and running the
// query again. Steps that wait for background work also record the main
// thread's longest stall meanwhile. It prints one column per shape, and
// the Go heap and the process's resident size after each.
//
//nolint:cyclop,funlen,maintidx // one probe, step by step
func shellAudit(t *testing.T, shapes []scrollProbeShape) {
	t.Helper()

	reruns, _ := strconv.Atoi(os.Getenv("BQUI_AUDIT_RERUNS")) // extra re-runs, for sampling
	results := make([]map[string]time.Duration, len(shapes))

	var order []string

	for si, shape := range shapes {
		backend, opener := storageProbe(t, shape, shape.rows)
		fake := &app.FakeBackend{}

		var s *Shell

		onMain(t, func() {
			var err error

			s, err = NewShell(Options{
				Deterministic: true, Backend: fake, Queries: backend, Storage: opener, Jobs: fake,
				SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
			})
			if err != nil {
				t.Fatal(err)
			}

			objc.Msg(s.Window, "setFrame:display:", appkit.MakeRect(0, 0, 1600, 1000), true)
			objc.Msg(s.Window, "orderFront:", objc.Nil)
		})

		times := map[string][]time.Duration{}
		add := func(name string, d time.Duration) {
			if !slices.Contains(order, name) {
				order = append(order, name)
			}

			times[name] = append(times[name], d)
		}

		settle := func() {
			objc.Msg(s.Window, "layoutIfNeeded")
			objc.Msg(s.Window, "displayIfNeeded")
			objc.Msg(objc.Cls("CATransaction"), "flush")
		}

		timed := func(name string, fn func()) {
			onMain(t, func() {
				t0 := time.Now()

				fn()
				settle()
				add(name, time.Since(t0))
			})
		}

		// waited times fn plus the wait for done, polled on the main
		// thread, and the main thread's longest stall meanwhile.
		waited := func(name string, fn func(), done func() bool) {
			stop := make(chan struct{})
			lag := make(chan time.Duration, 1)

			go func() {
				var worst time.Duration

				for {
					select {
					case <-stop:
						lag <- worst

						return
					case <-time.After(5 * time.Millisecond):
					}

					t0 := time.Now()

					onMain(t, func() {})

					worst = max(worst, time.Since(t0))
				}
			}()

			t0 := time.Now()

			onMain(t, fn)

			ok := waitFor(3*time.Minute, func() bool {
				var d bool

				onMain(t, func() { d = done() })

				return d
			})

			onMain(t, settle)
			add(name, time.Since(t0))
			close(stop)
			add(name+": main stall", <-lag)

			if !ok {
				t.Errorf("%s: %s did not finish", shape.name, name)
			}
		}

		// paused reports whether the run holds more than from rows and its
		// fetch has stopped: the window is full (its rows or its bytes) or
		// the result complete.
		paused := func(from int64) bool {
			n, _ := s.Results.LoadedRows()
			snap, ok := s.Results.Snapshot()

			return ok && n > from && !snap.LoadingMore && (snap.More || snap.State == app.RunDone)
		}
		loaded := func() bool { return paused(0) }

		scrolls := func(name string, step func(k int) appkit.Point) {
			var ds []time.Duration

			for k := 1; k <= 30; k++ {
				onMain(t, func() {
					t0 := time.Now()

					appkit.ScrollDocumentTo(s.Results.Table.Scroll, step(k))
					settle()

					ds = append(ds, time.Since(t0))
				})
			}

			slices.Sort(ds)
			add(name+" p95", ds[len(ds)*95/100])
		}

		var page, docH float64

		waited("run to first window", func() { s.SelectTab(TabResults); s.RunSQL("SELECT id, name FROM wide") }, loaded)
		onMain(t, func() {
			page = objc.Send[appkit.Rect](objc.Msg(s.Results.Table.Scroll, "contentView"), "bounds").Size.Height
			docH = objc.Send[appkit.Rect](s.Results.Table.View, "frame").Size.Height
		})

		for range 3 {
			timed("idle frame", func() {})
		}

		scrolls("grid 40 pt down", func(k int) appkit.Point { return appkit.Point{Y: float64(k) * 40} })
		scrolls("grid page down", func(k int) appkit.Point { return appkit.Point{Y: float64(k) * page} })
		scrolls("grid far jumps", func(k int) appkit.Point {
			return appkit.Point{Y: docH * float64((k*7919)%30) / 31}
		})
		timed("grid back to top", func() { appkit.ScrollDocumentTo(s.Results.Table.Scroll, appkit.Point{}) })
		scrolls("grid 40 pt right", func(k int) appkit.Point { return appkit.Point{X: float64(k) * 40} })
		timed("grid back to left", func() { appkit.ScrollDocumentTo(s.Results.Table.Scroll, appkit.Point{}) })
		timed("grid select all", func() { objc.Msg(s.Results.Table.View, "selectAll:", objc.Nil) })
		timed("grid click a row", func() { s.Results.Table.SelectRows(3, 3) })
		timed("inspect a row", func() { s.Results.InspectCell(3, 5) })
		timed("text bigger", func() { s.stepZoom(app.ZoomResults, 1) })
		timed("text smaller", func() { s.stepZoom(app.ZoomResults, -1) })

		scrolls("grid page down (after zoom)", func(k int) appkit.Point { return appkit.Point{Y: float64(k) * page} })
		scrolls("grid far jumps (after zoom)", func(k int) appkit.Point {
			return appkit.Point{Y: docH * float64((k*7919)%30) / 31}
		})
		timed("grid back to top", func() { appkit.ScrollDocumentTo(s.Results.Table.Scroll, appkit.Point{}) })

		{
			var first int64

			onMain(t, func() { first, _ = s.Results.LoadedRows() })
			waited("next window loaded", func() { s.Results.Table.ScrollToEnd() }, func() bool { return paused(first) })
			timed("grid back to top", func() { appkit.ScrollDocumentTo(s.Results.Table.Scroll, appkit.Point{}) })
		}

		timed("JSON tab", func() { s.SelectTab(TabJSON) })

		var jsonSteps []time.Duration

		for k := 1; k <= 30; k++ {
			onMain(t, func() {
				t0 := time.Now()

				appkit.ScrollDocumentTo(s.JSON.Table.Scroll, appkit.Point{Y: float64(k) * 40})
				settle()

				jsonSteps = append(jsonSteps, time.Since(t0))
			})
		}

		slices.Sort(jsonSteps)
		add("JSON 40 pt down p95", jsonSteps[len(jsonSteps)*95/100])

		waited("Chart tab (built)", func() { s.SelectTab(TabChart) }, func() bool {
			c, _ := s.Chart.Built()

			return c != nil && !s.Chart.Running()
		})
		timed("Results tab", func() { s.SelectTab(TabResults) })

		for range 1 + reruns {
			waited("run again to first window", func() { s.RunSQL("SELECT id, name FROM wide") }, loaded)
		}

		onMain(t, func() {
			n, _ := s.Results.LoadedRows()
			add("rows loaded (as ms)", time.Duration(n)*time.Millisecond)
		})

		heap, rss := auditMemory()
		add("go heap MB (as ms)", time.Duration(heap>>20)*time.Millisecond)
		add("peak RSS MB (as ms)", time.Duration(rss>>20)*time.Millisecond)

		onMain(t, func() { objc.Msg(s.Window, "close") })

		med := map[string]time.Duration{}
		for k, v := range times {
			slices.Sort(v)
			med[k] = v[len(v)/2]
		}

		results[si] = med
	}

	var b strings.Builder

	fmt.Fprintf(&b, "shellaudit %-30s", "step")

	for _, sh := range shapes {
		fmt.Fprintf(&b, " %12s", sh.name)
	}

	b.WriteString("\n")

	for _, name := range order {
		fmt.Fprintf(&b, "shellaudit %-30s", name)

		for i := range shapes {
			if d, ok := results[i][name]; ok {
				fmt.Fprintf(&b, " %12s", d.Round(100*time.Microsecond))
			} else {
				fmt.Fprintf(&b, " %12s", "-")
			}
		}

		b.WriteString("\n")
	}

	fmt.Fprint(os.Stderr, b.String())
}

// auditMemory returns the Go heap in use after a collection and the
// process's peak resident size, in bytes.
func auditMemory() (heap, peakRSS uint64) {
	runtime.GC()

	var ms runtime.MemStats

	runtime.ReadMemStats(&ms)

	var ru syscall.Rusage

	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)

	return ms.HeapInuse, uint64(ru.Maxrss) // bytes on darwin
}
