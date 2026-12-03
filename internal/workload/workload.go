// Package workload builds the SQL buffers the editor profiles and the
// LSP relay census type into, so both measure the same documents.
package workload

import (
	"fmt"
	"strings"
)

const (
	// TypicalShapes sizes the typical buffer: console worksheets and
	// Dataform files hold a few to a few dozen statements, so 40 shapes
	// (49 statements with the DECLARE and the SETs, 394 lines, 11 KB) make
	// a long working buffer that is still far from the 3000-statement
	// adversarial one.
	TypicalShapes = 40
	// typicalCursor is the shape whose WHERE clause the inserts edit.
	typicalCursor = 20
	// BigStatements is the size of the adversarial buffer.
	BigStatements = 3000
)

// TypicalInsert is the text typed into the typical buffer, one character
// at a time.
const TypicalInsert = " AND user_id IS NOT NULL"

// Big is the adversarial buffer: 3000 one-line statements.
func Big() string {
	var b strings.Builder
	for i := range BigStatements {
		bigStatement(&b, i)
	}

	return b.String()
}

// Sized holds Big's statements numbered from first on, as many as reach
// minBytes. Different first values give texts that share no statement,
// so bqpls analyzes each anew.
func Sized(first, minBytes int) string {
	var b strings.Builder
	for i := first; b.Len() < minBytes; i++ {
		bigStatement(&b, i)
	}

	return b.String()
}

func bigStatement(b *strings.Builder, i int) {
	fmt.Fprintf(b, "SELECT col_%d, SUM(x) AS s FROM `proj.ds.table_%d` WHERE y > %d GROUP BY 1;\n", i, i%50, i)
}

// shapes are the statement shapes the typical buffer cycles
// through; %[1]d is the statement number. The first shape carries the
// WHERE line the inserts edit (marked with %[2]s).
var shapes = []string{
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

// Typical builds the typical buffer and returns the 0-based position at
// the end of the WHERE line of shape typicalCursor.
func Typical() (sql string, line, character int) {
	const mark = "\x00"

	var b strings.Builder

	b.WriteString("DECLARE min_day DATE;\n\n")

	for i := range TypicalShapes {
		m := ""
		if i == typicalCursor {
			m = mark
		}

		fmt.Fprintf(&b, shapes[i%len(shapes)], i, m)
		b.WriteString("\n\n")
	}

	before, after, _ := strings.Cut(b.String(), mark)
	line = strings.Count(before, "\n")
	character = len(before) - (strings.LastIndex(before, "\n") + 1)

	return before + after, line, character
}
