package sqlorder_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/sqlorder"
)

func TestBug_S1_1_UnqualifyConflatesJoinedTables(t *testing.T) {
	sql := "SELECT o1.id, o2.name FROM orders AS o1 LEFT JOIN users AS o2 ON o1.parent_id = o2.id ORDER BY o2.id"

	// 1. Analyze must not falsely attribute ORDER BY o2.id to projected column o1.id.
	ord := sqlorder.Analyze(sql)
	if len(ord.Keys) > 0 && len(ord.Keys[0].Path) == 1 && strings.EqualFold(ord.Keys[0].Path[0], "id") {
		t.Errorf("Analyze(%q) falsely attributed ORDER BY o2.id to projected column o1.id: got Keys=%+v", sql, ord.Keys)
	}

	// 2. InferOrderBy must not infer o1.id ("id") for unprojected ORDER BY o2.id.
	if inferred := sqlorder.InferOrderBy(sql, []string{"id", "name"}); inferred != "" {
		t.Errorf("InferOrderBy(%q) = %q, want \"\"", sql, inferred)
	}

	// 3. PlanExtend must not think ORDER BY o2.id matches OrderBy=[id] (o1.id) and delete ORDER BY o2.id.
	items, err := sqlorder.ParseOrderBy("id", []string{"id", "name"})
	if err != nil {
		t.Fatalf("ParseOrderBy(\"id\") unexpected err: %v", err)
	}
	spec := sqlorder.ExtendSpec{
		Kind:    sqlorder.ExtendRollingMean,
		ColPath: []string{"id"},
		Alias:   "avg_id",
		OrderBy: items,
	}
	edits, err := sqlorder.PlanExtend(sql, spec)
	if err != nil {
		t.Fatalf("PlanExtend unexpected err: %v", err)
	}
	rewritten := sqlorder.Apply(sql, edits)
	if !strings.Contains(rewritten, "ORDER BY o2.id") {
		t.Fatalf("PlanExtend deleted ORDER BY o2.id and silently replaced window/output order with o1.id:\n%s", rewritten)
	}
}

func TestBug_S1_2_PipeAggregateReorderEmitsOutOfScopeQualifier(t *testing.T) {
	// After |> AGGREGATE, range variable "o" and input struct "s" are out of scope;
	// the output columns of |> AGGREGATE are only ("status", "cnt") and ("field", "cnt").
	sqlRange := "FROM orders AS o |> AGGREGATE COUNT(*) AS cnt GROUP BY o.status ASC"
	edits1, err := sqlorder.Plan(sqlRange, []string{"status"}, true)
	if err != nil {
		t.Fatalf("Plan(%q) unexpected err: %v", sqlRange, err)
	}
	got1 := sqlorder.Apply(sqlRange, edits1)
	want1 := "FROM orders AS o |> AGGREGATE COUNT(*) AS cnt GROUP BY o.status |> ORDER BY status DESC"
	if got1 != want1 {
		t.Errorf("Plan leaked out-of-scope range variable o.status and failed to deduplicate status:\n  got:  %s\n  want: %s", got1, want1)
	}

	sqlStruct := "FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY s.field ASC"
	edits2, err := sqlorder.Plan(sqlStruct, []string{"cnt"}, true)
	if err != nil {
		t.Fatalf("Plan(%q) unexpected err: %v", sqlStruct, err)
	}
	got2 := sqlorder.Apply(sqlStruct, edits2)
	if strings.Contains(got2, "|> ORDER BY cnt DESC, s.field") {
		t.Fatalf("Plan emitted unprojected struct path s.field after |> AGGREGATE (only 'field' is in scope):\n  got:  %s\n  want: FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY s.field |> ORDER BY cnt DESC, field ASC", got2)
	}
}

func TestBug_S1_12_PipeAggregateInferOrderByInvalidSQLAndSetOpUnnamed(t *testing.T) {
	// Part A: suffixed() never sets k.start/k.end, so InferOrderBy slices sql[0:0] ("") for expression keys.
	sqlAgg := "FROM orders |> AGGREGATE COUNT(*) AS cnt GROUP BY EXTRACT(YEAR FROM ts) ASC, status ASC"
	inferred := sqlorder.InferOrderBy(sqlAgg, []string{"cnt", "status"})
	if strings.HasPrefix(strings.TrimSpace(inferred), ",") {
		t.Errorf("InferOrderBy(%q) returned syntactically invalid ORDER BY %q", sqlAgg, inferred)
	}

	// Part B: namingList() does not unwrap ASTSetOperation via firstSelect(), allowing ORDER BY f0_.
	sqlUnion := "SELECT a + 1, b FROM t1 UNION ALL SELECT c, d FROM t2"
	edits, err := sqlorder.Plan(sqlUnion, []string{"f0_"}, false)
	if err == nil {
		t.Fatalf("Plan(%q, [\"f0_\"]) should refuse unnamed expression column, but produced invalid SQL:\n  %s",
			sqlUnion, sqlorder.Apply(sqlUnion, edits))
	}
}

