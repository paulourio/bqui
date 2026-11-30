package results

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"
)

// seq yields the lines 0..n-1.
func seq(n int64) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for l := range n {
			if !yield(l) {
				return
			}
		}
	}
}

func lineSeq(lines ...int64) iter.Seq[int64] {
	return func(yield func(int64) bool) {
		for _, l := range lines {
			if !yield(l) {
				return
			}
		}
	}
}

// refTSV is the results pane's copyLines before CopyLines (ui, 329a941):
// the header, then each line's cells as displayed.
func refTSV(g *Grid, lines []int64) string {
	if len(lines) == 0 {
		return ""
	}

	cols := g.Columns()

	var b strings.Builder

	for i, c := range cols {
		if i > 0 {
			b.WriteByte('\t')
		}

		b.WriteString(c.Name)
	}

	b.WriteByte('\n')

	var cells []Cell

	for _, line := range lines {
		cells = lineCells(g, line, len(cols), cells)

		for i, c := range cols {
			if i > 0 {
				b.WriteByte('\t')
			}

			switch cell := cells[i]; cell.Kind {
			case Value:
				b.WriteString(FormatCell(c.Type, cell.V))
			case Null:
				b.WriteString("null")
			case Blank:
			}
		}

		b.WriteByte('\n')
	}

	return b.String()
}

func mustCopy(t *testing.T, g *Grid, kind CopyKind, lines iter.Seq[int64], lim CopyLimits) CopyOut {
	t.Helper()

	out, err := CopyLines(context.Background(), g, kind, lines, lim)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// TestCopyLinesTSV pins the TSV text of the nested fixture: continuation
// lines leave the row's scalar cells blank, a NULL reads "null".
func TestCopyLinesTSV(t *testing.T) {
	g, lines := buildGrid(t, 3)

	out := mustCopy(t, g, CopyTSV, seq(lines), CopyLimits{})

	want := "order_id\tcustomer.name\tcustomer.tier\titems.sku\titems.qty\titems.tags\n" +
		"0\ta\tg\tx\t1\tt1\n" +
		"\t\t\t\t\tt2\n" +
		"\t\t\ty\t2\t\n" +
		"1\tb\tnull\t\t\t\n" +
		"2\tc\ts\tz\t3\t\n"
	if out.Text != want || out.Lines != 5 || out.Cut != CutNone || out.Over != 0 {
		t.Errorf("copy = %+v\nwant %q", out, want)
	}

	all := make([]int64, 0, lines)
	for l := range lines {
		all = append(all, l)
	}

	if ref := refTSV(g, all); out.Text != ref {
		t.Errorf("differs from the old copyLines:\n%q\n%q", out.Text, ref)
	}

	if out := mustCopy(t, g, CopyTSV, lineSeq(), CopyLimits{}); out.Text != "" || out.Lines != 0 {
		t.Errorf("empty selection = %+v", out)
	}
}

// TestCopyLinesNDJSON checks each row is copied once, even when several
// of its lines are selected, and in the order of the lines.
func TestCopyLinesNDJSON(t *testing.T) {
	g, _ := buildGrid(t, 3)

	out := mustCopy(t, g, CopyNDJSON, lineSeq(1, 2, 3), CopyLimits{}) // rows 0 (lines 0-2) and 1

	rows := strings.Split(strings.TrimSuffix(out.Text, "\n"), "\n")
	if len(rows) != 2 || out.Lines != 2 {
		t.Fatalf("copy = %+v", out)
	}

	for i, want := range []int64{0, 1} {
		var obj map[string]any
		if err := json.Unmarshal([]byte(rows[i]), &obj); err != nil {
			t.Fatal(err)
		}

		if id, _ := obj["order_id"].(string); id != []string{"0", "1"}[i] {
			t.Errorf("row %d: %s, want order_id %d", i, rows[i], want)
		}
	}
}

// unitSizes returns the byte size of each output unit of a full copy
// (the first one with the TSV header).
func unitSizes(t *testing.T, g *Grid, kind CopyKind, lines int64) []int {
	t.Helper()

	var sizes []int

	prev := 0

	for n := int64(1); n <= lines; n++ {
		out := mustCopy(t, g, kind, seq(n), CopyLimits{})
		if out.Lines > len(sizes) {
			sizes = append(sizes, len(out.Text)-prev)
			prev = len(out.Text)
		}
	}

	return sizes
}

// TestCopyLinesCaps crosses each limit for both kinds, with a control
// exactly at the limit: the copy ends on a whole unit and names the cut.
func TestCopyLinesCaps(t *testing.T) {
	spillGrid := func(t *testing.T) (*Grid, int64) {
		t.Helper()

		s, err := NewSpillStore(t.TempDir(), jsonDecode)
		if err != nil {
			t.Fatal(err)
		}

		t.Cleanup(func() { _ = s.Close() })

		g := NewGrid([]Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}, s)
		for i := range 4 {
			if err := AppendSpilled(g, s, jsonBlob(t, i*50, 50)); err != nil {
				t.Fatal(err)
			}
		}

		g.Finish(nil)

		_, lines, _ := g.Size()

		return g, lines
	}

	grids := map[string]func(t *testing.T) (*Grid, int64){
		"memory": func(t *testing.T) (*Grid, int64) { t.Helper(); return buildGrid(t, 30) },
		"spill":  spillGrid,
	}

	for gname, build := range grids {
		for _, kind := range []CopyKind{CopyTSV, CopyNDJSON} {
			g, lines := build(t)
			sizes := unitSizes(t, g, kind, lines)
			full := mustCopy(t, g, kind, seq(lines), CopyLimits{})

			if len(sizes) < 5 || full.Lines != len(sizes) {
				t.Fatalf("%s/%d: %d units, full copy %d", gname, kind, len(sizes), full.Lines)
			}

			at := sizes[0] + sizes[1] + sizes[2] // three whole units

			cases := []struct {
				name  string
				lim   CopyLimits
				units int
				cut   CutBy
			}{
				{"bytes at the limit", CopyLimits{Bytes: at}, 3, CutBytes},
				{"bytes one over", CopyLimits{Bytes: at + sizes[3] - 1}, 3, CutBytes},
				{"bytes fit four", CopyLimits{Bytes: at + sizes[3]}, 4, CutBytes},
				{"lines at the limit", CopyLimits{Lines: 3}, 3, CutLines},
				{"lines all", CopyLimits{Lines: len(sizes)}, len(sizes), CutNone},
				{"bytes all", CopyLimits{Bytes: len(full.Text)}, len(sizes), CutNone},
			}

			for _, c := range cases {
				out := mustCopy(t, g, kind, seq(lines), c.lim)
				if out.Lines != c.units || out.Cut != c.cut || out.Over != 0 || !strings.HasPrefix(full.Text, out.Text) ||
					!strings.HasSuffix(out.Text, "\n") {
					t.Errorf("%s/%d %s: %d units, cut %d, over %d, %d bytes; want %d units, cut %d",
						gname, kind, c.name, out.Lines, out.Cut, out.Over, len(out.Text), c.units, c.cut)
				}

				if c.lim.Bytes > 0 && len(out.Text) > c.lim.Bytes {
					t.Errorf("%s/%d %s: %d bytes over the %d limit", gname, kind, c.name, len(out.Text), c.lim.Bytes)
				}
			}

			// The first unit alone over the byte limit: nothing, with its size.
			out := mustCopy(t, g, kind, seq(lines), CopyLimits{Bytes: sizes[0] - 1})
			if out.Text != "" || out.Over != sizes[0] || out.Lines != 0 {
				t.Errorf("%s/%d first unit over: %+v, want over %d", gname, kind, out, sizes[0])
			}

			if out := mustCopy(t, g, kind, seq(lines), CopyLimits{Bytes: sizes[0]}); out.Lines != 1 || out.Over != 0 {
				t.Errorf("%s/%d first unit at the limit: %+v", gname, kind, out)
			}
		}
	}
}

