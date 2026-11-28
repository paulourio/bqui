//go:build darwin

package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// toolTimeout bounds each external tool (sample, vmmap, leaks, ps).
const toolTimeout = 2 * time.Minute

// BootProfile is the CPU profile file started by main before the shell is
// built (closed when the first profiled phase begins).
var BootProfile *os.File

// PhaseStats is what one profiled phase measured.
type PhaseStats struct {
	Name          string        `json:"name"`
	Wall          time.Duration `json:"wall"`
	Ops           int           `json:"ops"`
	OpMax         time.Duration `json:"op_max"`
	OpP50         time.Duration `json:"op_p50"`
	OpP95         time.Duration `json:"op_p95"`
	MainLagMax    time.Duration `json:"main_lag_max"`
	MainLagP99    time.Duration `json:"main_lag_p99"`
	MainLagN      int           `json:"main_lag_n"`
	TotalAllocMB  float64       `json:"total_alloc_mb"`
	Mallocs       uint64        `json:"mallocs"`
	NumGC         uint32        `json:"num_gc"`
	HeapAfterGCMB float64       `json:"heap_after_gc_mb"`
	HeapSysMB     float64       `json:"heap_sys_mb"`
	RSSMB         float64       `json:"rss_mb"`
	Note          string        `json:"note"`
}

// lagProbe measures how long a closure posted to the main thread waits.
type lagProbe struct {
	mu   sync.Mutex
	lags []time.Duration
	stop chan struct{}
	wg   sync.WaitGroup
}

func startLag() *lagProbe {
	p := &lagProbe{stop: make(chan struct{})}
	p.wg.Go(func() {
		for {
			select {
			case <-p.stop:
				return
			default:
			}

			t0 := time.Now()
			ch := make(chan struct{})

			objc.Main(func() { close(ch) })

			select {
			case <-ch:
			case <-time.After(10 * time.Second):
			}

			p.mu.Lock()
			p.lags = append(p.lags, time.Since(t0))
			p.mu.Unlock()
			time.Sleep(8 * time.Millisecond)
		}
	})

	return p
}

func (p *lagProbe) finish() (maxLag, p99 time.Duration, n int) {
	close(p.stop)
	p.wg.Wait()
	slices.Sort(p.lags)

	if len(p.lags) == 0 {
		return 0, 0, 0
	}

	return p.lags[len(p.lags)-1], p.lags[len(p.lags)*99/100], len(p.lags)
}

func rssMB() float64 {
	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout)
	defer cancel()

	//nolint:gosec // G204: fixed command, our own pid.
	out, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0
	}

	kb, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)

	return kb / 1024
}

type profiler struct {
	dir    string
	phases []PhaseStats
}

// phase runs fn under a CPU profile, lag probe and allocation accounting.
// fn returns per-operation latencies (optional) and a note.
func (pr *profiler) phase(name string, fn func() ([]time.Duration, string)) {
	if only := os.Getenv("BQUI_PROF_ONLY"); only != "" && !slices.Contains(strings.Split(only, ","), name) {
		return
	}

	phase(name)

	if BootProfile != nil {
		pprof.StopCPUProfile()
		_ = BootProfile.Close()
		BootProfile = nil
	}

	runtime.GC()

	var before runtime.MemStats

	runtime.ReadMemStats(&before)

	f, _ := os.Create(filepath.Join(pr.dir, "cpu-"+name+".pprof"))
	_ = pprof.StartCPUProfile(f)
	lag := startLag()
	t0 := time.Now()

	ops, note := fn()

	wall := time.Since(t0)
	lmax, lp99, ln := lag.finish()

	pprof.StopCPUProfile()
	_ = f.Close()

	var after runtime.MemStats

	runtime.ReadMemStats(&after)
	rss := rssMB()
	runtime.GC()

	var gc runtime.MemStats

	runtime.ReadMemStats(&gc)

	if hf, err := os.Create(filepath.Join(pr.dir, "heap-"+name+".pprof")); err == nil {
		_ = pprof.Lookup("heap").WriteTo(hf, 0)
		_ = hf.Close()
	}

	st := PhaseStats{
		Name: name, Wall: wall, Ops: len(ops), MainLagMax: lmax, MainLagP99: lp99, MainLagN: ln,
		TotalAllocMB:  float64(after.TotalAlloc-before.TotalAlloc) / (1 << 20),
		Mallocs:       after.Mallocs - before.Mallocs,
		NumGC:         after.NumGC - before.NumGC,
		HeapAfterGCMB: float64(gc.HeapAlloc) / (1 << 20),
		HeapSysMB:     float64(gc.HeapSys) / (1 << 20),
		RSSMB:         rss,
		Note:          note,
	}

	if len(ops) > 0 {
		slices.Sort(ops)
		st.OpMax, st.OpP50, st.OpP95 = ops[len(ops)-1], ops[len(ops)/2], ops[len(ops)*95/100]
	}

	pr.phases = append(pr.phases, st)
	fmt.Fprintf(os.Stderr, "profile %-14s wall=%v ops=%d p50=%v p95=%v max=%v lagMax=%v lagP99=%v alloc=%.1fMB mallocs=%d heap=%.1fMB rss=%.1fMB %s\n",
		name, wall.Round(time.Millisecond), st.Ops, st.OpP50, st.OpP95, st.OpMax, lmax, lp99, st.TotalAllocMB, st.Mallocs, st.HeapAfterGCMB, rss, note)
}

