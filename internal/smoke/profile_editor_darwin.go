//go:build darwin

package smoke

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/ui"
)

// editorPoll is how often editor phases poll for reports: op latencies
// resolve to this, not to the 100 ms smoke poll.
const editorPoll = 10 * time.Millisecond

const methodDiagnostics = "textDocument/publishDiagnostics"

// waitMainEvery polls cond on the main thread every interval until it
// holds or timeout elapses.
func waitMainEvery(timeout, every time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		var ok bool

		onMain(func() { ok = cond() })

		if ok {
			return true
		}

		time.Sleep(every)
	}

	return false
}

// relayed returns how many frames of method bqls has sent so far.
func relayed(b *editor.Bridge, method string) int64 {
	return b.Stats().ServerByMethod[method].N
}

// waitRelayed waits until bqls sent more than n frames of method.
func waitRelayed(b *editor.Bridge, method string, n int64) bool {
	return waitMainEvery(loadTimeout, editorPoll, func() bool { return relayed(b, method) > n })
}

// relayWatch measures the bridge and page traffic of one editor phase.
type relayWatch struct {
	b    *editor.Bridge
	go0  editor.RelayStats
	js0  editor.PageStats
	js0e error
}

func watchRelay(b *editor.Bridge) *relayWatch {
	w := &relayWatch{b: b}
	_ = b.SetPageProfiling(true)
	w.js0, w.js0e = pageStats(b)
	b.ResetStatsMax()
	w.go0 = b.Stats()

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
	ph.count("js_lag_samples", d.Lag.Samples)
	ph.count("js_lag_over_50ms", d.Lag.Over50)
	ph.count("js_lag_over_100ms", d.Lag.Over100)
	ph.timing("js_recv_sum", ms(d.RecvMs))
	ph.timing("js_recv_max", ms(d.RecvMaxMs))
	ph.timing("js_gutter_sum", ms(d.GutterMs))
	ph.timing("js_lag_max", ms(d.Lag.MaxMs))

	for k, v := range d.RecvByKey {
		ph.count("js_recv."+keyName(k)+".n", v.N)
		ph.timing("js_recv."+keyName(k), ms(v.Ms))
	}
}

func ms(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

// setTextAndWait shows text and waits for bqls to publish diagnostics for
// it. setText is not an edit, so the page sends no change report.
func setTextAndWait(s *ui.Shell, ph *phaseRun, set func()) {
	b := s.Editor.Bridge

	var c0 int

	onMain(func() { c0 = s.Editor.Changes() })

	d0 := relayed(b, methodDiagnostics)
	t0 := time.Now()

	onMain(set)

	ok := waitRelayed(b, methodDiagnostics, d0)
	ph.timing("initial_wait", time.Since(t0))

	var c1 int

	onMain(func() { c1 = s.Editor.Changes() })

	ph.count("initial_change_reports", int64(c1-c0))

	if ok {
		ph.count("initial_wait_ok", 1)
	} else {
		ph.count("initial_wait_ok", 0)
		ph.fail("no diagnostics after setting the text")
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

		if !waitMainEvery(loadTimeout, editorPoll, func() bool { return s.Editor.Changes() > c }) {
			ph.fail("timed out waiting for change %d", len(ops))

			return ops
		}

		ops = append(ops, time.Since(t0))
	}

	ph.count("inserts", int64(len(ops)))

	return ops
}

// bigEditorSQL is the adversarial buffer: 3000 one-line statements.
func bigEditorSQL() string {
	var b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&b, "SELECT col_%d, SUM(x) AS s FROM `proj.ds.table_%d` WHERE y > %d GROUP BY 1;\n", i, i%50, i)
	}

	return b.String()
}

// editorPhase types 300 characters into the 3000-statement buffer.
func (pr *profiler) editorPhase(s *ui.Shell, ph *phaseRun, pid string) ([]time.Duration, string) {
	setTextAndWait(s, ph, func() { s.Editor.SetText(bigEditorSQL()) })

	go pr.tool("sample-editor.txt", "sample", pid, "10", "-mayDie")

	w := watchRelay(s.Editor.Bridge)
	ops := insertOps(s, ph, slices.Repeat([]string{"x"}, 300))
	w.finish(ph)

	return ops, "300 inserts into 3000-line doc (op = insert->Go change report)"
}
