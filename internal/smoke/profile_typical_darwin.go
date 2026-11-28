//go:build darwin

package smoke

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	// typicalStatements sizes the typical buffer: console worksheets and
	// Dataform files hold a few to a few dozen statements, so 40 shapes
	// (49 statements with the DECLARE and the SETs, 394 lines, 11 KB) make
	// a long working buffer that is still far from the 3000-statement
	// adversarial one.
	typicalStatements = 40
	// typicalCursor is the statement whose WHERE clause the inserts edit.
	typicalCursor  = 20
	typicalInserts = 100
	burstKeys      = 120
	burstGap       = 60 * time.Millisecond
	// settleQuiet is how long the bridge must stay silent before a burst
	// counts as settled.
	settleQuiet = time.Second
)

// typicalInsert is the text the inserts type, one character at a time.
const typicalInsert = " AND user_id IS NOT NULL"

// typicalShapes are the statement shapes the typical buffer cycles
// through; %[1]d is the statement number. The first shape carries the
// WHERE line the inserts edit (marked with %[2]s).
var typicalShapes = []string{
	`WITH daily AS (
  SELECT user_id, DATE(event_ts) AS day, COUNT(*) AS events
  FROM ` + "`bqui-demo.analytics.events`" + ` AS e
  WHERE e.event_ts >= TIMESTAMP '2026-01-01'%[2]s
  GROUP BY user_id, day
)
SELECT d.day, t.segment, SUM(d.events) AS events_%[1]d
FROM daily AS d
JOIN ` + "`proj.ds.table_%[1]d`" + ` AS t ON t.user_id = d.user_id
GROUP BY d.day, t.segment;`,
	`SELECT
  user_id,
  event_ts,
  ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY event_ts DESC) AS rn_%[1]d,
  LAG(event_ts) OVER (PARTITION BY user_id ORDER BY event_ts) AS prev_ts
FROM ` + "`bqui-demo.analytics.events`" + `
WHERE event_name = 'purchase'
QUALIFY rn_%[1]d <= 3;`,
	`SET min_day = DATE_SUB(CURRENT_DATE(), INTERVAL %[1]d DAY);
SELECT
  segment,
  COUNT(DISTINCT user_id) AS users,
  AVG(amount) AS avg_amount
FROM ` + "`proj.ds.table_%[1]d`" + `
WHERE day >= min_day AND amount > @threshold
GROUP BY segment
ORDER BY users DESC;`,
	`CREATE TEMP TABLE recent_%[1]d AS
SELECT
  user_id,
  MAX(event_ts) AS last_seen,
  COUNTIF(event_name = 'purchase') AS purchases
FROM ` + "`bqui-demo.analytics.events`" + `
WHERE event_ts >= TIMESTAMP_SUB(CURRENT_TIMESTAMP(), INTERVAL 30 DAY)
GROUP BY user_id;`,
	`MERGE ` + "`proj.ds.table_%[1]d`" + ` AS t
USING (
  SELECT user_id, SUM(amount) AS total
  FROM ` + "`bqui-demo.analytics.events`" + `
  GROUP BY user_id
) AS s
ON t.user_id = s.user_id
WHEN MATCHED THEN UPDATE SET total = s.total
WHEN NOT MATCHED THEN INSERT (user_id, total) VALUES (s.user_id, s.total);`,
}

// typicalSQL builds the typical buffer and returns the 0-based position
// at the end of the WHERE line of statement typicalCursor.
func typicalSQL() (sql string, line, character int) {
	const mark = "\x00"

	var b strings.Builder

	b.WriteString("DECLARE min_day DATE;\n\n")

	for i := range typicalStatements {
		m := ""
		if i == typicalCursor {
			m = mark
		}

		fmt.Fprintf(&b, typicalShapes[i%len(typicalShapes)], i, m)
		b.WriteString("\n\n")
	}

	before, after, _ := strings.Cut(b.String(), mark)
	line = strings.Count(before, "\n")
	character = len(before) - (strings.LastIndex(before, "\n") + 1)

	return before + after, line, character
}

// typicalPhase types 100 characters into the WHERE clause of a
// 40-statement buffer. An op is insert → change report; diag_* timings
// are insert → next publishDiagnostics.
func typicalPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	sql, line, char := typicalSQL()
	b := s.Editor.Bridge

	ph.count("doc_bytes", int64(len(sql)))
	ph.count("doc_lines", int64(strings.Count(sql, "\n")))
	setTextAndWait(s, ph, func() { s.Editor.SetTextAt(sql, line, char) })

	w := watchRelay(b)
	ops := make([]time.Duration, 0, typicalInserts)
	diags := make([]time.Duration, 0, typicalInserts)

	for i := range typicalInserts {
		ch := string(typicalInsert[i%len(typicalInsert)])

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
		len(ops), typicalStatements, strings.Count(sql, "\n"))
}

// burstPhase types 120 characters 60 ms apart without waiting, then
// waits for the bridge to settle: the counts show how bqls coalesces a
// typing burst.
func burstPhase(s *ui.Shell, ph *phaseRun) ([]time.Duration, string) {
	sql, line, char := typicalSQL()
	b := s.Editor.Bridge

	setTextAndWait(s, ph, func() { s.Editor.SetTextAt(sql, line, char) })

	var c0 int

	onMain(func() { c0 = s.Editor.Changes() })

	w := watchRelay(b)

	for i := range burstKeys {
		ch := string(typicalInsert[i%len(typicalInsert)])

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