// timedMain runs fn on the main thread and returns how long it ran there,
// including a forced layout+display of the window (what a frame costs).
func timedMain(s *ui.Shell, fn func()) time.Duration {
	var d time.Duration

	onMain(func() {
		t0 := time.Now()

		fn()
		objc.Msg(s.Window, "layoutIfNeeded")
		objc.Msg(s.Window, "displayIfNeeded")

		d = time.Since(t0)
	})

	return d
}

func (pr *profiler) tool(name string, args ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout)
	defer cancel()

	//nolint:gosec // G204: fixed macOS tools (vmmap, sample, leaks) chosen by Profile.
	out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
	if err != nil {
		out = append(out, []byte("\nerror: "+err.Error())...)
	}

	_ = os.WriteFile(filepath.Join(pr.dir, name), out, 0o600)
}

// Profile drives a fixed workload through the real UI and writes CPU and
// heap profiles per phase plus profile.json to dir.
//
//nolint:funlen,gocognit,cyclop // one linear script
func Profile(s *ui.Shell, dir string, done func(error)) {
	pr := &profiler{dir: dir}
	pid := strconv.Itoa(os.Getpid())

	bootStart := time.Now()
	ready := s.Editor.WaitReady(editorReadyTimeout)

	pr.phase("idle", func() ([]time.Duration, string) {
		time.Sleep(3 * time.Second)

		return nil, fmt.Sprintf("editor ready=%v after %v", ready, time.Since(bootStart).Round(time.Millisecond))
	})

	pr.tool("vmmap-boot.txt", "vmmap", "--summary", pid)

	const bigSQL = "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 200000"

	var run *app.Run

	pr.phase("query", func() ([]time.Duration, string) {
		run = waitRun(s, func() { s.SelectTab(ui.TabResults); s.RunSQL(bigSQL) })
		if run == nil {
			return nil, "no run"
		}

		// Load every window.
		for range 200 {
			var more bool

			onMain(func() {
				_, more = s.Results.LoadedRows()
				run.FetchMore(1_000_000)
			})

			if !more {
				break
			}

			time.Sleep(50 * time.Millisecond)
		}

		waitMain(loadTimeout, func() bool { _, more := s.Results.LoadedRows(); return !more })

		var rows, lines int64

		onMain(func() {
			rows, _ = s.Results.LoadedRows()
			lines = int64(s.Results.Table.Rows())
		})

		return nil, fmt.Sprintf("rows=%d lines=%d", rows, lines)
	})

	pr.tool("vmmap-query.txt", "vmmap", "--summary", pid)

	var lines int

	onMain(func() { lines = s.Results.Table.Rows() })

	pr.phase("scroll-seq", func() ([]time.Duration, string) {
		var ops []time.Duration

		go pr.tool("sample-scroll.txt", "sample", pid, "6", "-mayDie")

		end := time.Now().Add(7 * time.Second)

		for row := 0; time.Now().Before(end); row += 37 {
			r := row % max(lines, 1)
			ops = append(ops, timedMain(s, func() { objc.Msg(s.Results.Table.View, "scrollRowToVisible:", int64(r)) }))
		}

		var made int

		onMain(func() {
			cols := objc.Send[int64](s.Results.Table.View, "numberOfColumns")
			for c := range cols {
				if objc.Msg(s.Results.Table.View, "viewAtColumn:row:makeIfNecessary:", c, int64(0), false) != objc.Nil {
					made++
				}
			}
		})

		return ops, fmt.Sprintf("steps=%d cellViewsRow0=%d", len(ops), made)
	})

	pr.phase("scroll-random", func() ([]time.Duration, string) {
		rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // deterministic workload
		ops := make([]time.Duration, 0, 400)

		for range 400 {
			r := rng.IntN(max(lines, 1))
			ops = append(ops, timedMain(s, func() { objc.Msg(s.Results.Table.View, "scrollRowToVisible:", int64(r)) }))
		}

		// Horizontal sweep.
		for range 5 {
			for _, c := range []string{"c9", "c0"} {
				ops = append(ops, timedMain(s, func() { s.Results.Table.ScrollToColumn(c) }))
			}
		}

		return ops, ""
	})

	pr.phase("autofit", func() ([]time.Duration, string) {
		ops := make([]time.Duration, 0, 10)
		for range 10 {
			ops = append(ops, timedMain(s, s.Results.AutoFit))
		}

		return ops, ""
	})

	pr.phase("copy", func() ([]time.Duration, string) {
		ops := make([]time.Duration, 0, 3)

		for range 3 {
			ops = append(ops, timedMain(s, func() {
				s.Results.Table.SelectRows(0, 20_000)
				objc.Msg(s.Results.Table.View, "copy:", objc.Nil)
			}))
		}

		onMain(func() { s.Results.Table.SelectRows(0, 0) })

		return ops, "20001 lines x3"
	})

	pr.phase("json", func() ([]time.Duration, string) {
		ops := []time.Duration{timedMain(s, func() { s.SelectTab(ui.TabJSON) })}
		rng := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // deterministic workload

		for range 300 {
			r := rng.IntN(200_000)
			ops = append(ops, timedMain(s, func() { objc.Msg(s.JSON.Table.View, "scrollRowToVisible:", int64(r)) }))
		}

		onMain(func() { s.SelectTab(ui.TabResults) })

		return ops, ""
	})

	pr.phase("explorer", func() ([]time.Duration, string) {
		m := s.Explorer.Model
		out := s.Explorer.Outline

		var ops []time.Duration

		var scale uint64

		onMain(func() {
			demo, _ := m.Find(app.FakeProject, "", "")
			m.Expand(demo)
			out.Expand(demo, false)
		})
		waitMain(loadTimeout, func() bool { id, ok := m.Find(app.FakeProject, app.FakeScaleDataset, ""); scale = id; return ok })
		ops = append(ops, timedMain(s, func() { m.Expand(scale); out.Expand(scale, false) }))
		waitMain(loadTimeout, func() bool { return m.Loaded(scale) })
		onMain(func() {})

		for _, q := range []string{"t", "ta", "tab", "tabl", "table", "table_1", "table_19", "table_199", "", "s", "sh", "sha", ""} {
			ops = append(ops, timedMain(s, func() { s.Explorer.SetFilter(q) }))
		}

		for i := range 60 {
			r := int64(i * 31)
			ops = append(ops, timedMain(s, func() { objc.Msg(out.View, "scrollRowToVisible:", r) }))
		}

		var rows int64

		onMain(func() { rows = out.Rows() })

		return ops, fmt.Sprintf("outline rows=%d", rows)
	})

	pr.phase("editor", func() ([]time.Duration, string) {
		var b strings.Builder
		for i := range 3000 {
			fmt.Fprintf(&b, "SELECT col_%d, SUM(x) AS s FROM `proj.ds.table_%d` WHERE y > %d GROUP BY 1;\n", i, i%50, i)
		}

		var c0 int

		onMain(func() { c0 = s.Editor.Changes() })
		onMain(func() { s.Editor.SetText(b.String()) })
		waitMain(loadTimeout, func() bool { return s.Editor.Changes() > c0 })

		ops := make([]time.Duration, 0, 300)

		for range 300 {
			var c int

			onMain(func() { c = s.Editor.Changes() })

			t0 := time.Now()

			onMain(func() { s.Editor.InsertText("x") })

			if !waitMain(loadTimeout, func() bool { return s.Editor.Changes() > c }) {
				return ops, "timed out waiting for change"
			}

			ops = append(ops, time.Since(t0))
		}

		return ops, "300 inserts into 3000-line doc (op = insert->Go change report)"
	})

	pr.phase("churn", func() ([]time.Duration, string) {
		ops := make([]time.Duration, 0, 20)

		for i := range 20 {
			t0 := time.Now()
			sql := fmt.Sprintf("SELECT order_id, created_at, customer, items, total FROM orders LIMIT %d", 20000+i)

			if r := waitRun(s, func() { s.RunSQL(sql) }); r == nil {
				return ops, "no run"
			}

			ops = append(ops, time.Since(t0))
		}

		return ops, "20 x 20k-row queries"
	})

	pr.phase("idle-after", func() ([]time.Duration, string) {
		time.Sleep(3 * time.Second)

		return nil, ""
	})

	pr.tool("vmmap-end.txt", "vmmap", "--summary", pid)
	pr.tool("leaks-end.txt", "leaks", pid)

	if f, err := os.Create(filepath.Join(dir, "allocs-end.pprof")); err == nil {
		_ = pprof.Lookup("allocs").WriteTo(f, 0)
		_ = f.Close()
	}

	b, _ := json.MarshalIndent(pr.phases, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "profile.json"), b, 0o600)

	done(nil)
}
