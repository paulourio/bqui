package results

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTreeNestedValues(t *testing.T) {
	row := order(1001, "Ana", nil, item("A-1", 2, "x", "y"), item("B-7", 1))
	tree := Tree(ordersFields(), row)

	if len(tree) != 3 || tree[0].Display != "1001" || tree[0].Type != TypeInt64 {
		t.Fatalf("top = %+v", tree)
	}

	cust := tree[1]
	if cust.Display != "2 fields" || cust.Children[1].Display != "null" || !cust.Children[1].Null || cust.Children[1].Path != "customer.tier" {
		t.Errorf("customer = %+v", cust)
	}

	items := tree[2]
	if items.Type != "ARRAY<STRUCT>" || items.Display != "2 items" || len(items.Children) != 2 {
		t.Fatalf("items = %+v", items)
	}

	tags := items.Children[0].Children[2]
	if tags.Path != "items[0].tags" || tags.Display != "2 items" || tags.Children[1].Display != "y" || tags.Children[1].Path != "items[0].tags[1]" {
		t.Errorf("tags = %+v", tags)
	}
}

func TestTreeTruncatesHugeValues(t *testing.T) {
	fields := []Field{{Name: "s", Type: TypeString}}
	tree := Tree(fields, []any{strings.Repeat("x", MaxInspectorRunes+10)})

	if !strings.Contains(tree[0].Display, "truncated") {
		t.Error("huge value not truncated")
	}

	// The whole value stays reachable for copying.
	if v := tree[0].Value(); len(v) != MaxInspectorRunes+10 {
		t.Errorf("Value() is %d bytes", len(v))
	}

	// Control: a value at the cap is shown whole and keeps no copy.
	tree = Tree(fields, []any{strings.Repeat("x", MaxInspectorRunes)})
	if n := tree[0]; n.Full != "" || len(n.Value()) != MaxInspectorRunes {
		t.Errorf("at the cap: Full %d bytes, Value %d bytes", len(n.Full), len(n.Value()))
	}
}

func TestValuesText(t *testing.T) {
	fields := []Field{
		{Name: "id", Type: TypeInt64},
		{Name: "user", Type: TypeStruct, Fields: []Field{{Name: "name", Type: TypeString}, {Name: "tier", Type: TypeString}}},
		{Name: "tags", Type: TypeString, Repeated: true},
		{Name: "none", Type: TypeString, Repeated: true},
	}
	tree := Tree(fields, []any{int64(7), []any{"Ana", nil}, []any{"a", "b"}, []any{}})

	want := "id\t7\nuser.name\tAna\nuser.tier\tnull\ntags[0]\ta\ntags[1]\tb\nnone\t0 items\n"
	if got, cut := ValuesText(tree, 1<<20); got != want || cut {
		t.Errorf("got %q (cut %v), want %q", got, cut, want)
	}

	// At the limit: whole. One byte under: the last line is left out.
	if got, cut := ValuesText(tree, len(want)); got != want || cut {
		t.Errorf("at the limit: %q, cut %v", got, cut)
	}

	if got, cut := ValuesText(tree, len(want)-1); got != strings.TrimSuffix(want, "none\t0 items\n") || !cut {
		t.Errorf("under the limit: %q, cut %v", got, cut)
	}

	// A cut value is written whole.
	big := strings.Repeat("x", MaxInspectorRunes+10)
	if got, _ := ValuesText(Tree([]Field{{Name: "s", Type: TypeString}}, []any{big}), 1<<20); got != "s\t"+big+"\n" {
		t.Errorf("cut value: %d bytes", len(got))
	}

	// ValuesSize counts what an uncut ValuesText writes.
	bigTree := Tree([]Field{{Name: "s", Type: TypeString}}, []any{big})
	for _, tr := range [][]ValueNode{tree, bigTree, nil} {
		if got, want := ValuesSize(tr), len(must(ValuesText(tr, 1<<30))); got != want {
			t.Errorf("ValuesSize = %d, want %d", got, want)
		}
	}
}

func must(s string, _ bool) string { return s }

