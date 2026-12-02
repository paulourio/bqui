package sqlorder

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func TestCachedParserOptionsReused(t *testing.T) {
	a := defaultParserOptions()
	b := defaultParserOptions()

	if a == nil || a != b {
		t.Fatalf("defaultParserOptions returned %p and %p, want identical non-nil singleton", a, b)
	}

	// Verify repeated parses with the shared options succeed and stay isolated.
	for range 8 {
		info := Analyze("SELECT a, b FROM t ORDER BY a DESC LIMIT 10")
		if !info.Sure || len(info.Keys) != 1 || len(info.Keys[0].Path) != 1 || info.Keys[0].Path[0] != "a" || !info.Keys[0].Desc {
			t.Fatalf("Analyze = %+v", info)
		}
	}
}

func TestLargeSQLReclaimsWASMArena(t *testing.T) {
	// Build a ~200 KiB valid multi-CTE SQL script (> largeSQLBytes) and parse it
	// repeatedly to verify synchronous finalizer draining prevents WASM linear
	// memory from doubling across consecutive large parses.
	var sb strings.Builder
	sb.WriteString("WITH\n")

	const ctes = 160
	for i := range ctes {
		if i > 0 {
			sb.WriteString(",\n")
		}

		fmt.Fprintf(&sb, "cte_%03d AS (\n  SELECT id, user_id, region, amount, created_at,\n", i)
		for j := range 20 {
			fmt.Fprintf(&sb, "    COALESCE(CAST(col_%02d AS FLOAT64), 0.0) AS metric_%02d,\n", j, j)
		}

		fmt.Fprintf(&sb, "    %d AS batch_no\n  FROM `proj.ds.orders` WHERE amount > %d\n)", i, i)
	}

	sb.WriteString("\nSELECT id, amount FROM cte_159 ORDER BY amount DESC LIMIT 100\n")

	sql := sb.String()
	if len(sql) < largeSQLBytes {
		t.Fatalf("test SQL len = %d, want >= %d", len(sql), largeSQLBytes)
	}

	// Warm up once so WASM baseline memory is allocated.
	info := Analyze(sql)
	if !info.Sure || len(info.Keys) != 1 || info.Keys[0].Path[0] != "amount" || !info.Keys[0].Desc {
		t.Fatalf("initial Analyze = %+v", info)
	}

	runtime.GC()

	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	for range 6 {
		got := Analyze(sql)
		if !got.Sure || len(got.Keys) != 1 || got.Keys[0].Path[0] != "amount" || !got.Keys[0].Desc {
			t.Fatalf("repeated Analyze = %+v", got)
		}
	}

	edits, err := Plan(sql, []string{"id"}, false)
	if err != nil || len(edits) == 0 {
		t.Fatalf("Plan(large SQL) = %v, %v", edits, err)
	}

	runtime.GC()

	var after runtime.MemStats
	runtime.ReadMemStats(&after)

	t.Logf("large SQL (%d KiB): HeapAlloc before=%.1f MiB after=%.1f MiB",
		len(sql)/1024, float64(before.HeapAlloc)/(1<<20), float64(after.HeapAlloc)/(1<<20))

	// Without synchronous finalizer draining, 8 parses pile up arenas and double
	// WASM linear memory past 174-348 MiB.
	const maxAllowedGrowth = 64 << 20
	if after.HeapAlloc > before.HeapAlloc+maxAllowedGrowth {
		t.Fatalf("WASM HeapAlloc grew by %.1f MiB (%.1f -> %.1f MiB), want <= 64 MiB",
			float64(after.HeapAlloc-before.HeapAlloc)/(1<<20),
			float64(before.HeapAlloc)/(1<<20), float64(after.HeapAlloc)/(1<<20))
	}
}
