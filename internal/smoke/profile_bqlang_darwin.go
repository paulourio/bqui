//go:build darwin

package smoke

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqlang"

	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/workload"
)

// The doc-switch and wasm-stress phases check the memory bounds bqlang
// v1.14.0 asked bqui to confirm (bqlang docs/TODO.md): the retained heap
// across workbook document switches and window closes, and the parser's
// WASM memory with three windows on a large document.
const (
	docSwitches   = 60
	switchDocs    = 4
	switchDocSize = 240 << 10
	// switchSettle bounds the wait for a switched-to document's
	// diagnostics; a switch past it counts as unsettled.
	switchSettle = 30 * time.Second
	// dwellSwitches more switches each wait switchDwell first, as a person
	// reading a query does: past the page's model dispose delay (3 s), a
	// query it does not keep is opened in bqls again.
	dwellSwitches = 12
	switchDwell   = 3500 * time.Millisecond

	stressWindows  = 3 // the main window and two probe windows
	stressDocBytes = 695 << 10
	stressInserts  = 50

	// wasmReserveMin is the least the profile can read for googlesqlwasm2go's
	// 45,629,440-byte (43.52 MiB) reserve. A smaller reading means the
	// memory profile missed it, so a zero growth would prove nothing.
	wasmReserveMin = 45_000_000
)

// wasmMemory is the parser's live WASM linear memory, read from Go's
// memory profile as bqlang's measureWASMLinearMemory reads it: the initial
// reserve (NewWithWASIReserve) and what growth added (base.MemoryGrow,
// which never shrinks).
type wasmMemory struct{ reserve, grow int64 }

func readWASMMemory() wasmMemory {
	bqlang.ReclaimWASM()
	runtime.GC() // the profile shows the cycle before the last one

	var recs []runtime.MemProfileRecord

	n, _ := runtime.MemProfile(nil, false)

	for {
		recs = make([]runtime.MemProfileRecord, n+64)

		var ok bool
		if n, ok = runtime.MemProfile(recs, false); ok {
			recs = recs[:n]

			break
		}
	}

	var w wasmMemory

	for i := range recs {
		frames := runtime.CallersFrames(recs[i].Stack())

		for {
			f, more := frames.Next()
			if strings.Contains(f.Function, "NewWithWASIReserve") {
				w.reserve += recs[i].InUseBytes()

				break
			}

			if strings.Contains(f.Function, "base.MemoryGrow") {
				w.grow += recs[i].InUseBytes()

				break
			}

			if !more {
				break
			}
		}
	}

	return w
}

// countWASM records the WASM memory under label and fails the phase when
// it grew past the reserve or the reserve was not seen.
func countWASM(ph *phaseRun, label string) {
	w := readWASMMemory()
	ph.count(label+"_wasm_reserve_kb", w.reserve>>10)
	ph.count(label+"_wasm_grow_kb", w.grow>>10)

	if w.reserve < wasmReserveMin {
		ph.fail("%s: the memory profile shows %d bytes of WASM reserve, under %d: the reading proves nothing", label, w.reserve, wasmReserveMin)
	}

	if w.grow > 0 {
		ph.fail("%s: WASM memory grew %d KiB past the 43.52 MiB reserve", label, w.grow>>10)
	}
}

