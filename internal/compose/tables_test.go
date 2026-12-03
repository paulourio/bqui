package compose

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqlang/lsp"
)

func TestRenderTables(t *testing.T) {
	fact := &lsp.TableMetaInfo{
		Type:                   "TABLE",
		NumBytes:               new(int64(1_234_000_000_000)),
		Partitioning:           &lsp.TablePartitioningInfo{Kind: "time", Type: "DAY", Field: "order_ts"},
		RequirePartitionFilter: true,
		Clustering:             []string{"customer_id", "store_id"},
		Columns: []lsp.TableColumnInfo{
			{Name: "order_id", Type: "INTEGER", Mode: "REQUIRED", Description: "order\n business key"},
			{Name: "customer_id", Type: "STRING"},
			{Name: "items", Type: "RECORD", Mode: "REPEATED", Fields: []lsp.TableColumnInfo{
				{Name: "sku", Type: "STRING"}, {Name: "qty", Type: "INTEGER"}, {Name: "price_amt", Type: "NUMERIC"},
			}},
		},
	}
	dim := &lsp.TableMetaInfo{Type: "VIEW", Columns: []lsp.TableColumnInfo{{Name: "customer_id", Type: "STRING"}}}

	res := lsp.DocumentTablesResult{
		Tables: []lsp.DocumentTableEntry{
			{Ref: "p.other.t", Role: "read", Statement: 0},
			{Ref: "p.sales.order_fact", Role: "read", Statement: 1, Meta: fact},
			{Ref: "p.sales.order_fact", Role: "read", Statement: 1, Meta: fact},
			{Ref: "p.met.customer_order_met", Role: "write", Statement: 1},
		},
		Extra: []lsp.ExtraTableEntry{
			{Ref: "p.sales.customer_dim", Meta: dim},
			{Ref: "e.g", Meta: nil},                 // not a table: left out
			{Ref: "p.sales.order_fact", Meta: fact}, // already shown
		},
	}

	golden(t, "tables.txt", RenderTables(res, 1, nil))
}

func TestRenderTablesPartitioning(t *testing.T) {
	for _, tt := range []struct {
		p    lsp.TablePartitioningInfo
		req  bool
		want string
	}{
		{lsp.TablePartitioningInfo{Kind: "ingestion", Type: "day"}, false, "PARTITION BY _PARTITIONTIME (DAY)"},
		{lsp.TablePartitioningInfo{Kind: "range", Field: "id"}, true, "PARTITION BY RANGE_BUCKET(id) (filter required)"},
	} {
		got := RenderTables(lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
			{Ref: "p.d.t", Role: "read", Meta: &lsp.TableMetaInfo{Partitioning: &tt.p, RequirePartitionFilter: tt.req}},
		}}, 0, nil)
		if !strings.Contains(got, "--   "+tt.want+"\n") {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

func tablesN(n int, meta *lsp.TableMetaInfo) lsp.DocumentTablesResult {
	var res lsp.DocumentTablesResult
	for i := range n {
		res.Tables = append(res.Tables, lsp.DocumentTableEntry{Ref: fmt.Sprintf("p.d.t%02d", i), Role: "read", Meta: meta})
	}

	return res
}

func TestRenderTablesCount(t *testing.T) {
	meta := &lsp.TableMetaInfo{Type: "TABLE"}

	if got := RenderTables(tablesN(MaxTables, meta), 0, nil); strings.Contains(got, "omitted") {
		t.Errorf("at the bound: %s", got)
	}

	got := RenderTables(tablesN(MaxTables+1, meta), 0, nil)
	if !strings.Contains(got, "-- (1 more tables omitted)\n") || strings.Contains(got, "p.d.t20") {
		t.Errorf("over the bound: %s", got)
	}

	res := tablesN(1, meta)
	res.Truncated = true

	if got := RenderTables(res, 0, nil); !strings.HasSuffix(got, "-- (more tables omitted)\n") {
		t.Errorf("bqpls cut: %s", got)
	}
}

func cols(n int) []lsp.TableColumnInfo {
	out := make([]lsp.TableColumnInfo, n)
	for i := range out {
		out[i] = lsp.TableColumnInfo{Name: fmt.Sprintf("c%03d", i), Type: "STRING"}
	}

	return out
}

func TestRenderTablesColumns(t *testing.T) {
	one := func(c []lsp.TableColumnInfo) string {
		return RenderTables(lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{
			{Ref: "p.d.t", Role: "read", Meta: &lsp.TableMetaInfo{Columns: c}},
		}}, 0, nil)
	}

	if got := one(cols(MaxColumnsPerTable)); strings.Contains(got, "omitted") {
		t.Error("500 columns were cut")
	}

	if got := one(cols(MaxColumnsPerTable + 37)); !strings.Contains(got, "-- (37 more columns omitted)\n") {
		t.Errorf("537 columns: %s", got[len(got)-80:])
	}

	// Nested fields count: 498 columns plus a record of 3 fields is 502.
	c := cols(MaxColumnsPerTable - 2)
	c = append(c, lsp.TableColumnInfo{Name: "r", Type: "RECORD", Fields: cols(3)})

	if got := one(c); !strings.Contains(got, "-- (4 more columns omitted)\n") {
		t.Errorf("nested: %s", got[len(got)-80:])
	}

	// One record wider than the whole budget is cut inside.
	got := one([]lsp.TableColumnInfo{{Name: "r", Type: "RECORD", Fields: cols(MaxColumnsPerTable + 10)}})
	if !strings.Contains(got, "… 11 more fields>") {
		t.Errorf("wide record: %s", got[len(got)-80:])
	}
}