func TestBug_S1_13_KeyExprTextUTF8ByteOffsetCorruption(t *testing.T) {
	// 'ı' (U+0131) is 2 bytes in UTF-8, while strings.ToUpper("ı") is "I" (1 byte).
	// Placing 'ı' right before COLLATE causes strings.Index(strings.ToUpper(s), "COLLATE")
	// to return a shifted byte offset that slices inside multi-byte UTF-8 runes in s.
	sql := "SELECT a, b FROM t ORDER BY CONCAT(a, 'ııııı') COLLATE 'und:ci'"
	items, err := sqlorder.ParseOrderBy("CONCAT(a, 'ııııı') COLLATE 'und:ci'", []string{"a", "b"})
	if err != nil {
		t.Fatalf("ParseOrderBy unexpected err: %v", err)
	}
	spec := sqlorder.ExtendSpec{
		Kind:    sqlorder.ExtendRollingMean,
		ColPath: []string{"a"},
		Alias:   "avg_a",
		OrderBy: items,
	}
	edits, err := sqlorder.PlanExtend(sql, spec)
	if err != nil {
		t.Fatalf("PlanExtend unexpected err: %v", err)
	}
	got := sqlorder.Apply(sql, edits)
	if !utf8.ValidString(got) {
		t.Fatalf("PlanExtend produced invalid UTF-8:\n  got: %q", got)
	}
	if strings.Count(got, "ORDER BY CONCAT(a, 'ııııı') COLLATE 'und:ci'") > 2 {
		t.Fatalf("keyExprText UTF-8 byte-offset shift prevented PlanExtend from dropping redundant trailing ORDER BY:\n  got: %s", got)
	}
}

func TestBug_S1_1_DotStarExceptAndNestedAlias(t *testing.T) {
	// 1. SELECT o1.* EXCEPT (id) excludes id, so ORDER BY o1.id must not map to "id".
	sqlExcept := "SELECT o1.* EXCEPT (id), o2.name FROM orders AS o1 JOIN users AS o2 ON o1.uid = o2.id ORDER BY o1.id" //nolint:unqueryvet // tests SELECT * EXCEPT
	ordExcept := sqlorder.Analyze(sqlExcept)
	if len(ordExcept.Keys) > 0 && len(ordExcept.Keys[0].Path) == 1 && strings.EqualFold(ordExcept.Keys[0].Path[0], "id") {
		t.Errorf("Analyze(%q) falsely mapped ORDER BY o1.id to excluded column id: %+v", sqlExcept, ordExcept.Keys)
	}
	if inf := sqlorder.InferOrderBy(sqlExcept, []string{"name"}); inf != "" {
		t.Errorf("InferOrderBy(%q) = %q, want \"\"", sqlExcept, inf)
	}

	// Single-table * EXCEPT (id) must also exclude id.
	sqlSingleExcept := "SELECT * EXCEPT (id) FROM orders AS o1 ORDER BY o1.id" //nolint:unqueryvet // tests SELECT * EXCEPT
	if ord := sqlorder.Analyze(sqlSingleExcept); len(ord.Keys) > 0 {
		t.Errorf("Analyze(%q) = %+v, want no keys for excluded column", sqlSingleExcept, ord.Keys)
	}

	// 2. SELECT o1.s.a AS s projects output column "s", not "a".
	sqlNested := "SELECT o1.s.a AS s FROM orders AS o1 ORDER BY o1.s.a"
	ordNested := sqlorder.Analyze(sqlNested)
	if len(ordNested.Keys) != 1 || len(ordNested.Keys[0].Path) != 1 || ordNested.Keys[0].Path[0] != "s" {
		t.Errorf("Analyze(%q) = %+v, want [Key{Path:[s]}]", sqlNested, ordNested.Keys)
	}
}
