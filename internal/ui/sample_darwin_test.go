//go:build darwin

package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/objc"
)

// TestResultsSampleNote checks the note under the status line: hidden at
// first, shown after a Copy All of a result with rows left on the server
// (in app.SampleNote's words), and cleared when the pane shows another
// run.
func TestResultsSampleNote(t *testing.T) {
	r := ordersRun(t, t.TempDir()) // the first 10,000 of 25,000 rows
	defer r.Close()

	cov := app.SnapshotCoverage(r.Snapshot())
	want := app.SampleNote("Copy All copied", cov)

	if !cov.Sample || want == "" {
		t.Fatalf("coverage %+v is not a sample", cov)
	}

	var p *ResultsPane

	onMain(t, func() {
		p = newResultsPane(objc.Main)
		keepView(p.View)
		p.Notify = func(string) {}
		p.Show(r)

		if got := p.SampleNote(); got != "" {
			t.Errorf("note before any copy: %q", got)
		}

		p.RunMenuItem("Copy All as NDJSON", 0, "")
	})
	waitMain(t, "the sample note", func() bool { return !copyBusy() && p.SampleNote() == want })

	other := ordersRun(t, t.TempDir())
	defer other.Close()

	onMain(t, func() {
		p.Show(other)

		if got := p.SampleNote(); got != "" {
			t.Errorf("note after Show: %q", got)
		}
	})
}

// TestJSONSampleNote checks the JSON tab's strip after its Copy All, and
// that a new result clears it.
func TestJSONSampleNote(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	want := app.SampleNote("Copy All copied", app.SnapshotCoverage(r.Snapshot()))
	if want == "" {
		t.Fatal("the first window is not a sample")
	}

	s := &Shell{}

	onMain(t, func() {
		s.Results = newResultsPane(objc.Main)
		s.Results.Notify = func(string) {}
		s.JSON = newJSONPane(nil, nil, nil, s.Results)
		s.JSON.notifyHook = func(string) {}
		keepView(s.Results.View)
		keepView(s.JSON.View)
		s.Results.Show(r)
		s.JSON.Update(r.Snapshot())

		if got := s.JSON.SampleNote(); got != "" {
			t.Errorf("strip before any copy: %q", got)
		}

		s.JSON.RunMenuItem("Copy All as NDJSON", -1)
	})
	waitMain(t, "the JSON sample strip", func() bool { return !copyBusy() && s.JSON.SampleNote() == want })

	onMain(t, func() {
		s.JSON.Update(app.RunSnapshot{Grid: memGrid(t, 3, "n")})

		if got := s.JSON.SampleNote(); got != "" {
			t.Errorf("strip after a new grid: %q", got)
		}
	})
}

// TestExportSampleSuffix checks the status suffix of an export of a run
// whose rows remain on the server (More, no table), and none for a table
// export or a whole result.
func TestExportSampleSuffix(t *testing.T) {
	r := ordersRun(t, t.TempDir())
	defer r.Close()

	_, _, cov := app.RunExportSource(r, false)

	if got, want := exportSampleSuffix("r.csv", &cov), " · Sample: r.csv holds the first 10,000 of 25,000 rows."; got != want {
		t.Errorf("suffix %q, want %q", got, want)
	}

	if got := exportSampleSuffix("t.csv", nil); got != "" {
		t.Errorf("table export suffix %q", got)
	}

	whole := app.Coverage{Loaded: 5, Total: 5}
	if got := exportSampleSuffix("w.csv", &whole); got != "" {
		t.Errorf("whole result suffix %q", got)
	}
}
