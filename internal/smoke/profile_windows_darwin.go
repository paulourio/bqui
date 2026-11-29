//go:build darwin

package smoke

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"

	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/workload"
)

// probeInserts is how many keystrokes the second window types, as the
// editor phase does in the first.
const probeInserts = 300

var footprintRe = regexp.MustCompile(`Footprint: ([0-9.]+) (KB|MB|GB)`)

// footprintKB is the physical footprint of pid (what Activity Monitor
// shows) from macOS footprint(1), or -1 when it cannot be read.
func footprintKB(pid int) int64 {
	if pid <= 0 {
		return -1
	}

	ctx, cancel := context.WithTimeout(context.Background(), toolTimeout)
	defer cancel()

	//nolint:gosec // G204: the fixed macOS footprint tool on a pid.
	out, err := exec.CommandContext(ctx, "footprint", strconv.Itoa(pid)).Output()
	if err != nil {
		return -1
	}

	m := footprintRe.FindSubmatch(out)
	if m == nil {
		return -1
	}

	v, _ := strconv.ParseFloat(string(m[1]), 64)

	switch string(m[2]) {
	case "MB":
		v *= 1 << 10
	case "GB":
		v *= 1 << 20
	}

	return int64(v)
}

// recordFootprints counts the footprint of bqui and of each editor's
// WebKit process.
func recordFootprints(ph *phaseRun, s *ui.Shell, probe *ui.ProbeWindow, pid int) {
	var mainWeb, probeWeb int

	onMain(func() {
		mainWeb = s.Editor.WebProcessID()
		if probe != nil {
			probeWeb = probe.Editor.WebProcessID()
		}
	})

	ph.count("footprint_bqui_kb", footprintKB(pid))
	ph.count("footprint_web_main_kb", footprintKB(mainWeb))

	if probe != nil {
		ph.count("footprint_web_probe_kb", footprintKB(probeWeb))
	}
}

// windowPhases measures what a second window adds: "window-1" records the
// one-window footprint after the editor phases, "window-2" opens a probe
// window (editor, bqls and WebKit process of its own) and types into the
// same 3000-line document there, and "window-2-closed" closes it again.
func (pr *profiler) windowPhases(s *ui.Shell, pid int) {
	pr.phase("window-1", func(ph *phaseRun) ([]time.Duration, string) {
		recordFootprints(ph, s, nil, pid)

		return nil, "one window, after the editor phases"
	})

	var probe *ui.ProbeWindow

	pr.phase("window-2", func(ph *phaseRun) ([]time.Duration, string) {
		var err error

		onMain(func() { probe, err = s.OpenProbeWindow() })

		if err != nil {
			ph.fail("open probe window: %v", err)

			return nil, "no probe"
		}

		if !probe.Editor.WaitReady(editorReadyTimeout) {
			ph.fail("probe editor not ready after %v", editorReadyTimeout)

			return nil, "probe not ready"
		}

		ops := typeBigDoc(ph, probe.Editor)

		ph.count("probe_inserts", int64(len(ops)))
		recordFootprints(ph, s, probe, pid)

		return ops, fmt.Sprintf("second window: %d inserts into the 3000-line doc", len(ops))
	})

	pr.phase("window-2-closed", func(ph *phaseRun) ([]time.Duration, string) {
		if probe == nil {
			return nil, "no probe"
		}

		var webPID int

		onMain(func() {
			webPID = probe.Editor.WebProcessID()
			if err := probe.Close(); err != nil {
				ph.fail("close probe: %v", err)
			}
		})

		probe = nil

		time.Sleep(5 * time.Second) // WebKit ends the process asynchronously

		recordFootprints(ph, s, nil, pid)
		ph.count("probe_web_exited", boolCount(footprintKB(webPID) < 0))

		return nil, "second window closed"
	})
}

// typeBigDoc loads the 3000-line document into ed and waits until its
// bqls has diagnostics for it (setText is not an edit, so the page reports
// no change), then types probeInserts keys, waiting for each change report.
func typeBigDoc(ph *phaseRun, ed *ui.EditorPane) []time.Duration {
	b := ed.Bridge
	st0 := b.Stats()

	onMain(func() { ed.SetText(workload.Big()) })

	var v int64

	if !waitEditor(func() bool { v = b.Stats().DocVersion; return v != st0.DocVersion }) ||
		!waitEditorFor(backlogTimeout, func() bool { return b.Stats().DiagVersion >= v }) {
		ph.fail("probe: no diagnostics for the 3000-line document (version %d)", v)

		return nil
	}

	ops := make([]time.Duration, 0, probeInserts)

	for i := range probeInserts {
		var c int

		onMain(func() { c = ed.Changes() })

		t0 := time.Now()

		onMain(func() { ed.InsertText("x") })

		if !waitEditor(func() bool { return ed.Changes() > c }) {
			ph.fail("probe: timed out waiting for change %d", i)

			return ops
		}

		ops = append(ops, time.Since(t0))
	}

	return ops
}

func boolCount(b bool) int64 {
	if b {
		return 1
	}

	return 0
}