// TestCopyLinesCancel checks a cancelled copy stops within 256 lines.
func TestCopyLinesCancel(t *testing.T) {
	g, _ := buildGrid(t, 3000)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	read := 0
	counted := func(yield func(int64) bool) {
		for l := int64(0); ; l++ {
			read++
			if !yield(l % 3000) {
				return
			}
		}
	}

	for _, kind := range []CopyKind{CopyTSV, CopyNDJSON} {
		read = 0

		if _, err := CopyLines(ctx, g, kind, counted, CopyLimits{}); err == nil || read > copyCheckEvery {
			t.Errorf("kind %d: err %v after %d lines", kind, err, read)
		}
	}
}

// BenchmarkCopyLines copies 20,001 TSV lines of the nested fixture.
func BenchmarkCopyLines(b *testing.B) {
	m := &MemoryStore{}
	g := NewGrid(ordersFields(), m)
	rows := make([][]any, 0, 20_001)

	for i := range 20_001 {
		rows = append(rows, order(int64(i), "c", "s", item("z", 3)))
	}

	AppendRows(g, m, rows)
	g.Finish(nil)

	b.ReportAllocs()

	for b.Loop() {
		if _, err := CopyLines(context.Background(), g, CopyTSV, seq(20_001), CopyLimits{}); err != nil {
			b.Fatal(err)
		}
	}
}
