//go:build darwin

package smoke

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/workload"
)

// editorPoll is how often editor phases poll for reports: op latencies
// resolve to this, not to the 100 ms smoke poll.
const editorPoll = 10 * time.Millisecond

const methodDiagnostics = "textDocument/publishDiagnostics"

// sampleSecs is how long macOS sample records the editor phase.
const sampleSecs = 10

// backlogTimeout bounds the wait for diagnostics of a new text: a slow
// bqls may first work through every change queued by the previous phase
// (minutes, with bqlang v1.2.0 after the 3000-statement buffer).
const backlogTimeout = 5 * time.Minute

// waitEditor polls cond on the main thread every editorPoll until it
// holds or loadTimeout elapses.
func waitEditor(cond func() bool) bool { return waitEditorFor(loadTimeout, cond) }

func waitEditorFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		var ok bool

		onMain(func() { ok = cond() })

		if ok {
			return true
		}

		time.Sleep(editorPoll)
	}

	return false
}

// diagsRelayed returns how many diagnostics frames bqls has sent so far.
func diagsRelayed(b *editor.Bridge) int64 {
	return b.Stats().ServerByMethod[methodDiagnostics].N
}

// relayWatch measures the bridge and page traffic of one editor phase.
type relayWatch struct {
	p     *ui.EditorPane
	b     *editor.Bridge
	go0   editor.RelayStats
	sync0 ui.SyncStats
	js0   editor.PageStats
	js0e  error
}

func watchRelay(p *ui.EditorPane) *relayWatch {
	b := p.Bridge
	w := &relayWatch{p: p, b: b}
	_ = b.SetPageProfiling(true)
	w.js0, w.js0e = pageStats(b)
	b.ResetStatsMax()
	w.go0 = b.Stats()
	w.sync0 = p.SyncStats()

	return w
}

func pageStats(b *editor.Bridge) (editor.PageStats, error) {
	ctx, cancel := context.WithTimeout(context.Background(), loadTimeout)
	defer cancel()

	return b.PageStats(ctx)
}

// keyName turns a method into a count key ("textDocument/didChange" →
// "textDocument_didChange").
func keyName(k string) string { return strings.NewReplacer("/", "_", ":", "_").Replace(k) }

// finish records the deltas since watchRelay in ph.
func (w *relayWatch) finish(ph *phaseRun) {
	g := w.b.Stats().Sub(w.go0)
	js, err := pageStats(w.b)
	_ = w.b.SetPageProfiling(false)

	// How change reports carried the text; a resync means the edits
	// reported did not apply to Go's copy.
	sy := w.p.SyncStats()
	ph.count("change_full", int64(sy.Full-w.sync0.Full))
	ph.count("change_delta", int64(sy.Delta-w.sync0.Delta))
	ph.count("change_resync", int64(sy.Resyncs-w.sync0.Resyncs))

	if n := sy.Resyncs - w.sync0.Resyncs; n > 0 {
		ph.fail("%d change reports did not apply to Go's copy of the text", n)
	}

	ph.count("page_messages", g.PageMessages)
	ph.count("page_bytes", g.PageBytes)
	ph.count("server_frames", g.ServerFrames)
	ph.count("server_bytes", g.ServerBytes)
	ph.count("consumed", g.Consumed)
	ph.count("relayed", g.Relayed)
	ph.count("relayed_bytes", g.RelayedBytes)
	ph.count("flushes", g.Flushes)
	ph.count("max_eval_bytes", g.MaxEval)
	ph.timing("go_receive_sum", g.ReceiveTime)
	ph.timing("go_receive_max", g.ReceiveMax)
	ph.timing("go_flush_sum", g.FlushTime)
	ph.timing("go_flush_max", g.FlushMax)

	for k, v := range g.ServerByMethod {
		ph.count("srv."+keyName(k)+".n", v.N)
		ph.count("srv."+keyName(k)+".bytes", v.Bytes)
	}

	for k, v := range g.PageByMethod {
		ph.count("page."+keyName(k)+".n", v.N)
		ph.count("page."+keyName(k)+".bytes", v.Bytes)
	}

	if err != nil || w.js0e != nil {
		ph.fail("page stats: %v / %v", w.js0e, err)

		return
	}

	d := js.Sub(w.js0)
	ph.count("js_recv_calls", d.RecvCalls)
	ph.count("js_recv_envelopes", d.RecvEnvelopes)
	ph.count("js_posts", d.Posts)
	ph.count("js_post_chars", d.PostChars)
	ph.count("js_gutter_updates", d.GutterUpdates)
	ph.count("js_decorations", d.Decorations)
	ph.count("js_changes", d.Changes)
	ph.count("js_change_full", d.ChangeFull)
	ph.count("js_change_delta", d.ChangeDelta)
	ph.count("js_sums", d.Sums)
	ph.timing("js_sum_sum", ms(d.SumMs))
	ph.count("js_lag_samples", d.Lag.Samples)
	ph.count("js_lag_over_50ms", d.Lag.Over50)
	ph.count("js_lag_over_100ms", d.Lag.Over100)
	ph.timing("js_recv_sum", ms(d.RecvMs))
	ph.timing("js_recv_max", ms(d.RecvMaxMs))
	ph.timing("js_gutter_sum", ms(d.GutterMs))
	ph.timing("js_lag_max", ms(d.Lag.MaxMs))

	ph.count("js_diag_frames", d.Diag.N)
	ph.count("js_diag_chars", d.Diag.Chars)
	ph.count("js_diag_markers", d.Diag.MarkersN)
	ph.timing("js_diag_parse_sum", ms(d.Diag.ParseMs))
	ph.timing("js_diag_parse_max", ms(d.Diag.ParseMaxMs))
	ph.timing("js_diag_markers_sum", ms(d.Diag.MarkersMs))
	ph.timing("js_diag_markers_max", ms(d.Diag.MarkersMaxMs))

	for k, v := range d.RecvByKey {
		ph.count("js_recv."+keyName(k)+".n", v.N)
		ph.timing("js_recv."+keyName(k), ms(v.Ms))
	}
}

