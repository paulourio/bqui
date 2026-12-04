package lineage

import (
	"fmt"
	"strings"
)

// genStatement builds one CREATE TEMP TABLE statement with nCTE chained
// CTEs, each with a wide select list, a join and an IN subquery (the
// 2026-12-03 lineage probe's generator). temp names the table t<i>.
func genStatement(i, nCTE int) string {
	var b strings.Builder

	fmt.Fprintf(&b, "CREATE TEMP TABLE t%d AS\nWITH ", i)

	for c := range nCTE {
		if c > 0 {
			b.WriteString(",\n")
		}

		src := fmt.Sprintf("proj.ds.src_%d_%d", i, c)
		if c > 0 {
			src = fmt.Sprintf("c%d", c-1)
		}

		fmt.Fprintf(&b, "c%d AS (\n  SELECT a.id, a.k, ", c)

		for e := range 12 {
			fmt.Fprintf(&b, "SAFE_CAST(a.f%d AS INT64) + COALESCE(b.g%d, 0) * %d AS x%d, ", e, e, e, e)
		}

		fmt.Fprintf(&b, "CASE WHEN a.k > 3 THEN 'a' ELSE 'b' END AS kk\n  FROM %s a\n  JOIN proj.dim.d%d b USING (id)\n  WHERE a.id IN (SELECT id FROM proj.ds.allow_%d)\n)", src, c, c)
	}

	fmt.Fprintf(&b, "\nSELECT id FROM c%d", nCTE-1)

	return b.String()
}

// genScript is n statements of nCTE CTEs each.
func genScript(n, nCTE int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = genStatement(i, nCTE)
	}

	return out
}

// nestedSelect is a query with n nested scalar subqueries.
func nestedSelect(n int) string {
	return "SELECT " + strings.Repeat("(SELECT ", n) + "1 FROM t" + strings.Repeat(")", n)
}
