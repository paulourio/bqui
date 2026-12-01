package results

import "testing"

func TestNextSort(t *testing.T) {
	cases := []struct {
		name string
		cur  SortKey
		col  int
		want SortKey
	}{
		{"first click sorts ascending", ServerOrder, 2, SortBy(2, false)},
		{"column 0 sorts too", ServerOrder, 0, SortBy(0, false)},
		{"second click sorts descending", SortBy(2, false), 2, SortBy(2, true)},
		{"third click restores the server order", SortBy(2, true), 2, ServerOrder},
		{"another column starts ascending", SortBy(2, true), 0, SortBy(0, false)},
		{"another column after ascending", SortBy(2, false), 3, SortBy(3, false)},
	}

	for _, c := range cases {
		if got := NextSort(c.cur, c.col); got != c.want {
			t.Errorf("%s: NextSort(%+v, %d) = %+v, want %+v", c.name, c.cur, c.col, got, c.want)
		}
	}

	if (SortKey{}) != ServerOrder || ServerOrder.On {
		t.Error("the zero SortKey must be the server's order")
	}
}