func TestRenderTablesDescription(t *testing.T) {
	at := strings.Repeat("d", MaxDescriptionRunes)

	got := RenderTables(lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{{Ref: "p.d.t", Role: "read", Meta: &lsp.TableMetaInfo{
		Columns: []lsp.TableColumnInfo{{Name: "a", Type: "STRING", Description: at}, {Name: "b", Type: "STRING", Description: at + "d"}},
	}}}}, 0, nil)

	if !strings.Contains(got, "-- "+at+"\n") {
		t.Error("a description at the bound was cut")
	}

	if !strings.Contains(got, "-- "+at[:MaxDescriptionRunes-1]+"…\n") {
		t.Errorf("a description over the bound was not cut: %s", got)
	}
}

func TestRenderTablesBytes(t *testing.T) {
	// Each table is about 7 KiB, so the 64 KiB block holds 9 of them.
	meta := &lsp.TableMetaInfo{Columns: cols(MaxColumnsPerTable)}
	for i := range meta.Columns {
		meta.Columns[i].Description = "x"
	}

	got := RenderTables(tablesN(15, meta), 0, nil)
	if len(got) > MaxTableBlockBytes+64 {
		t.Errorf("block %d bytes", len(got))
	}

	shown := strings.Count(got, "-- read: ")
	if !strings.Contains(got, fmt.Sprintf("-- (%d more tables omitted)\n", 15-shown)) || shown == 0 || shown == 15 {
		t.Errorf("%d tables shown: %s", shown, got[len(got)-80:])
	}
}

func TestInstructionRefs(t *testing.T) {
	got := InstructionRefs("join with sales.customer_dim and `my-proj.ds.t1`, e.g. like proj-1.ds.t2; " +
		"use 3.5 and sales.customer_dim again")
	want := []string{"sales.customer_dim", "my-proj.ds.t1", "e.g", "proj-1.ds.t2"}

	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	var many strings.Builder
	for i := range MaxInstructionRefs + 5 {
		fmt.Fprintf(&many, "d.t%d ", i)
	}

	if n := len(InstructionRefs(many.String())); n != MaxInstructionRefs {
		t.Errorf("%d refs", n)
	}
}

func TestExtraRefs(t *testing.T) {
	if got, want := extraRefs("join it with c.third and b.second", nil), []string{"c.third", "b.second"}; !slices.Equal(got, want) {
		t.Errorf("instruction: got %q, want %q", got, want)
	}

	// Picked tables come first; a name the instruction repeats is listed
	// once.
	got := extraRefs("join C.Third", []string{"c.third", "p.d.picked"})
	if want := []string{"c.third", "p.d.picked"}; !slices.Equal(got, want) {
		t.Errorf("picked: got %q, want %q", got, want)
	}

	if got := extraRefs("", nil); len(got) != 0 {
		t.Errorf("nothing: got %q, want none", got)
	}
}

func TestPickedRefs(t *testing.T) {
	long := strings.Repeat("x", maxRefBytes)

	got := PickedRefs([]string{" `p.d.a` ", "", "P.D.A", "p.d." + long, "p.d.b"})
	if want := []string{"p.d.a", "p.d.b"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q (trimmed, no repeats, no over-long name)", got, want)
	}

	// A name of exactly maxRefBytes is kept.
	if got := PickedRefs([]string{long}); len(got) != 1 {
		t.Errorf("a %d-byte name was dropped", maxRefBytes)
	}

	var many []string
	for i := range MaxPickedTables + 3 {
		many = append(many, fmt.Sprintf("p.d.t%d", i))
	}

	if n := len(PickedRefs(many[:MaxPickedTables])); n != MaxPickedTables {
		t.Errorf("%d picked, want all %d under the cap", n, MaxPickedTables)
	}

	if n := len(PickedRefs(many)); n != MaxPickedTables {
		t.Errorf("%d picked, want the cap %d", n, MaxPickedTables)
	}
}

func TestRenderTablesPicked(t *testing.T) {
	meta := &lsp.TableMetaInfo{Type: "VIEW", Columns: []lsp.TableColumnInfo{{Name: "id", Type: "INT64"}}}
	res := lsp.DocumentTablesResult{
		Tables: []lsp.DocumentTableEntry{
			{Ref: "p.d.read", Role: "read", Meta: meta},
			{Ref: "p.d.both", Role: "read", Meta: meta},
		},
		Extra: []lsp.ExtraTableEntry{{Ref: "p.d.both", Meta: meta}, {Ref: "p.d.named", Meta: meta}},
	}

	got := RenderTables(res, 0, []string{"P.D.BOTH", "p.d.cold"})
	want := "-- picked: P.D.BOTH  VIEW\nid INT64,\n" +
		"-- picked: p.d.cold  (schema not loaded)\n" +
		"-- read: p.d.read  VIEW\nid INT64,\n" +
		"-- named: p.d.named  VIEW\nid INT64,\n"

	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
