package sqlorder

import (
	"strings"
	"testing"
)

func TestAnalyze(t *testing.T) {
	k := func(desc bool, path ...string) Key { return Key{Path: path, Desc: desc} }

	cases := []struct {
		sql  string
		want Order
	}{
		{"SELECT id, total FROM t ORDER BY total DESC, id", Order{Sure: true, Keys: []Key{k(true, "total"), k(false, "id")}}},
		{"SELECT a, b FROM t ORDER BY 2", Order{Sure: true, Keys: []Key{{Ordinal: 2}}}},
		{"SELECT a FROM t ORDER BY a + 1, a", Order{Sure: true}}, // keys stop at an expression
		{"SELECT a FROM t ORDER BY a, b + 1, c", Order{Sure: true, Keys: []Key{k(false, "a")}}},
		{"SELECT s FROM t ORDER BY s.f DESC", Order{Sure: true, Keys: []Key{k(true, "s", "f")}}},
		{"SELECT o.id, o.total FROM orders AS o ORDER BY o.total DESC, o.id", Order{Sure: true, Keys: []Key{k(true, "total"), k(false, "id")}}},
		{"SELECT o.id FROM orders AS o JOIN c ON TRUE ORDER BY c.id", Order{Sure: true}},
		{"SELECT o.id, c.total FROM orders AS o JOIN c ON TRUE ORDER BY c.total", Order{Sure: true, Keys: []Key{k(false, "total")}}},
		{"SELECT o1.id, o2.id FROM t1 AS o1 JOIN t2 AS o2 ON TRUE ORDER BY o2.id", Order{Sure: true}},
		{"SELECT o1.s, o2.name FROM t1 AS o1 JOIN t2 AS o2 ON TRUE ORDER BY o1.s.f", Order{Sure: true, Keys: []Key{k(false, "s", "f")}}},
		{"SELECT o1.s, o2.name FROM t1 AS o1 JOIN t2 AS o2 ON TRUE ORDER BY o2.s.f", Order{Sure: true}},
		{"SELECT s FROM t AS s ORDER BY s.f", Order{Sure: true, Keys: []Key{k(false, "s", "f")}}}, // s is also an output column: a struct
		{"FROM t |> ORDER BY id DESC |> LIMIT 5", Order{Sure: true, Keys: []Key{k(true, "id")}}},
		{"FROM t |> ORDER BY id |> WHERE x", Order{Sure: true}}, // a later step drops the order
		{"SELECT a FROM t ORDER BY a |> LIMIT 3", Order{Sure: true, Keys: []Key{k(false, "a")}}},
		{"FROM t |> AGGREGATE SUM(v) AS s DESC GROUP AND ORDER BY k", Order{Sure: true, Keys: []Key{k(false, "k"), k(true, "s")}}},
		{"SELECT `my col` FROM t ORDER BY `my col`", Order{Sure: true, Keys: []Key{k(false, "my col")}}},
		{"SELECT k FROM t ORDER BY k NULLS LAST", Order{Sure: true}},                                 // not the grid's ▲
		{"SELECT k FROM t ORDER BY k DESC NULLS LAST", Order{Sure: true, Keys: []Key{k(true, "k")}}}, // the default, written out
		{"SELECT k FROM t ORDER BY k ASC NULLS FIRST", Order{Sure: true, Keys: []Key{k(false, "k")}}},
		{"SELECT k FROM t ORDER BY k COLLATE 'und:ci'", Order{Sure: true}},
		{"SELECT a, k FROM t ORDER BY a, k NULLS LAST, b", Order{Sure: true, Keys: []Key{k(false, "a")}}},
		{"FROM t |> AGGREGATE SUM(v) AS s GROUP BY k ASC NULLS LAST", Order{Sure: true}},
		{"SELECT 1", Order{Sure: true}},               // control: no ORDER BY
		{"IF TRUE THEN SELECT 1; END IF", Order{}},    // control flow: not sure
		{"SELECT {{ x }} FROM t ORDER BY a", Order{}}, // templated
	}

	for _, c := range cases {
		got := Analyze(c.sql)
		if got.Sure != c.want.Sure || len(got.Keys) != len(c.want.Keys) {
			t.Errorf("%q: %+v, want %+v", c.sql, got, c.want)

			continue
		}

		for i := range got.Keys {
			if !samePath(got.Keys[i].Path, c.want.Keys[i].Path) || got.Keys[i].Ordinal != c.want.Keys[i].Ordinal ||
				got.Keys[i].Desc != c.want.Keys[i].Desc {
				t.Errorf("%q key %d: %+v, want %+v", c.sql, i, got.Keys[i], c.want.Keys[i])
			}
		}
	}
}

// TestAnalyzeStarExceptAndNestedAlias: a column * EXCEPT drops is no output column, so ORDER BY on it
// has no key; o1.s.a AS s is the output column s.
func TestAnalyzeStarExceptAndNestedAlias(t *testing.T) {
	// o1.* EXCEPT (id) drops id: ORDER BY o1.id is no output column.
	sqlExcept := "SELECT o1.* EXCEPT (id), o2.name FROM orders AS o1 JOIN users AS o2 ON o1.uid = o2.id ORDER BY o1.id" //nolint:unqueryvet // tests SELECT * EXCEPT
	ordExcept := Analyze(sqlExcept)
	if len(ordExcept.Keys) > 0 && len(ordExcept.Keys[0].Path) == 1 && strings.EqualFold(ordExcept.Keys[0].Path[0], "id") {
		t.Errorf("Analyze(%q) falsely mapped ORDER BY o1.id to excluded column id: %+v", sqlExcept, ordExcept.Keys)
	}
	if inf := InferOrderBy(sqlExcept, []string{"name"}); inf != "" {
		t.Errorf("InferOrderBy(%q) = %q, want \"\"", sqlExcept, inf)
	}

	// So does * EXCEPT (id) over one table.
	sqlSingleExcept := "SELECT * EXCEPT (id) FROM orders AS o1 ORDER BY o1.id" //nolint:unqueryvet // tests SELECT * EXCEPT
	if ord := Analyze(sqlSingleExcept); len(ord.Keys) > 0 {
		t.Errorf("Analyze(%q) = %+v, want no keys for excluded column", sqlSingleExcept, ord.Keys)
	}

	// o1.s.a AS s is the output column s, not a.
	sqlNested := "SELECT o1.s.a AS s FROM orders AS o1 ORDER BY o1.s.a"
	ordNested := Analyze(sqlNested)
	if len(ordNested.Keys) != 1 || len(ordNested.Keys[0].Path) != 1 || ordNested.Keys[0].Path[0] != "s" {
		t.Errorf("Analyze(%q) = %+v, want [Key{Path:[s]}]", sqlNested, ordNested.Keys)
	}
}
