package sqlmap

import (
	"slices"
	"strings"
	"testing"
)

func TestP07ThreeWaySelfJoinControls(t *testing.T) {
	t.Parallel()

	// Ambiguous 3-way self-join: all three READs list identical columns
	// without a distinguishing WHERE filter, so assignReads() cannot
	// attribute aliases and neither JOIN may guess.
	sql := "SELECT a.word, b.word, c.word FROM `" + shk + "` a " +
		"JOIN `" + shk + "` b ON a.corpus = b.corpus " +
		"JOIN `" + shk + "` c ON a.corpus = c.corpus"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:word, $2:corpus", "FROM " + shk},
		{"READ", "$10:word, $11:corpus", "FROM " + shk + "__1_"},
		{"READ", "$20:word, $21:corpus", "FROM " + shk + "__2_"},
		{"JOIN", "$30 := $1, $31 := $10", "INNER HASH JOIN ALL  WITH ALL  ON $2 = $11"},
		{"JOIN", "$40 := $30, $41 := $20", "INNER HASH JOIN ALL  WITH ALL  ON $2 = $21"},
		{"WRITE", "$30, $31, $41", "TO __stage00_output"},
	}}))

	noBoxIn(t, got, "S00", "Join")
	noBoxIn(t, got, "S00", "Table")
}

