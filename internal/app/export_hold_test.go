package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/results"
)

// blockedExport starts an NDJSON export of r's grid to dir/name paused at
// rn.SetExportGate until release is closed. It waits until the export has
// entered the gate (holding r) before returning.
func blockedExport(t *testing.T, rn *Runner, r *Run, dir, name string) (<-chan ExportProgress, func(), func()) {
	t.Helper()

	entered := make(chan struct{})
	release := make(chan struct{})
	rn.SetExportGate(func(_ context.Context, _ string) error {
		close(entered)
		<-release

		return nil
	})
	t.Cleanup(func() { rn.SetExportGate(nil) })

	src, _, _ := RunExportSource(r, false)
	if src.Run != r {
		t.Fatalf("source = %+v, want the run", src)
	}

	done := make(chan ExportProgress, 1)
	cancel := rn.Export(src, filepath.Join(dir, name), export.NDJSON, export.Options{}, func(p ExportProgress) {
		if p.Done {
			done <- p
		}
	})

	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("export did not reach gate")
	}

	return done, cancel, func() { close(release) }
}

func waitExport(t *testing.T, done <-chan ExportProgress) ExportProgress {
	t.Helper()

	select {
	case p := <-done:
		return p
	case <-time.After(20 * time.Second):
		t.Fatal("export did not finish")
	}

	return ExportProgress{}
}

// TestExportSurvivesRunClose checks an export of a run's grid finishes
// when the run is closed (replaced) while the export runs, and that the
// spill file goes once it ends.
func TestExportSurvivesRunClose(t *testing.T) {
	spill, dir := t.TempDir(), t.TempDir()
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: spill})
	r := heldRun(t, &FakeBackend{}, spill)
	loaded, _, _ := r.Snapshot().Grid.Size()

	done, _, release := blockedExport(t, rn, r, dir, "out.ndjson")
	r.Close()

	if files := spillFiles(t, spill); len(files) != 1 {
		t.Fatalf("spill files while the export holds the run = %v", files)
	}

	release()

	p := waitExport(t, done)
	if p.Err != nil || p.Cancelled {
		t.Fatalf("export = %+v", p)
	}

	b, err := os.ReadFile(filepath.Join(dir, "out.ndjson"))
	if err != nil {
		t.Fatal(err)
	}

	if n := int64(strings.Count(string(b), "\n")); n != loaded || p.Rows != loaded {
		t.Errorf("exported %d lines, %d rows, want %d", n, p.Rows, loaded)
	}

	if files := spillFiles(t, spill); len(files) != 0 {
		t.Errorf("spill files after the export = %v", files)
	}
}

// TestExportCancelReleasesRun checks a cancelled export of a closed run
// releases its hold, so the spill file goes.
func TestExportCancelReleasesRun(t *testing.T) {
	spill, dir := t.TempDir(), t.TempDir()
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: spill})
	r := heldRun(t, &FakeBackend{}, spill)

	done, cancel, release := blockedExport(t, rn, r, dir, "out.ndjson")
	cancel()
	r.Close()
	release()

	if p := waitExport(t, done); !p.Cancelled {
		t.Fatalf("export = %+v, want cancelled", p)
	}

	if files := spillFiles(t, spill); len(files) != 0 {
		t.Errorf("spill files after the cancelled export = %v", files)
	}
}

// TestExportAfterClose checks an export of a closed run fails at once
// with ErrResultsClosed and writes nothing (control).
func TestExportAfterClose(t *testing.T) {
	spill, dir := t.TempDir(), t.TempDir()
	rn := NewRunner(RunnerOptions{Backend: &FakeBackend{}, Post: func(fn func()) { fn() }, SpillDir: spill})
	r := heldRun(t, &FakeBackend{}, spill)

	src, _, _ := RunExportSource(r, false)
	r.Close()

	p := runExport(t, rn, src, filepath.Join(dir, "out.ndjson"), export.NDJSON)
	if !errors.Is(p.Err, ErrResultsClosed) {
		t.Fatalf("export of a closed run = %+v, want ErrResultsClosed", p)
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left behind %v", entries)
	}
}

// TestRunExportSourceCoverage checks which source a run's export takes
// and whether it is a sample of the result.
func TestRunExportSourceCoverage(t *testing.T) {
	fields := []results.Field{{Name: "n", Type: "INT64"}}

	grid := func(rows int, complete bool) *results.Grid {
		var m results.MemoryStore

		g := results.NewGrid(fields, &m)
		data := make([][]any, rows)

		for i := range data {
			data[i] = []any{int64(i)}
		}

		results.AppendRows(g, &m, data)

		if complete {
			g.Finish(nil)
		}

		return g
	}

	table := &bq.TableRef{Project: "p", Dataset: "d", Table: "t"}

	cases := []struct {
		name    string
		snap    RunSnapshot
		storage bool
		table   bool
		want    Coverage
	}{
		{"inline", RunSnapshot{Grid: grid(25, true), TotalRows: 25}, false, false, Coverage{Loaded: 25, Total: 25}},
		{
			"rest with more",
			RunSnapshot{Grid: grid(10, true), TotalRows: 40, More: true},
			false, false,
			Coverage{Loaded: 10, Total: 40, Sample: true},
		},
		{
			"rest loading more",
			RunSnapshot{Grid: grid(10, true), TotalRows: 10, LoadingMore: true},
			false, false,
			Coverage{Loaded: 10, Total: 10, Sample: true},
		},
		{
			"storage with a table",
			RunSnapshot{Grid: grid(10, false), TotalRows: 40, ResultTable: table},
			true, true,
			Coverage{Loaded: 40, Total: 40},
		},
		{
			"table without storage",
			RunSnapshot{Grid: grid(10, true), TotalRows: 40, ResultTable: table},
			false, false,
			Coverage{Loaded: 10, Total: 40, Sample: true},
		},
		{"not complete", RunSnapshot{Grid: grid(10, false)}, false, false, Coverage{Loaded: 10, Sample: true}},
		{"no grid", RunSnapshot{}, false, false, Coverage{}},
	}

	for _, c := range cases {
		r := &Run{snap: c.snap}

		src, _, got := RunExportSource(r, c.storage)
		if got != c.want {
			t.Errorf("%s: coverage = %+v, want %+v", c.name, got, c.want)
		}

		if (src.Table != nil) != c.table || (src.Run != nil) != (!c.table && c.snap.Grid != nil) {
			t.Errorf("%s: source = %+v", c.name, src)
		}
	}

	if src, name, cov := RunExportSource(nil, true); src != (ExportSource{}) || name != "results" || cov != (Coverage{}) {
		t.Errorf("nil run: %+v %q %+v", src, name, cov)
	}
}
