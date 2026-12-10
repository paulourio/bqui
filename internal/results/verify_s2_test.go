package results

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRepro_S2_7_AppendRowJSONLimitScansFullCompactTypeJSON(t *testing.T) {
	const size = 32 << 20
	hugeJSON := `{"blob":"` + strings.Repeat("a", size) + `"}`
	hugeStr := strings.Repeat("a", size)

	t0 := time.Now()
	outJSON, okJSON := AppendRowJSONLimit(nil, []Field{{Name: "j", Type: TypeJSON}}, []any{hugeJSON}, 64)
	durJSON := time.Since(t0)

	t1 := time.Now()
	_, okStr := AppendRowJSONLimit(nil, []Field{{Name: "s", Type: TypeString}}, []any{hugeStr}, 64)
	durStr := time.Since(t1)

	if okJSON || okStr {
		t.Fatalf("expected ok=false for 32 MiB values under maxBytes=64, got json=%v str=%v", okJSON, okStr)
	}
	// An early-aborting O(maxBytes) pass takes microseconds; scanning all 32 MiB takes tens of milliseconds.
	if durJSON > 5*time.Millisecond {
		t.Fatalf("AppendRowJSONLimit(TypeJSON, 32 MiB, maxBytes=64) scanned full input in %v (TypeString took %v; out=%q)",
			durJSON, durStr, outJSON)
	}
}

func TestRepro_S2_9_LeafValuesExceedsRenderedGridCellsAtMaxLines(t *testing.T) {
	fields := []Field{
		{Name: "items", Type: TypeStruct, Repeated: true, Fields: []Field{
			{Name: "pad", Type: TypeInt64, Repeated: true},
			{Name: "sku", Type: TypeString},
		}},
	}
	pad := make([]any, MaxLinesPerRow-1)
	for i := range pad {
		pad[i] = int64(i)
	}
	row := []any{[]any{
		[]any{pad, "sku0"},
		[]any{[]any{int64(1)}, "sku1"},
		[]any{[]any{int64(2)}, "sku2"}, // starts at line 10,000 == MaxLinesPerRow, never shown in grid
	}}

	m := &MemoryStore{}
	g := NewGrid(fields, m)
	AppendRows(g, m, [][]any{row})
	g.Finish(nil)

	want := gridValues(t, g, 1)[0]
	var got []any
	complete := LeafValues(fields, row, g.Columns()[1], func(v any) bool {
		got = append(got, v)
		return true
	})

	if complete {
		t.Fatalf("LeafValues(items.sku) reported complete=true across MaxLinesPerRow truncation")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LeafValues(items.sku) = %v, want grid's displayed cells %v", got, want)
	}
}

func TestRepro_S2_12_CopyLinesIgnoresInitialCancelledContext(t *testing.T) {
	g, _ := buildGrid(t, 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	out, err := CopyLines(ctx, g, CopyTSV, seq(10), CopyLimits{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CopyLines with already-cancelled ctx returned err=%v, Lines=%d; want context.Canceled", err, out.Lines)
	}
}

func TestCopyLinesTSVChecksLinesLimitBeforeLineLoad(t *testing.T) {
	g, _ := buildGrid(t, 10)

	// Select lines [0, 1, 999999]; with Lines=2, line 999999 is never loaded.
	readLines := 0
	lines := func(yield func(int64) bool) {
		for _, l := range []int64{0, 1, 2} {
			readLines++
			if !yield(l) {
				return
			}
		}
	}

	out, err := CopyLines(context.Background(), g, CopyTSV, lines, CopyLimits{Lines: 2})
	if err != nil {
		t.Fatal(err)
	}

	if out.Lines != 2 || out.Cut != CutLines {
		t.Fatalf("got Lines=%d Cut=%v, want Lines=2 Cut=CutLines", out.Lines, out.Cut)
	}

	if readLines != 3 {
		t.Fatalf("readLines=%d, want 3 (stopped on 3rd line before loading)", readLines)
	}
}
