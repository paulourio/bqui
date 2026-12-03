package smoke

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/fakeacp"
	"github.com/paulourio/bqui/internal/ui"
)

// Compose profile: a query just under the 256 KiB send limit, answered
// with a whole-document edit, so each answer's check formats about
// 240 KiB twice, the case where the parser's memory grew for good.
const (
	profileComposeBytes  = 240 << 10
	profileComposeRounds = 3
	profileComposeChunk  = 4 << 10
	profileComposeSettle = 3 * time.Second
)

// profileComposeDoc is about n bytes of formatted statements.
func profileComposeDoc(n int) string {
	var b strings.Builder

	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "WITH orders_%[1]d AS (\nSELECT order_id, customer_id, order_amt\n  FROM orders\n"+
			" WHERE order_id > %[1]d\n)\nSELECT customer_id,\n       COUNT(*) AS order_qty,\n"+
			"       SUM(order_amt) AS total_amt\n  FROM orders_%[1]d\n GROUP BY customer_id\n"+
			" ORDER BY total_amt DESC\n LIMIT 100;\n\n", i)
	}

	return b.String()
}

// profileComposeScript streams the edited document back in 4 KiB chunks,
// for every turn.
func profileComposeScript(answer string) fakeacp.Script {
	chunks := []string{"<summary>Lowered the first limit.</summary>\n<replace_document>\n"}
	for len(answer) > 0 {
		n := min(profileComposeChunk, len(answer))
		chunks = append(chunks, answer[:n])
		answer = answer[n:]
	}

	chunks = append(chunks, "</replace_document>")

	return fakeacp.Script{SessionCaps: []string{"delete"}, Turns: []fakeacp.Turn{{Chunks: chunks, ChunkDelayMS: 10}}}
}

// sampleMemory records the heap (which holds the parser's WASM memory)
// after a full collection, and the process RSS, under label.
func sampleMemory(ph *phaseRun, label string) {
	runtime.GC()
	runtime.GC()

	var m runtime.MemStats

	runtime.ReadMemStats(&m)
	ph.count(label+"_heap_alloc_kb", int64(m.HeapAlloc>>10))
	ph.count(label+"_heap_inuse_kb", int64(m.HeapInuse>>10))
	ph.count(label+"_heap_sys_kb", int64(m.HeapSys>>10))
	ph.count(label+"_rss_kb", int64(rssMB()*1024))
}

// composePhase loads the query, lets bqpls analyze it, then runs
// profileComposeRounds Composes that each review and discard a
// whole-document edit. The ops are Send-to-review times.
func composePhase(s *ui.Shell, dir string, ph *phaseRun) ([]time.Duration, string) {
	doc := profileComposeDoc(profileComposeBytes)
	answer := strings.Replace(doc, "LIMIT 100;", "LIMIT 10;", 1)

	user, _, err := composeSetup(dir, profileComposeScript(answer))
	if err != nil {
		ph.fail("setup: %v", err)

		return nil, ""
	}

	defer func() { _ = os.Remove(user) }()

	onMain(s.ApplyUserSettings)
	sampleMemory(ph, "base")

	onMain(func() { s.Editor.SetTextAt("", 0, 0); s.Editor.InsertText(doc) })

	if !waitMain(loadTimeout, func() bool { return s.Workspace.Tab().SQL == doc }) {
		ph.fail("the query never reached the workspace")

		return nil, ""
	}

	time.Sleep(profileComposeSettle) // bqpls analyzes the new text
	sampleMemory(ph, "doc")

	var r composeResult

	d := composeDriver{s: s, dir: dir, r: &r}
	ops := make([]time.Duration, 0, profileComposeRounds)

	var last composeBox

	for i := range profileComposeRounds {
		d.probe("open", "")
		d.until(func(b composeBox) bool { return b.Agent != nil || b.Phase == "stopped" })

		t0 := time.Now()

		d.probe("send", "lower the first limit")

		last = d.until(settled)
		if last.Phase != "review" {
			ph.fail("round %d: phase %q, error %+v, probe %s", i+1, last.Phase, last.Error, r.Err)

			break
		}

		ops = append(ops, time.Since(t0))
		last = d.probe("discard", "")

		sampleMemory(ph, fmt.Sprintf("round%d", i+1))
	}

	ph.count("page_renders", int64(last.Perf.Renders))
	ph.timing("page_render_max", msDuration(last.Perf.RenderMax))
	ph.timing("page_render_total", msDuration(last.Perf.RenderMs))
	ph.count("page_applies", int64(last.Perf.Applies))
	ph.timing("page_apply_max", msDuration(last.Perf.ApplyMax))

	return ops, fmt.Sprintf("%d x %d KiB replace_document", len(ops), profileComposeBytes>>10)
}

func msDuration(ms float64) time.Duration { return time.Duration(ms * float64(time.Millisecond)) }