func TestColumnPathFollowsSubLines(t *testing.T) {
	fields := ordersFields()
	cols := Leaves(fields)
	// Layout: line 0 A-1/x, line 1 -/y, line 2 B-7, line 3 C-3/z.
	row := order(1, "n", "t", item("A-1", 2, "x", "y"), item("B-7", 1), item("C-3", 5, "z"))

	cases := []struct {
		col  int
		sub  int
		want string
	}{
		{0, 0, "order_id"},
		{2, 0, "customer.tier"},
		{3, 0, "items[0].sku"},
		{5, 1, "items[0].tags[1]"},
		{3, 2, "items[1].sku"},
		{5, 3, "items[2].tags[0]"},
	}

	for _, c := range cases {
		if got := ColumnPath(fields, row, cols[c.col], c.sub); got != c.want {
			t.Errorf("ColumnPath(%s, line %d) = %q, want %q", cols[c.col].Name, c.sub, got, c.want)
		}
	}
}

func TestColumnPathBlankContinuationAndNestedRepeated(t *testing.T) {
	fields := []Field{
		{Name: "long", Type: TypeInt64, Repeated: true},
		{
			Name:     "short",
			Type:     TypeStruct,
			Repeated: true,
			Fields: []Field{
				{Name: "tags", Type: TypeString, Repeated: true},
				{Name: "b", Type: TypeString},
				{Name: "c", Type: TypeString},
			},
		},
		{
			Name: "s",
			Type: TypeStruct,
			Fields: []Field{
				{Name: "tags", Type: TypeString, Repeated: true},
			},
		},
	}

	row := []any{
		[]any{int64(1), int64(2), int64(3)},
		[]any{
			[]any{[]any{"t0"}, "b0", "c0"},
			[]any{[]any{"t1"}, "b1", "c1"},
		},
		[]any{[]any{"only"}},
	}

	cols := Leaves(fields)

	// short.tags on line 2 (Blank continuation past short's 2 elements) must not synthesize [2].
	if got := ColumnPath(fields, row, cols[1], 2); got != "short.tags" {
		t.Errorf("ColumnPath(short.tags, line 2) = %q, want %q", got, "short.tags")
	}

	// Non-repeated struct containing a shorter repeated child on Blank line 2.
	if got := ColumnPath(fields, row, cols[4], 2); got != "s.tags" {
		t.Errorf("ColumnPath(s.tags, line 2) = %q, want %q", got, "s.tags")
	}

	// Empty REPEATED RECORD -> "short.tags" on line 0.
	emptyRow := []any{[]any{int64(1)}, []any{}, []any{[]any{}}}
	if got := ColumnPath(fields, emptyRow, cols[1], 0); got != "short.tags" {
		t.Errorf("ColumnPath(empty short.tags, line 0) = %q, want %q", got, "short.tags")
	}

	// NULL struct element inside REPEATED RECORD -> "short[0].tags" on line 0.
	nullElemRow := []any{[]any{int64(1)}, []any{nil}, []any{[]any{}}}
	if got := ColumnPath(fields, nullElemRow, cols[1], 0); got != "short[0].tags" {
		t.Errorf("ColumnPath(null elem short.tags, line 0) = %q, want %q", got, "short[0].tags")
	}

	// Negative sub line must safely fall back without indexing.
	if got := ColumnPath(fields, row, cols[1], -1); got != "short.tags" {
		t.Errorf("ColumnPath(short.tags, line -1) = %q, want %q", got, "short.tags")
	}
}

// truncateRunes keeps what the []rune conversion kept: the first limit
// runes, multibyte and invalid bytes included.
func TestTruncateRunesMatchesRuneSlice(t *testing.T) {
	old := func(s string, limit int) string {
		if utf8.RuneCountInString(s) > limit {
			return string([]rune(s)[:limit]) + "… (truncated; copy the value for all of it)"
		}

		return s
	}

	for _, s := range []string{"", "abc", "héllo wörld", strings.Repeat("ç", 40), strings.Repeat("日本", 30), "ab\xffcd" + strings.Repeat("é", 20)} {
		for _, limit := range []int{1, 5, 10, 25, 100} {
			got, want := truncateRunes(s, limit), old(s, limit)
			if !utf8.ValidString(s) {
				// []rune maps invalid bytes to U+FFFD; the slice keeps them.
				if utf8.RuneCountInString(got) != utf8.RuneCountInString(want) {
					t.Errorf("%q/%d: %q vs %q", s, limit, got, want)
				}

				continue
			}

			if got != want {
				t.Errorf("truncateRunes(%q, %d) = %q, want %q", s, limit, got, want)
			}
		}
	}
}

