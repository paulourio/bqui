package results

import (
	"math/rand/v2"
	"testing"
)

func TestLineIndexMatchesPrefix(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))

	gens := map[string]func() int{
		"flat":  func() int { return 1 },
		"mixed": func() int { return 1 + rng.IntN(4) },
		"huge": func() int {
			if rng.IntN(4) == 0 {
				return MaxLinesPerRow
			}

			return 1 + rng.IntN(3)
		},
		"one-multi": func() int { return 1 }, // patched below: a single 2-line row
	}

	for name, gen := range gens {
		for _, n := range []int{0, 1, 63, 64, 65, 127, 128, 129, 1000} {
			counts := make([]int, n)
			for i := range counts {
				counts[i] = gen()
			}

			if name == "one-multi" && n > 0 {
				counts[n-1] = 2
			}

			checkLineIndex(t, name, counts)
		}
	}
}

func checkLineIndex(t *testing.T, name string, counts []int) {
	t.Helper()

	x := newLineIndex(counts)

	allOne := true
	for _, c := range counts {
		allOne = allOne && c == 1
	}

	if (x == nil) != allOne {
		t.Fatalf("%s/%d: nil index = %v, all rows one line = %v", name, len(counts), x == nil, allOne)
	}

	var line int64

	for row, c := range counts {
		if got := x.firstLine(row); got != line {
			t.Fatalf("%s/%d: firstLine(%d) = %d, want %d", name, len(counts), row, got, line)
		}

		for sub := range c {
			r, s, l := x.locate(line + int64(sub))
			if r != row || s != sub || l != c {
				t.Fatalf("%s/%d: locate(%d) = (%d,%d,%d), want (%d,%d,%d)",
					name, len(counts), line+int64(sub), r, s, l, row, sub, c)
			}
		}

		line += int64(c)
	}

	if got := sumLines(counts); got != line {
		t.Fatalf("%s/%d: sumLines = %d, want %d", name, len(counts), got, line)
	}
}

// countingStore counts chunk loads.
type countingStore struct {
	ChunkStore

	loads int
}

func (c *countingStore) Load(i int) ([][]any, error) {
	c.loads++

	return c.ChunkStore.Load(i)
}

func TestLocateDoesNotLoadChunks(t *testing.T) {
	g, lines := buildGrid(t, 3*ChunkRows+17)
	cs := &countingStore{ChunkStore: g.store}
	g.store = cs

	for line := range lines {
		if _, err := g.Locate(line); err != nil {
			t.Fatal(err)
		}
	}

	rows, _, _ := g.Size()
	for row := range rows {
		if _, err := g.FirstLine(row); err != nil {
			t.Fatal(err)
		}
	}

	if cs.loads != 0 {
		t.Fatalf("Locate/FirstLine loaded %d chunks, want 0", cs.loads)
	}

	// Render row 0, evict its chunk, then hit the row cache again.
	if _, _, err := g.Cell(0, 0); err != nil {
		t.Fatal(err)
	}

	g.chunkCache = newLRU[int, [][]any](defaultChunkCache, chunkCacheBytes, minChunkCache)
	cs.loads = 0

	if _, _, err := g.Cell(1, 0); err != nil {
		t.Fatal(err)
	}

	if cs.loads != 0 {
		t.Fatalf("row-cache hit loaded %d chunks, want 0", cs.loads)
	}
}
