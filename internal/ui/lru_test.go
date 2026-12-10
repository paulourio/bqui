package ui

import (
	"slices"
	"testing"
)

func TestLRU(t *testing.T) {
	var evicted []int

	c := newLRU(2, func(v int) { evicted = append(evicted, v) })
	c.put("a", 1)
	c.put("b", 2)

	if v, ok := c.get("a"); !ok || v != 1 {
		t.Fatalf("get a = %d, %v", v, ok)
	}

	c.put("c", 3) // b is the least recently used now

	if _, ok := c.get("b"); ok || !slices.Equal(evicted, []int{2}) {
		t.Fatalf("b kept, evicted %v", evicted)
	}

	c.put("a", 10) // replacing evicts the old value
	c.drop("missing")
	c.drop("c")

	if !slices.Equal(evicted, []int{2, 1, 3}) || c.peek("a") != 10 || len(c.keys) != 1 {
		t.Fatalf("evicted %v, keys %v", evicted, c.keys)
	}

	c.put("x/1", 11)
	c.dropWhere(func(k string) bool { return k == "x/1" })

	if !slices.Equal(evicted, []int{2, 1, 3, 11}) || len(c.keys) != 1 {
		t.Fatalf("evicted %v, keys %v after dropWhere", evicted, c.keys)
	}

	c.clear()

	if !slices.Equal(evicted, []int{2, 1, 3, 11, 10}) || len(c.vals) != 0 {
		t.Fatalf("evicted %v after clear", evicted)
	}
}
