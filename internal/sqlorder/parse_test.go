package sqlorder

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang"
)

// TestSharedWASMLock runs Analyze and Plan from several goroutines while
// other code holds bqlang's WASM lock, as the embedded bqpls does. Plan
// parses twice (the query, then its own result): a parse nested inside
// the first one's callback would deadlock on the non-reentrant lock.
func TestSharedWASMLock(t *testing.T) {
	const sql = "SELECT a, b FROM t ORDER BY a DESC LIMIT 10"

	done := make(chan struct{})

	go func() {
		defer close(done)

		var wg sync.WaitGroup

		for range 8 {
			wg.Go(func() {
				for range 4 {
					bqlang.WithWASMLock(func() { time.Sleep(time.Millisecond) })

					if info := Analyze(sql); !info.Sure || len(info.Keys) != 1 || info.Keys[0].Path[0] != "a" || !info.Keys[0].Desc {
						t.Errorf("Analyze = %+v", info)
					}

					if edits, err := Plan(sql, []string{"b"}, false); err != nil || len(edits) == 0 {
						t.Errorf("Plan = %v, %v", edits, err)
					}
				}
			})
		}

		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("Analyze and Plan did not finish: a nested parse waits on the WASM lock")
	}
}

// TestRefusalsUnderLock checks that withLast still tells a parse error
// from a refusal fn returns.
func TestRefusalsUnderLock(t *testing.T) {
	if err := withLast("SELECT (", func(*lastQuery) error { return nil }); !errors.Is(err, errParse) {
		t.Errorf("parse error: got %v, want errParse", err)
	}

	if err := withLast("SELECT 1; IF TRUE THEN SELECT 2; END IF", func(*lastQuery) error { return nil }); !errors.Is(err, errControl) {
		t.Errorf("control flow: got %v, want errControl", err)
	}

	mine := &RefusalError{"mine"}
	if err := withLast("SELECT 1", func(*lastQuery) error { return mine }); !errors.Is(err, mine) {
		t.Errorf("fn's error: got %v, want it back", err)
	}
}

func TestLargeSQLReclaimsWASMArena(t *testing.T) {
	// Build a ~200 KiB valid multi-CTE SQL script and parse it repeatedly to
	// verify bqlang's arena reclamation keeps WASM linear memory from
	// doubling across consecutive large parses.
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
	if len(sql) < 128<<10 {
		t.Fatalf("test SQL len = %d, want >= 128 KiB", len(sql))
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

	// Without arena reclamation after each parse, 8 parses pile up arenas and double
	// WASM linear memory past 174-348 MiB.
	const maxAllowedGrowth = 64 << 20
	if after.HeapAlloc > before.HeapAlloc+maxAllowedGrowth {
		t.Fatalf("WASM HeapAlloc grew by %.1f MiB (%.1f -> %.1f MiB), want <= 64 MiB",
			float64(after.HeapAlloc-before.HeapAlloc)/(1<<20),
			float64(before.HeapAlloc)/(1<<20), float64(after.HeapAlloc)/(1<<20))
	}
}