func TestHeavyTree(t *testing.T) {
	arr := func(n int) []any {
		items := make([]any, n)
		for i := range items {
			items[i] = "x"
		}

		return items
	}

	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}

	if HeavyTree(fields, []any{int64(1), arr(10)}, 100) {
		t.Error("12 nodes reported heavy at limit 100")
	}

	if !HeavyTree(fields, []any{int64(1), arr(1000)}, 100) {
		t.Error("1002 nodes not heavy at limit 100")
	}

	long := []Field{{Name: "s", Type: TypeString}}
	if !HeavyTree(long, []any{strings.Repeat("x", MaxInspectorRunes+1)}, 100) {
		t.Error("a value to truncate is not heavy")
	}

	if HeavyTree(ordersFields(), order(1, "ann", "gold", item("a", 1, "x")), 1000) {
		t.Error("a small order is heavy")
	}
}

func TestTreeMaxNodesBound(t *testing.T) {
	old := maxTreeNodes
	maxTreeNodes = 50

	t.Cleanup(func() { maxTreeNodes = old })

	count := func(ns []ValueNode) int {
		var walk func([]ValueNode) int

		walk = func(list []ValueNode) int {
			n := 0
			for i := range list {
				n++
				n += walk(list[i].Children)
			}

			return n
		}

		return walk(ns)
	}

	fields := []Field{{Name: "tags", Type: TypeString, Repeated: true}}

	// Control: exactly maxTreeNodes (1 array node + 49 elements = 50 nodes).
	atItems := make([]any, 49)
	for i := range atItems {
		atItems[i] = "x"
	}

	atTree := Tree(fields, []any{atItems})
	if n := count(atTree); n != 50 {
		t.Fatalf("at cap: got %d nodes, want 50", n)
	}

	if last := atTree[0].Children[len(atTree[0].Children)-1]; last.Name == "…" {
		t.Fatalf("at cap unexpectedly truncated: %+v", last)
	}

	// Over cap: 500 elements stops at 50 nodes + 1 explicit truncation leaf.
	overItems := make([]any, 500)
	for i := range overItems {
		overItems[i] = "x"
	}

	overTree := Tree(fields, []any{overItems})
	if n := count(overTree); n != 51 {
		t.Fatalf("over cap: got %d nodes, want 51 (50 + truncation leaf)", n)
	}

	last := overTree[0].Children[len(overTree[0].Children)-1]
	if last.Name != "…" || !strings.Contains(last.Display, "truncated") {
		t.Fatalf("missing truncation leaf: %+v", last)
	}
}

func TestFormatCellBoundedStreaming(t *testing.T) {
	// Control: exact MaxCellRunes string is not truncated.
	atStr := strings.Repeat("é", MaxCellRunes)
	if got := FormatCell(TypeString, atStr); got != atStr {
		t.Fatalf("at MaxCellRunes: len=%d, want exact match", len(got))
	}

	// One rune over: truncated with ellipsis.
	if got := FormatCell(TypeString, atStr+"z"); got != atStr+"…" {
		t.Fatalf("over MaxCellRunes: got len=%d", len(got))
	}

	// CRLF counts as one output rune ⏎, matching NewReplacer behavior.
	crlf := strings.Repeat("a", MaxCellRunes-1) + "\r\n"
	if got := FormatCell(TypeString, crlf); got != strings.Repeat("a", MaxCellRunes-1)+"⏎" {
		t.Fatalf("exact CRLF at boundary = %q", got)
	}

	if got := FormatCell(TypeString, crlf+"x"); got != strings.Repeat("a", MaxCellRunes-1)+"⏎…" {
		t.Fatalf("CRLF + extra rune = %q", got)
	}

	// BYTES at exact 375 raw bytes (500 base64 chars) vs 376 raw bytes (504 chars -> cut to 500 + …).
	atBytes := bytesRepeat('A', 375)
	gotAt := FormatCell(TypeBytes, atBytes)
	if len(gotAt) != MaxCellRunes || strings.HasSuffix(gotAt, "…") {
		t.Fatalf("375 raw bytes: len=%d suffix=%q", len(gotAt), gotAt[len(gotAt)-3:])
	}

	overBytes := bytesRepeat('A', 376)
	gotOver := FormatCell(TypeBytes, overBytes)
	if gotOver != gotAt+"…" {
		t.Fatalf("376 raw bytes: got %q, want %q", gotOver, gotAt+"…")
	}

	// Large BYTES (4 MiB) does not base64-encode the whole slice.
	hugeBytes := make([]byte, 4<<20)
	if got := FormatCell(TypeBytes, hugeBytes); utf8.RuneCountInString(got) != MaxCellRunes+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("huge BYTES: runes=%d", utf8.RuneCountInString(got))
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}

	return out
}