func TestP09UnnestBoolControls(t *testing.T) {
	t.Parallel()

	const ga = "bigquery-public-data.google_analytics_sample.ga_sessions_20170801"

	// Positive control: p09-unnest UNNEST-expanded bare boolean filter.
	p09 := loadCase(t, "testdata/corpus/p09-unnest.json")
	p09Lines := mapLines(t, p09.SQL, p09.plan())
	if !containsLine(p09Lines, `S00 Filter "h.isEntrance" @142`) {
		t.Errorf("p09 bare bool = %q", p09Lines)
	}

	// Positive control: direct (non-UNNEST) bare boolean column.
	got := mapLines(t, "SELECT a FROM `"+shk+"` WHERE flag", stagesPlan([]string{"S00: Input"}, []steps{{
		{"READ", "$1:a, $2:flag", "FROM " + shk},
		{"FILTER", "$2"},
		{"WRITE", "$1", "TO __stage00_output"},
	}}))
	if !containsLine(got, `S00 Filter "flag" @63`) {
		t.Errorf("direct bare bool = %q", got)
	}

	// Negative control: non-UNNEST bare bool with undefined plan var must not match.
	got = mapLines(t, "SELECT a FROM `"+shk+"` WHERE flag", stagesPlan([]string{"S00: Input"}, []steps{{
		{"READ", "$1:a, $2:flag", "FROM " + shk},
		{"FILTER", "$99"},
		{"WRITE", "$1", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Filter")

	// Negative control: two UNNEST bare boolean predicates -> ambiguous, draws neither.
	got = mapLines(t, "SELECT h.hitNumber FROM `"+ga+"` t CROSS JOIN UNNEST(t.hits) AS h WHERE h.isEntrance AND h.isExit",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$1:hits.hitNumber, $2:hits.isEntrance, $3:hits.isExit", "FROM " + ga},
			{"FILTER", "$10"},
			{"WRITE", "$11", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Filter")

	// Negative control: wrong UNNEST array path -> must not match.
	got = mapLines(t, "SELECT h.hitNumber FROM `"+ga+"` t CROSS JOIN UNNEST(t.other) AS h WHERE h.isEntrance",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$1:other.hitNumber, $2:hits.isEntrance", "FROM " + ga},
			{"FILTER", "$10"},
			{"WRITE", "$11", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Filter")

	// Negative control: foreign stage must not draw weak UNNEST filter.
	got = mapLines(t, "SELECT h.hitNumber FROM `"+ga+"` t CROSS JOIN UNNEST(t.hits) AS h WHERE h.isEntrance",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$2:hits.isEntrance", "FROM proj.ds.other_table"},
			{"FILTER", "$10"},
			{"WRITE", "$10", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Filter")
}

func TestP21QualifyControls(t *testing.T) {
	t.Parallel()

	// Positive control: traced PARTITION BY / ORDER BY disambiguates two
	// identical-shape QUALIFY predicates and draws a strong Filter box.
	sql := "WITH a AS (SELECT corpus, word FROM `" + shk + "` QUALIFY ROW_NUMBER() OVER (PARTITION BY corpus ORDER BY word_count DESC) = 1), " +
		"b AS (SELECT corpus, word FROM `" + shk + "` QUALIFY ROW_NUMBER() OVER (PARTITION BY word ORDER BY word_count DESC) = 1) " +
		"SELECT corpus, word FROM a UNION ALL SELECT corpus, word FROM b"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Qualify"}, []steps{{
		{"READ", "$1:word, $2:word_count, $3:corpus", "FROM " + shk},
		{"FILTER", "equal($10, 1)"},
		{"ANALYTIC_FUNCTION", "$10 := ROW_NUMBER() OVER (PARTITION BY $3 ORDER BY $2 DESC)"},
		{"WRITE", "$1, $3", "TO __stage00_output"},
	}}))

	if !containsLine(got, `S00 Filter "ROW_NUMBER() OVER (PARTITION BY corpus ORDER BY word_count DESC) = 1" @87`) {
		t.Errorf("traced QUALIFY = %q", got)
	}

	if strings.Contains(strings.Join(got, "\n"), " weak") {
		t.Errorf("traced QUALIFY unexpectedly weak: %q", got)
	}

	// Negative control: FILTER equal($10, 1) must not box an unrelated WHERE x = 1.
	got = mapLines(t, "SELECT corpus FROM `"+shk+"` WHERE word_count = 1",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$1:word, $2:word_count, $3:corpus", "FROM " + shk},
			{"FILTER", "equal($10, 1)"},
			{"ANALYTIC_FUNCTION", "$10 := ROW_NUMBER() OVER (PARTITION BY $22 ORDER BY $21 DESC)"},
			{"WRITE", "$3", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Filter")

	// Negative control: foreign stage must not draw weak QUALIFY filter.
	got = mapLines(t, "SELECT corpus FROM `"+shk+"` QUALIFY ROW_NUMBER() OVER (PARTITION BY corpus ORDER BY word_count DESC) = 1",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$1:word, $2:word_count, $3:corpus", "FROM proj.ds.base_table"},
			{"FILTER", "equal($10, 1)"},
			{"ANALYTIC_FUNCTION", "$10 := ROW_NUMBER() OVER (PARTITION BY $22 ORDER BY $21 DESC)"},
			{"WRITE", "$3", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Filter")
}

func TestP37SafeCastControls(t *testing.T) {
	t.Parallel()

	// Negative control: plain CAST stays unboxed even if plan uses CAST or SAFE_EXPR(CAST).
	for _, expr := range []string{"$10 := CAST($1 AS STRING)", "$10 := SAFE_EXPR(CAST($1 AS STRING))"} {
		got := mapLines(t, "SELECT CAST(corpus_date AS STRING) FROM `"+shk+"`",
			stagesPlan([]string{"S00: Input"}, []steps{{
				{"READ", "$1:corpus_date", "FROM " + shk},
				{"COMPUTE", expr},
				{"WRITE", "$10", "TO __stage00_output"},
			}}))
		noBoxIn(t, got, "S00", "Function")
	}

	// Negative control: two SAFE_CASTs on the same column -> ambiguous, draws neither.
	got := mapLines(t, "SELECT SAFE_CAST(corpus_date AS STRING), SAFE_CAST(corpus_date AS INT64) FROM `"+shk+"`",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$1:corpus_date", "FROM " + shk},
			{"COMPUTE", "$10 := SAFE_EXPR(CAST($1 AS STRING))"},
			{"WRITE", "$10", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Function")

	// Negative control: SAFE_CAST over another table does not box this table's SAFE_CAST.
	got = mapLines(t, "SELECT SAFE_CAST(corpus_date AS STRING) FROM `"+shk+"` UNION ALL SELECT corpus FROM `"+shkDates+"`",
		stagesPlan([]string{"S00: Input"}, []steps{{
			{"READ", "$1:corpus_date", "FROM " + shkDates},
			{"COMPUTE", "$10 := SAFE_EXPR(CAST($1 AS STRING))"},
			{"WRITE", "$10", "TO __stage00_output"},
		}}))
	noBoxIn(t, got, "S00", "Function")
}

func TestP38P39FoldedReadControls(t *testing.T) {
	t.Parallel()

	// Positive control: reversed argument order less($21, $20) with omitted READ.
	sql := "SELECT a.word FROM `" + shk + "` a CROSS JOIN `" + shk + "` b WHERE a.word_count < b.word_count"
	got := mapLines(t, sql, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:word, $2:word_count", "FROM " + shk, "(1 similar table omitted)"},
		{"FILTER", "less($21, $20)"},
		{"JOIN", "$20 := $2, $21 := $10, $22 := $1", "CROSS ALL  WITH ALL "},
		{"WRITE", "$22", "TO __stage00_output"},
	}}))
	if !containsLine(got, `S00 Filter "a.word_count < b.word_count" @126`) {
		t.Errorf("folded reversed filter = %q", got)
	}

	// Negative control: without "(1 similar table omitted)", incomplete $21 must NOT match.
	got = mapLines(t, sql, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:word, $2:word_count", "FROM " + shk},
		{"FILTER", "less($20, $21)"},
		{"JOIN", "$20 := $2, $21 := $10, $22 := $1", "CROSS ALL  WITH ALL "},
		{"WRITE", "$22", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Filter")

	// Negative control: even with omitted READ, EndInternal (__BROADCAST0) must NOT match.
	got = mapLines(t, sql, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:word, $2:word_count", "FROM " + shk, "(1 similar table omitted)"},
		{"READ", "$10", "FROM __BROADCAST0"},
		{"FILTER", "less($20, $21)"},
		{"JOIN", "$20 := $2, $21 := $10, $22 := $1", "CROSS ALL  WITH ALL "},
		{"WRITE", "$22", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Filter")

	// Negative controls: under omitted READ, less($20, $21) with undefined $21
	// must NOT match same-source or arithmetic predicates like a.word_count < a.word_count + 1.
	for _, predSQL := range []string{
		"SELECT a.word FROM `" + shk + "` a CROSS JOIN `" + shk + "` b WHERE a.word_count < a.word_count + 1",
		"SELECT a.word FROM `" + shk + "` a CROSS JOIN `" + shk + "` b WHERE a.word_count < b.word_count + 1",
		"SELECT a.word FROM `" + shk + "` a CROSS JOIN `" + shk + "` b WHERE a.word_count < a.word_count",
	} {
		got = mapLines(t, predSQL, stagesPlan([]string{"S00: Join+"}, []steps{{
			{"READ", "$1:word, $2:word_count", "FROM " + shk, "(1 similar table omitted)"},
			{"FILTER", "less($20, $21)"},
			{"JOIN", "$20 := $2, $21 := $10, $22 := $1", "CROSS ALL  WITH ALL "},
			{"WRITE", "$22", "TO __stage00_output"},
		}}))
		noBoxIn(t, got, "S00", "Filter")
	}

	// Negative controls: under omitted READ, coalesce($70, $71) with undefined
	// $71 must NOT match single-source or nested-operator COALESCE expressions.
	for _, fnSQL := range []string{
		"SELECT COALESCE(a.corpus, 'x') FROM (SELECT DISTINCT corpus FROM `" + shk + "`) a FULL JOIN (SELECT DISTINCT corpus FROM `" + shk + "`) b ON a.corpus = b.corpus",
		"SELECT COALESCE(a.corpus, a.corpus || 'x') FROM (SELECT DISTINCT corpus FROM `" + shk + "`) a FULL JOIN (SELECT DISTINCT corpus FROM `" + shk + "`) b ON a.corpus = b.corpus",
		"SELECT COALESCE(a.corpus, a.corpus) FROM (SELECT DISTINCT corpus FROM `" + shk + "`) a FULL JOIN (SELECT DISTINCT corpus FROM `" + shk + "`) b ON a.corpus = b.corpus",
	} {
		got = mapLines(t, fnSQL, stagesPlan([]string{"S00: Join+"}, []steps{{
			{"READ", "$1:corpus", "FROM " + shk, "(1 similar table omitted)"},
			{"COMPUTE", "$20 := coalesce($70, $71)"},
			{"JOIN", "$70 := $1, $71 := $10", "FULL OUTER HASH JOIN ALL  WITH ALL  ON $1 = $10"},
			{"WRITE", "$20", "TO __stage00_output"},
		}}))
		noBoxIn(t, got, "S00", "Function")
	}

	// Negative control: COALESCE without omitted READ must NOT match when $71 is undefined.
	coal2 := "SELECT COALESCE(a.corpus, b.corpus) FROM (SELECT DISTINCT corpus FROM `" + shk + "`) a " +
		"FULL JOIN (SELECT DISTINCT corpus FROM `" + shk + "`) b ON a.corpus = b.corpus"
	got = mapLines(t, coal2, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:corpus", "FROM " + shk},
		{"COMPUTE", "$20 := coalesce($70, $71)"},
		{"JOIN", "$70 := $1, $71 := $10", "FULL OUTER HASH JOIN ALL  WITH ALL  ON $1 = $10"},
		{"WRITE", "$20", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Function")

	// Control: check p15-union-all omitted branch filter remains unboxed.
	p15 := loadCase(t, "testdata/corpus/p15-union-all.json")
	p15Lines := mapLines(t, p15.SQL, p15.plan())
	if slices.ContainsFunc(p15Lines, func(l string) bool { return strings.Contains(l, "macbeth") }) {
		t.Errorf("p15 omitted branch falsely boxed: %q", p15Lines)
	}

	// Regression control (CA-15): heterogeneous folded filter/compute alongside an
	// unrelated homogeneous one must abstain rather than false-boxing the homogeneous one.
	ambigFilterSQL := "SELECT a.word FROM `" + shk + "` a JOIN `" + shk + "` b " +
		"ON a.corpus = b.corpus AND a.word_count < b.word_count " +
		"WHERE a.word_count < b.corpus_date"
	got = mapLines(t, ambigFilterSQL, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:word, $2:corpus, $3:word_count", "FROM " + shk, "(1 similar table omitted)"},
		{"FILTER", "less($20, $21)"},
		{"JOIN", "$20 := $3, $21 := $99, $22 := $1", "INNER HASH JOIN ALL  WITH ALL  ON $2 = $98"},
		{"WRITE", "$22", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Filter")

	ambigCoalesceSQL := "SELECT COALESCE(a.corpus, b.word), COALESCE(a.corpus, b.corpus) " +
		"FROM `" + shk + "` a FULL JOIN `" + shk + "` b ON a.corpus = b.corpus"
	got = mapLines(t, ambigCoalesceSQL, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:corpus, $2:word", "FROM " + shk, "(1 similar table omitted)"},
		{"COMPUTE", "$30 := coalesce($11, $99)"},
		{"JOIN", "$11 := $1, $12 := $2", "FULL OUTER HASH JOIN ALL  WITH ALL  ON $1 = $98"},
		{"WRITE", "$30", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Function")
}

func TestCrossBranchAndUsingSelfJoinPrecisionControls(t *testing.T) {
	t.Parallel()

	// Regression control (CA-16): comma self-join (a, c) alongside JOIN b USING (corpus)
	// must not false-box JOIN b USING (corpus) when stage joins a and c.
	usingSQL := "SELECT a.corpus, c.word FROM `" + shk + "` a, `" + shk + "` c " +
		"JOIN `" + shk + "` b USING (corpus) " +
		"WHERE a.corpus = c.corpus AND a.word_count > 100"
	got := mapLines(t, usingSQL, stagesPlan([]string{"S00: Join+"}, []steps{{
		{"READ", "$1:corpus, $2:word_count", "FROM " + shk, "WHERE greater($2, 100)"},
		{"READ", "$10:word, $11:corpus", "FROM " + shk + "__1_"},
		{"JOIN", "$20 := $1, $21 := $10", "INNER HASH JOIN ALL  WITH ALL  ON $1 = $11"},
		{"WRITE", "$20, $21", "TO __stage00_output"},
	}}))
	noBoxIn(t, got, "S00", "Join")

	// Regression control (CA-17a): stage assigned to UNION ALL branch 1 (with `= TRUE`)
	// must not cross-block false-box branch 2's bare boolean UNNEST filter.
	const ga = "bigquery-public-data.google_analytics_sample.ga_sessions_20170801"
	unnestUnion := "SELECT t.visitId, h.isEntrance FROM `" + ga + "` t CROSS JOIN UNNEST(t.hits) h WHERE h.isExit = TRUE " +
		"UNION ALL " +
		"SELECT t2.visitId, h2.isExit FROM `" + ga + "` t2 CROSS JOIN UNNEST(t2.hits) h2 WHERE h2.isEntrance"
	branch2Off := strings.Index(unnestUnion, "UNION ALL")
	got = mapLines(t, unnestUnion, stagesPlan([]string{"S00: Branch1"}, []steps{{
		{"READ", "$1:visitId, $2:hits.isEntrance, $3:hits.isExit", "FROM " + ga},
		{"FILTER", "$10"},
		{"WRITE", "$1, $11", "TO __stage00_output"},
	}}))
	for _, ln := range got {
		if strings.Contains(ln, "h2.") {
			t.Errorf("S00 false-boxed branch 2 (after @%d): %s", branch2Off, ln)
		}
	}

	// Regression control (CA-17b): stage assigned to UNION ALL branch 1 with aliased
	// analytic call (`AS rk ... QUALIFY rk = 1`) must box branch 1's QUALIFY, never branch 2's.
	qualUnion := "SELECT a, x, ROW_NUMBER() OVER (PARTITION BY a ORDER BY b DESC) AS rk FROM `" + shk + "` QUALIFY rk = 1 " +
		"UNION ALL " +
		"SELECT a, y, 0 AS rk FROM `" + shk + "` QUALIFY ROW_NUMBER() OVER (PARTITION BY a ORDER BY b DESC) = 1"
	got = mapLines(t, qualUnion, stagesPlan([]string{"S00: Branch1"}, []steps{{
		{"READ", "$1:a, $2:b, $3:x", "FROM " + shk},
		{"FILTER", "equal($10, 1)"},
		{"ANALYTIC_FUNCTION", "$10 := ROW_NUMBER() OVER (PARTITION BY $21 ORDER BY $22 DESC)"},
		{"WRITE", "$1, $3, $10", "TO __stage00_output"},
	}}))
	for _, ln := range got {
		if strings.Contains(ln, "Filter") && strings.Contains(ln, "ROW_NUMBER()") {
			t.Errorf("S00 false-boxed branch 2's inline QUALIFY: %s", ln)
		}
	}
	if !slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, `S00 Filter "rk = 1"`) }) {
		t.Errorf("expected S00 to box branch 1's aliased QUALIFY rk = 1, got %q", got)
	}
}
