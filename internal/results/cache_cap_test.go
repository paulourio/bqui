package results

import "testing"

// TestChunkCacheBytesBindBeforeCount checks a grid of many small chunks
// keeps every chunk cached while their bytes fit the budget: the entry
// count cap must not be what binds, or random reads over results of many
// small chunks (REST pages) miss although the budget has room.
func TestChunkCacheBytesBindBeforeCount(t *testing.T) {
	const chunks = 300

	g, _ := wideGridIn(newBudget[int, [][]any](chunkCacheBytes), newBudget[int64, *renderedRow](rowCacheBytes), chunks, 8, 1)
	defer g.Release()

	for ci := range int64(chunks) {
		if _, err := g.Row(ci * 8); err != nil {
			t.Fatal(err)
		}
	}

	st := g.CacheStats()
	if st.ChunkBytes > chunkCacheBytes {
		t.Fatalf("fixture too large: %d B for a %d B budget", st.ChunkBytes, chunkCacheBytes)
	}

	if st.ChunkEntries != chunks {
		t.Errorf("%d of %d chunks cached in %d of %d B: the count cap bound before the bytes",
			st.ChunkEntries, chunks, st.ChunkBytes, chunkCacheBytes)
	}
}
