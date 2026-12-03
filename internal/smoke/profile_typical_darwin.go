//go:build darwin

package smoke

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/ui"
	"github.com/paulourio/bqui/internal/workload"
)

const (
	typicalInserts = 100
	burstKeys      = 120
	burstGap       = 60 * time.Millisecond
	// settleQuiet is how long the bridge must stay silent before a burst
	// counts as settled.
	settleQuiet = time.Second
)

// typicalPhase types 100 characters into the WHERE clause of a
// 40-statement buffer. An op is insert → change report; diag_* timings
// are insert → next publishDiagnostics.
func typicalPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	sql, line, char := workload.Typical()
	b := s.Editor.Bridge

	ph.count("doc_bytes", int64(len(sql)))
	ph.count("doc_lines", int64(strings.Count(sql, "\n")))
	setTextAndWait(s, ph, func() { s.Editor.SetTextAt(sql, line, char) })

	w := watchRelay(s.Editor)
	ops := make([]time.Duration, 0, typicalInserts)
	diags := make([]time.Duration, 0, typicalInserts)

	for i := range typicalInserts {
		ch := string(workload.TypicalInsert[i%len(workload.TypicalInsert)])

		var c int

		onMain(func() { c = s.Editor.Changes() })

		d := relayed(b, methodDiagnostics)
		t0 := time.Now()

		onMain(func() { s.Editor.InsertText(ch) })

		var changed, diag time.Duration

		waitEditor(func() bool {
			if diag == 0 && relayed(b, methodDiagnostics) > d {
				diag = time.Since(t0)
			}

			if changed == 0 && s.Editor.Changes() > c {
				changed = time.Since(t0)
			}

			return changed > 0 && diag > 0
		})

		if changed == 0 {
			ph.fail("timed out waiting for change %d", i)

			break
		}

		ops = append(ops, changed)

		if diag > 0 {
			diags = append(diags, diag)
		}
	}

	w.finish(ph)
	ph.count("inserts", int64(len(ops)))
	ph.count("diag_seen", int64(len(diags)))
	recordDist(ph, "diag", diags)

	return ops, fmt.Sprintf("%d inserts into a %d-statement, %d-line doc (op = insert->Go change report)",
		len(ops), workload.TypicalShapes, strings.Count(sql, "\n"))
}

// burstPhase types 120 characters 60 ms apart without waiting, then
// waits for the bridge to settle: the counts show how bqls coalesces a
// typing burst.
func burstPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	sql, line, char := workload.Typical()
	b := s.Editor.Bridge

	setTextAndWait(s, ph, func() { s.Editor.SetTextAt(sql, line, char) })

	var c0 int

	onMain(func() { c0 = s.Editor.Changes() })

	w := watchRelay(s.Editor)

	for i := range burstKeys {
		ch := string(workload.TypicalInsert[i%len(workload.TypicalInsert)])

		onMain(func() { s.Editor.InsertText(ch) })
		time.Sleep(burstGap)
	}

	t0 := time.Now()

	if !waitEditor(func() bool { return s.Editor.Changes() > c0 }) {
		ph.fail("no change report after the burst")
	}

	ph.timing("last_key_to_change", time.Since(t0))

	if !waitQuiet(b) {
		ph.fail("bridge did not settle within %v", loadTimeout)
	}

	ph.timing("last_key_to_quiet", time.Since(t0)-settleQuiet)
	w.finish(ph)
	ph.count("keys", burstKeys)

	return nil, fmt.Sprintf("%d keys %v apart", burstKeys, burstGap)
}

// waitQuiet waits until bqls sent nothing for settleQuiet.
func waitQuiet(b *editor.Bridge) bool {
	deadline := time.Now().Add(loadTimeout)
	last, since := b.Stats().ServerFrames, time.Now()

	for time.Now().Before(deadline) {
		time.Sleep(editorPoll)

		if n := b.Stats().ServerFrames; n != last {
			last, since = n, time.Now()
		} else if time.Since(since) >= settleQuiet {
			return true
		}
	}

	return false
}

// recordDist records p50, p95 and max of ds under name.
func recordDist(ph *phaseRun, name string, ds []time.Duration) {
	if len(ds) == 0 {
		return
	}

	sorted := slices.Sorted(slices.Values(ds))
	ph.timing(name+"_p50", sorted[len(sorted)/2])
	ph.timing(name+"_p95", sorted[len(sorted)*95/100])
	ph.timing(name+"_max", sorted[len(sorted)-1])
}
