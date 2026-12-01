package app

import (
	"strconv"
	"sync"
	"testing"
	"time"
)

// fakeClock is a settable clock for this package's tests.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestCache(ttl time.Duration, maxEntries int) (*MetadataCache, *fakeClock) {
	clk := &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	c := NewMetadataCache(ttl, maxEntries)
	c.now = clk.now

	return c, clk
}

func TestMetadataCacheCap(t *testing.T) {
	const maxEntries = 4

	c, clk := newTestCache(time.Hour, maxEntries)

	for i := range maxEntries {
		c.Put("k"+strconv.Itoa(i), i)
		clk.t = clk.t.Add(time.Second)
	}

	// Control: at the cap, every entry is still there.
	for i := range maxEntries {
		if v, ok := c.Get("k" + strconv.Itoa(i)); !ok || v != i {
			t.Fatalf("at the cap: Get(k%d) = %v, %v; want %d, true", i, v, ok, i)
		}
	}

	c.Put("new", maxEntries)

	if n := c.Len(); n != maxEntries {
		t.Fatalf("Len after Max+1 puts = %d, want %d", n, maxEntries)
	}

	if _, ok := c.Get("k0"); ok {
		t.Error("the oldest entry k0 is still cached past the cap")
	}

	if v, ok := c.Get("new"); !ok || v != maxEntries {
		t.Errorf("Get(new) = %v, %v; want %d, true", v, ok, maxEntries)
	}

	// Storing a key again replaces it without evicting another one.
	c.Put("new", -1)

	if n := c.Len(); n != maxEntries {
		t.Errorf("Len after a refresh = %d, want %d", n, maxEntries)
	}

	if _, ok := c.Get("k1"); !ok {
		t.Error("a refresh of a cached key evicted k1")
	}
}

func TestMetadataCacheTTL(t *testing.T) {
	const ttl = time.Minute

	c, clk := newTestCache(ttl, 8)
	c.Put("a", 1)
	start := clk.t

	clk.t = start.Add(ttl - time.Nanosecond)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("an entry younger than the TTL missed")
	}

	clk.t = start.Add(ttl + time.Nanosecond)
	if _, ok := c.Get("a"); ok {
		t.Fatal("an entry older than the TTL hit")
	}

	if n := c.Len(); n != 1 {
		t.Fatalf("Len before a Put = %d, want 1 (Get does not evict)", n)
	}

	c.Put("b", 2)

	if n := c.Len(); n != 1 {
		t.Errorf("Len after a Put past the TTL = %d, want 1 (expired entries dropped)", n)
	}
}

func TestMetadataCacheConcurrent(t *testing.T) {
	c := NewMetadataCache(time.Minute, 16)

	var wg sync.WaitGroup

	for g := range 8 {
		wg.Go(func() {
			for i := range 500 {
				k := strconv.Itoa((g*31 + i) % 40)
				c.Put(k, i)
				c.Get(k)
			}
		})
	}

	wg.Wait()

	if n := c.Len(); n > 16 {
		t.Errorf("Len = %d, want at most 16", n)
	}
}

func TestMetadataCacheDeleteClear(t *testing.T) {
	c, _ := newTestCache(time.Hour, 8)
	c.Put("a", 1)
	c.Put("b", 2)

	c.Delete("a")
	c.Delete("missing")

	if _, ok := c.Get("a"); ok {
		t.Error("Delete kept a")
	}

	if _, ok := c.Get("b"); !ok {
		t.Error("Delete(a) dropped b")
	}

	c.Clear()

	if n := c.Len(); n != 0 {
		t.Errorf("Len after Clear = %d", n)
	}
}
