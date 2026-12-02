package results

import "testing"

func TestNextSort(t *testing.T) {
	cases := []struct {
		name string
		cur  SortKey
		own  SortKey
		col  int
		want SortKey
	}{
		{"first click sorts ascending", ServerOrder, ServerOrder, 2, SortBy(2, false)},
		{"column 0 sorts too", ServerOrder, ServerOrder, 0, SortBy(0, false)},
		{"second click sorts descending", SortBy(2, false), ServerOrder, 2, SortBy(2, true)},
		{"third click restores the server order", SortBy(2, true), ServerOrder, 2, ServerOrder},
		{"another column starts ascending", SortBy(2, true), ServerOrder, 0, SortBy(0, false)},
		{"another column after ascending", SortBy(2, false), ServerOrder, 3, SortBy(3, false)},

		// The query orders by column 2 descending: the server's order shows ▼.
		{"own ▼: first click ▲", ServerOrder, SortBy(2, true), 2, SortBy(2, false)},
		{"own ▼: second click back to the server's ▼", SortBy(2, false), SortBy(2, true), 2, ServerOrder},
		{"own ▼: a ▼ sort turns ▲", SortBy(2, true), SortBy(2, true), 2, SortBy(2, false)},
		{"own ▼: from another column ▲", SortBy(0, true), SortBy(2, true), 2, SortBy(2, false)},
		{"own ▼: another column cycles as usual", ServerOrder, SortBy(2, true), 0, SortBy(0, false)},
		{"own ▼: another column's ▼ ends in the server's order", SortBy(0, true), SortBy(2, true), 0, ServerOrder},

		// The query orders by column 2 ascending: the server's order shows ▲.
		{"own ▲: first click ▼", ServerOrder, SortBy(2, false), 2, SortBy(2, true)},
		{"own ▲: second click back to the server's ▲", SortBy(2, true), SortBy(2, false), 2, ServerOrder},
		{"own ▲: an ▲ sort turns ▼", SortBy(2, false), SortBy(2, false), 2, SortBy(2, true)},
		{"own ▲: from another column the server's ▲", SortBy(0, false), SortBy(2, false), 2, ServerOrder},
	}

	for _, c := range cases {
		if got := NextSort(c.cur, c.own, c.col); got != c.want {
			t.Errorf("%s: NextSort(%+v, %+v, %d) = %+v, want %+v", c.name, c.cur, c.own, c.col, got, c.want)
		}
	}

	if (SortKey{}) != ServerOrder || ServerOrder.On {
		t.Error("the zero SortKey must be the server's order")
	}
}

// TestNextSortFlips: on the query's own column every click turns the
// shown arrow around, from either direction. Under ORDER BY … DESC the
// third click used to show ▼ again.
func TestNextSortFlips(t *testing.T) {
	for _, ownDesc := range []bool{false, true} {
		own := SortBy(1, ownDesc)
		cur, shown := ServerOrder, ownDesc

		for click := 1; click <= 6; click++ {
			cur = NextSort(cur, own, 1)

			next := ownDesc
			if cur.On {
				next = cur.Desc
			}

			if next == shown {
				t.Fatalf("own desc %v: click %d left the arrow at desc=%v", ownDesc, click, shown)
			}

			shown = next
		}
	}
}