// docSwitchPhase fills switchDocs workbook queries with texts that share
// no statement, then switches between them docSwitches times, waiting for
// bqls' diagnostics after each. It samples the heap after a full GC at
// the start and every 15 switches; the ops are switch → diagnostics.
func docSwitchPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	paths := make([]string, 0, switchDocs)

	onMain(func() { s.NewWorkbook() })

	for i := range switchDocs {
		doc := workload.Sized(i*100_000, switchDocSize)

		var path string

		onMain(func() {
			if i > 0 {
				q, _ := s.Workspace.CurrentQuery()
				s.NewQueryIn(q.Workbook)
			}

			q, _ := s.Workspace.CurrentQuery()
			path = q.Path
			s.Editor.SetTextAt("", 0, 0)
			s.Editor.InsertText(doc)
		})

		if path == "" || !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == doc }) {
			ph.fail("query %d never held its text (path %q)", i, path)

			return nil, "setup failed"
		}

		paths = append(paths, path)
	}

	ops := make([]time.Duration, 0, docSwitches)
	unsettled, reopened := 0, 0

	for i := range docSwitches {
		if i%15 == 0 {
			sampleMemory(ph, fmt.Sprintf("switch%02d", i))
		}

		d, settled, again := timeSwitch(s, paths[i%switchDocs])
		ops = append(ops, d)
		unsettled += boolInt(!settled)
		reopened += boolInt(again)
	}

	sampleMemory(ph, fmt.Sprintf("switch%02d", docSwitches))

	dwell := make([]time.Duration, 0, dwellSwitches)
	dwellReopened := 0

	for i := range dwellSwitches {
		time.Sleep(switchDwell)

		d, settled, again := timeSwitch(s, paths[i%switchDocs])
		dwell = append(dwell, d)
		unsettled += boolInt(!settled)
		dwellReopened += boolInt(again)
	}

	sampleMemory(ph, "dwell")
	slices.Sort(dwell)
	ph.timing("dwell_p50", dwell[len(dwell)/2])
	ph.timing("dwell_max", dwell[len(dwell)-1])
	ph.count("switches", int64(len(ops)))
	ph.count("switches_unsettled", int64(unsettled))
	ph.count("switches_reopened", int64(reopened))
	ph.count("dwell_reopened", int64(dwellReopened))

	return ops, fmt.Sprintf("%d switches among %d queries of %d KiB, %d reopened in bqls; then %d after %v each, %d reopened, median %v; op = switch → shown, and diagnostics when reopened",
		docSwitches, switchDocs, switchDocSize>>10, reopened, dwellSwitches, switchDwell, dwellReopened,
		dwell[len(dwell)/2].Round(time.Millisecond))
}

