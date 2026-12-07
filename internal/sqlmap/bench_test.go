package sqlmap

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/plan"
)

// fixtureSQL is the statement of internal/plan/testdata/job.json.
const fixtureSQL = "WITH w AS (SELECT word, corpus, word_count, ROW_NUMBER() OVER (PARTITION BY corpus ORDER BY word_count DESC) AS rk " +
	"FROM `bigquery-public-data.samples.shakespeare`), nc AS (SELECT word, COUNT(DISTINCT corpus) AS n " +
	"FROM `bigquery-public-data.samples.shakespeare` GROUP BY word), top AS (SELECT corpus, ARRAY_AGG(word ORDER BY rk LIMIT 5) AS words " +
	"FROM w WHERE rk <= 5 GROUP BY corpus), common AS (SELECT word FROM nc WHERE n > 30) " +
	"SELECT t.corpus, ANY_VALUE(t.words) AS words, COUNT(DISTINCT c.word) AS shared, APPROX_QUANTILES(w.word_count, 4) AS q " +
	"FROM top t JOIN w ON w.corpus = t.corpus JOIN common c ON c.word = w.word GROUP BY t.corpus ORDER BY shared DESC"

// analytic is one generated analytic statement of about size bytes:
// CTEs with wide select lists, aggregates, joins and CASEs.
func analytic(size int) string {
	var b strings.Builder

	b.WriteString("WITH ")

	i := 0
	for b.Len() < size-600 {
		if i > 0 {
			b.WriteString(",\n")
		}

		fmt.Fprintf(&b, "c%d AS (\n  SELECT k, ", i)

		for j := range 12 {
			fmt.Fprintf(&b, "SUM(CASE WHEN col_%d > %d THEN amount_%d ELSE 0 END) AS s_%d_%d, ", j, j, j, i, j)
		}

		fmt.Fprintf(&b, "COUNT(DISTINCT user_id) AS u_%d\n  FROM `proj-x.dataset_%d.events_%d` AS e\n"+
			"  JOIN proj-x.dims.users_%d AS d USING (k)\n  WHERE e.dt BETWEEN '2026-01-01' AND '2026-12-31'\n  GROUP BY k\n)", i, i%7, i, i%5)
		i++
	}

	b.WriteString("\nSELECT c0.k")

	for j := 1; j < i; j++ {
		fmt.Fprintf(&b, ", c%d.u_%d", j, j)
	}

	b.WriteString("\nFROM c0")

	for j := 1; j < i; j++ {
		fmt.Fprintf(&b, " LEFT JOIN c%d USING (k)", j)
	}

	b.WriteString("\nORDER BY 1 DESC\nLIMIT 100")

	return b.String()
}

func BenchmarkMapPlan(b *testing.B) {
	d, err := Index(fixtureSQL)
	if err != nil {
		b.Fatal(err)
	}

	stages := make([][]string, MaxMapStages)
	for i := range stages {
		stages[i] = []string{"READ: $1:word, $2:corpus | FROM bigquery-public-data.samples.shakespeare", "AGGREGATE: GROUP BY $3 := $1 | $4 := COUNT($2)"}
	}

	fixture := loadCase(b, "testdata/corpus/c01-fixture.json").plan()

	for _, c := range []struct {
		name string
		p    *plan.Plan
	}{{"fixture", fixture}, {"2000stages", mkPlan(stages...)}} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				if _, err := d.MapPlan(b.Context(), c.p); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkIndex(b *testing.B) {
	for _, c := range []struct {
		name, sql string
	}{
		{"fixture", fixtureSQL},
		{"64KiB", analytic(64 << 10)},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.sql)))

			for b.Loop() {
				if _, err := Index(c.sql); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
