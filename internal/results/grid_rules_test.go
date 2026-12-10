package results

import "testing"

// TestLineRulesFollowNestedTables uses the BigQuery console's example: a
// scalar beside an array of structs holding an array. The scalar is ruled
// under its value only; the array's columns under every line they cover
// but the record's last, which has the record separator. Single-line
// records rule nothing.
func TestLineRulesFollowNestedTables(t *testing.T) {
	fields := []Field{
		{Name: "col1", Type: TypeString},
		{Name: "col2", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "foo", Type: TypeString},
			{Name: "bar", Type: TypeString},
			{Name: "fuzz", Type: TypeInt64, Repeated: true},
		}},
		{Name: "tags", Type: TypeString, Repeated: true},
	}
	m := &MemoryStore{}
	g := NewGrid(fields, m)

	AppendRows(g, m, [][]any{
		{"a", []any{
			[]any{"a", "b", []any{}},
			[]any{"c", "d", []any{int64(0), int64(1)}},
			[]any{"e", "f", []any{int64(2), int64(3)}},
		}, []any{"x", "y"}},
		{"g", []any{}, nil},
	})
	g.Finish(nil)

	want := []string{ // col1 foo bar fuzz tags, per line
		"xxxxx",
		"-xxxx",
		"-xxx-",
		"-xxx-",
		"-----", // the record's last line
		"-----", // a one-line record
	}

	var rules []bool

	for line, w := range want {
		var err error

		rules, err = g.LineRules(int64(line), rules)
		if err != nil {
			t.Fatal(err)
		}

		got := make([]byte, len(rules))
		for i, r := range rules {
			got[i] = '-'
			if r {
				got[i] = 'x'
			}
		}

		if string(got) != w {
			t.Errorf("line %d rules %s, want %s", line, got, w)
		}
	}

	for _, c := range []struct {
		line int64
		col  int
		kind CellKind
	}{
		{0, 3, Empty}, // fuzz: []
		{5, 1, Empty}, // col2: [] shows "0 rows" in its first column
		{5, 2, Blank},
		{5, 4, Empty}, // tags: NULL
	} {
		if got, _, err := g.Cell(c.line, c.col); err != nil || got.Kind != c.kind {
			t.Errorf("Cell(%d, %d) = %+v, %v; want kind %v", c.line, c.col, got, err, c.kind)
		}
	}
}
