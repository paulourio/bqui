//go:build darwin

package smoke

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/export"
	"github.com/paulourio/bqui/internal/ui"
)

const replacedSQL = "SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5000"

// replacedResult captures an export of a run that a new run replaces
// (and closes) while the export is still writing.
type replacedResult struct {
	SpillFile       string // the replaced run's spill file
	HeldWhileExport bool   // it existed after the run was replaced
	ClosedRefused   bool   // the replaced run's Hold failed with ErrResultsClosed
	Lines           int64
	Done            bool
	Err, Status     string
	GoneAfterwards  bool // the spill file went once the export ended
	SetupErr        string
}

// resultSpills lists the app's result spill files (cmd/bqui spillDir).
// Smoke runs route spills into filepath.Join(dir, "spills") when dir is
// non-empty; fall back to the default user cache only if that folder does
// not exist.
func resultSpills(dir string) []string {
	if dir != "" {
		spills := filepath.Join(dir, "spills")
		if st, err := os.Stat(spills); err == nil && st.IsDir() {
			files, _ := filepath.Glob(filepath.Join(spills, "bqui-result-*.spill"))

			return files
		}
	}

	base, err := os.UserCacheDir()
	if err != nil {
		return nil
	}

	files, _ := filepath.Glob(filepath.Join(base, "bqui", "results", "bqui-result-*.spill"))

	return files
}

// exportReplacedFlow runs the 5,000-row query, starts an NDJSON export
// paused at Runner.SetExportGate, then runs the query again, which closes
// the first run. The export must still finish with every row, and the
// first run's spill file must go only after it.
func exportReplacedFlow(s *ui.Shell, dir string) replacedResult {
	var r replacedResult

	before := resultSpills(dir)

	old := waitRun(s, func() { s.RunSQL(replacedSQL) })
	if old == nil {
		r.SetupErr = "the query did not start"

		return r
	}

	for _, f := range resultSpills(dir) {
		if !slices.Contains(before, f) {
			r.SpillFile = f
		}
	}

	path := filepath.Join(dir, "replaced.ndjson")
	defer os.Remove(path)

	entered := make(chan struct{})
	release := make(chan struct{})

	var (
		enterOnce   sync.Once
		releaseOnce sync.Once
	)

	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	s.Runner.SetExportGate(func(ctx context.Context, _ string) error {
		enterOnce.Do(func() { close(entered) })

		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(loadTimeout):
			return errors.New("export gate timed out")
		}
	})

	defer func() {
		unblock()
		s.Runner.SetExportGate(nil)
	}()

	waitRun(s, func() {
		src, _, _ := app.RunExportSource(s.Results.Current(), false)
		s.ExportTo(src, path, export.NDJSON, export.Options{}, nil)
		s.RunSQL(replacedSQL) // Show closes the old run off the main thread
	})

	// Wait for the export goroutine to reach the gate (bounded by
	// loadTimeout so a failed ExportTo never hangs indefinitely).
	select {
	case <-entered:
	case <-time.After(loadTimeout):
		r.SetupErr = "export did not reach gate"

		return r
	}

	// Close has begun once Hold is refused; a hold taken before that is
	// given back at once.
	r.ClosedRefused = waitMain(loadTimeout, func() bool {
		rel, err := old.Hold()
		if err == nil {
			rel()
		}

		return errors.Is(err, app.ErrResultsClosed)
	})

	_, err := os.Stat(r.SpillFile)
	r.HeldWhileExport = r.SpillFile != "" && err == nil

	unblock()

	r.Done = waitMain(loadTimeout, func() bool { return s.LastExport().Done && s.LastExport().Path == path })
	onMain(func() {
		r.Status = s.Message().Text
		if err := s.LastExport().Err; err != nil {
			r.Err = err.Error()
		}
	})

	if b, err := os.ReadFile(path); err == nil {
		r.Lines = int64(strings.Count(string(b), "\n"))
	}

	r.GoneAfterwards = waitMain(loadTimeout, func() bool {
		_, err := os.Stat(r.SpillFile)

		return os.IsNotExist(err)
	})

	return r
}

func exportReplacedChecks(rep *Report, r replacedResult) {
	rep.check("export-replaced-run",
		r.SetupErr == "" && r.ClosedRefused && r.HeldWhileExport && r.Done && r.Err == "" && r.Lines == 5000 && r.GoneAfterwards,
		"setup %q; closed %v, spill %q kept while exporting %v, done %v, %d lines, err %q, status %q, spill gone after %v",
		r.SetupErr, r.ClosedRefused, filepath.Base(r.SpillFile), r.HeldWhileExport, r.Done, r.Lines, r.Err, r.Status, r.GoneAfterwards)
}