func ms(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

// setTextAndWait shows text and waits for bqls to publish diagnostics for
// it. setText is not an edit, so the page sends no change report; it
// does send the new text to bqls with a new document version, and only
// diagnostics for that version count (a late publish for the previous
// text must not end the wait).
func setTextAndWait(s *ui.Shell, ph *phaseRun, set func()) {
	b := s.Editor.Bridge

	var c0 int

	onMain(func() { c0 = s.Editor.Changes() })

	st0 := b.Stats()
	t0 := time.Now()

	onMain(set)

	var v int64

	ok := waitEditor(func() bool { v = b.Stats().DocVersion; return v != st0.DocVersion }) &&
		waitEditorFor(backlogTimeout, func() bool { return b.Stats().DiagVersion >= v })

	ph.timing("initial_wait", time.Since(t0))

	var c1 int

	onMain(func() { c1 = s.Editor.Changes() })

	ph.count("initial_change_reports", int64(c1-c0))
	ph.count("initial_doc_version", v)
	// Diagnostics frames that arrived during the wait besides the one for
	// the new text: publishes for the previous text.
	ph.count("initial_stale_diags", diagsRelayed(b)-st0.ServerByMethod[methodDiagnostics].N-1)

	if ok {
		ph.count("initial_wait_ok", 1)
	} else {
		ph.count("initial_wait_ok", 0)
		ph.fail("no diagnostics for the new text (document version %d)", v)
	}
}

// insertOps types each text with InsertText and waits for the change
// report; an op is insert → change report in Go.
func insertOps(s *ui.Shell, ph *phaseRun, texts []string) []time.Duration {
	ops := make([]time.Duration, 0, len(texts))

	for _, t := range texts {
		var c int

		onMain(func() { c = s.Editor.Changes() })

		t0 := time.Now()

		onMain(func() { s.Editor.InsertText(t) })

		if !waitEditor(func() bool { return s.Editor.Changes() > c }) {
			ph.fail("timed out waiting for change %d", len(ops))

			return ops
		}

		ops = append(ops, time.Since(t0))
	}

	ph.count("inserts", int64(len(ops)))

	return ops
}

// editorPhase types 300 characters into the 3000-statement buffer.
func (pr *profiler) editorPhase(s *ui.Shell, ph *phaseRun, pid string) ([]time.Duration, string) {
	setTextAndWait(s, ph, func() { s.Editor.SetText(workload.Big()) })

	// sample suspends the process to take stacks, so it overlaps (and
	// perturbs) the first sampleSecs of the measured inserts and lag.
	pr.toolAsync("sample-editor.txt", "sample", pid, strconv.Itoa(sampleSecs), "-mayDie")
	ph.count("sample_overlap_s", sampleSecs)

	w := watchRelay(s.Editor)
	ops := insertOps(s, ph, slices.Repeat([]string{"x"}, 300))
	w.finish(ph)

	return ops, fmt.Sprintf("300 inserts into 3000-line doc (op = insert->Go change report); "+
		"macOS sample runs during the first %d s", sampleSecs)
}