// timeSwitch opens the workbook query at path and returns how long it
// took to be ready, whether it got there within switchSettle, and whether
// the page opened it in bqls again. The page has shown the query once a
// flush sent after the switch comes back. A query whose model it had let
// go is opened in bqls again (didOpen) and is ready once bqls sends its
// diagnostics; one it kept has them already.
func timeSwitch(s *ui.Shell, path string) (d time.Duration, settled, reopened bool) {
	b := s.Editor.Bridge
	n0, o0 := diagsRelayed(b), opensSent(b)
	t0 := time.Now()

	onMain(func() { s.OpenLibraryQuery(path) })

	settled = editorFlushed(s.Editor, switchSettle)
	if settled && opensSent(b) > o0 {
		reopened = true
		settled = waitEditorFor(switchSettle, func() bool { return diagsRelayed(b) > n0 })
	}

	return time.Since(t0), settled, reopened
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

// opensSent counts the didOpen notifications the page sent to bqls.
func opensSent(b *editor.Bridge) int64 {
	return b.Stats().PageByMethod["textDocument/didOpen"].N
}

// editorFlushed asks p's page to flush and reports whether it answered
// within timeout: the page has handled every message sent before.
func editorFlushed(p *ui.EditorPane, timeout time.Duration) bool {
	done := make(chan struct{})

	onMain(func() { p.Flush(func() { close(done) }) })

	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// wasmStressPhase opens two probe windows, loads a 695 KB document into
// all three editors and types into each, then reads the WASM memory and
// the heap, closes the probes and reads them again.
func wasmStressPhase(s *ui.Shell, ph *phaseRun, pid int) ([]time.Duration, string) {
	countWASM(ph, "start")
	sampleMemory(ph, "start")

	probes := make([]*ui.ProbeWindow, 0, stressWindows-1)

	defer func() {
		onMain(func() {
			for _, p := range probes {
				_ = p.Close()
			}
		})
	}()

	editors := []*ui.EditorPane{s.Editor}

	for range stressWindows - 1 {
		var (
			p   *ui.ProbeWindow
			err error
		)

		onMain(func() { p, err = s.OpenProbeWindow() })

		if err != nil {
			ph.fail("open probe window: %v", err)

			return nil, "no probe"
		}

		probes = append(probes, p)

		if !p.Editor.WaitReady(editorReadyTimeout) {
			ph.fail("probe editor not ready after %v", editorReadyTimeout)

			return nil, "probe not ready"
		}

		editors = append(editors, p.Editor)
	}

	doc := workload.Sized(0, stressDocBytes)
	ops := make([]time.Duration, 0, stressWindows*stressInserts)

	for i, ed := range editors {
		if !loadAndWait(ed, doc) {
			ph.fail("window %d: no diagnostics for the %d KiB document", i+1, len(doc)>>10)

			return ops, "load failed"
		}
	}

	for i, ed := range editors {
		got, ok := typeInto(ed, stressInserts)
		ops = append(ops, got...)

		if !ok {
			ph.fail("window %d: timed out after %d inserts", i+1, len(got))

			return ops, "typing failed"
		}
	}

	countWASM(ph, "open")
	sampleMemory(ph, "open")
	recordFootprints(ph, s, probes[0], pid)

	onMain(func() {
		for _, p := range probes {
			if err := p.Close(); err != nil {
				ph.fail("close probe: %v", err)
			}
		}
	})

	// Drop every reference to the closed windows, so the closed sample
	// shows what they leave behind and not what this function holds.
	clear(probes)
	clear(editors)

	probes = nil // the deferred close has nothing left to close

	time.Sleep(5 * time.Second) // WebKit ends the processes asynchronously
	countWASM(ph, "closed")
	sampleMemory(ph, "closed")

	return ops, fmt.Sprintf("%d windows on a %d KiB document, %d inserts each; op = insert → change report",
		stressWindows, len(doc)>>10, stressInserts)
}

// corpusInserts is how many keys the editor-corpus phase types; each one
// makes bqpls republish every diagnostic of the document.
const corpusInserts = 20

// corpusPhase loads bqlang's lint corpus document (workload.Corpus, from
// the folder in BQUI_PROF_CORPUS) and types corpusInserts keys, waiting
// for each republish. It measures what a full publishDiagnostics costs
// the page, for bqlang's delta-protocol decision: the page's js_diag_*
// counts. The ops are insert → diagnostics relayed in Go.
func corpusPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	dir := os.Getenv("BQUI_PROF_CORPUS")
	if dir == "" {
		return nil, "skipped: no BQUI_PROF_CORPUS (make vm-profile PROFILE_CORPUS=…)"
	}

	schemas, err := os.MkdirTemp("", "bqui-corpus-schemas")
	if err != nil {
		ph.fail("schema folder: %v", err)

		return nil, ""
	}

	defer func() { _ = os.RemoveAll(schemas) }()

	doc, err := workload.Corpus(dir, workload.BigStatements, schemas)
	if err != nil {
		ph.fail("corpus: %v", err)

		return nil, ""
	}

	ph.count("doc_bytes", int64(len(doc)))
	setTextAndWait(s, ph, func() { s.Editor.SetText(doc) })

	b := s.Editor.Bridge
	w := watchRelay(s.Editor)
	ops := make([]time.Duration, 0, corpusInserts)

	for i := range corpusInserts {
		d := diagsRelayed(b)
		t0 := time.Now()

		onMain(func() { s.Editor.InsertText("x") })

		if !waitEditorFor(switchSettle, func() bool { return diagsRelayed(b) > d }) {
			ph.fail("no diagnostics after insert %d", i)

			break
		}

		ops = append(ops, time.Since(t0))
	}

	time.Sleep(2 * time.Second) // the last markers settle on the page
	w.finish(ph)

	if ph.counts["js_diag_frames"] == 0 || ph.counts["js_diag_markers"] == 0 {
		ph.fail("the page timed %d diagnostics frames and %d marker changes; want both above 0",
			ph.counts["js_diag_frames"], ph.counts["js_diag_markers"])
	}

	return ops, fmt.Sprintf("%d inserts into the %d KiB lint corpus document; op = insert → diagnostics relayed",
		corpusInserts, len(doc)>>10)
}

// loadAndWait sets ed's text and waits for bqls' diagnostics of that
// version, as typeBigDoc does.
func loadAndWait(ed *ui.EditorPane, doc string) bool {
	b := ed.Bridge
	st0 := b.Stats()

	onMain(func() { ed.SetText(doc) })

	var v int64

	return waitEditor(func() bool { v = b.Stats().DocVersion; return v != st0.DocVersion }) &&
		waitEditorFor(backlogTimeout, func() bool { return b.Stats().DiagVersion >= v })
}

// typeInto types n keys into ed, waiting for each change report.
func typeInto(ed *ui.EditorPane, n int) ([]time.Duration, bool) {
	ops := make([]time.Duration, 0, n)

	for range n {
		var c int

		onMain(func() { c = ed.Changes() })

		t0 := time.Now()

		onMain(func() { ed.InsertText("x") })

		if !waitEditor(func() bool { return ed.Changes() > c }) {
			return ops, false
		}

		ops = append(ops, time.Since(t0))
	}

	return ops, true
}
