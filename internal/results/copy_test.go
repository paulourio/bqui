package results

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"testing"
)

// TestTSVHeaderQuotesNames checks that a column name with a tab, a line
// break or a leading quote is quoted like a value, so the header stays
// one row with one field per column; a plain name stays bare.
func TestTSVHeaderQuotesNames(t *testing.T) {
	cols := []Column{
		{Name: "plain"},
		{Name: "a\tb"},
		{Name: "line\nbreak"},
		{Name: `"quoted`},
		{Name: "cr\rname"},
	}

	got := string(tsvHeader(cols, []int{0, 1, 2, 3, 4, 9}))
	want := "plain\t\"a\tb\"\t\"line\nbreak\"\t\"\"\"quoted\"\t\"cr\rname\"\t\n"

	if got != want {
		t.Fatalf("tsvHeader = %q, want %q", got, want)
	}

	if got := string(tsvHeader(cols[:1], []int{0})); got != "plain\n" {
		t.Fatalf("plain header = %q, want %q", got, "plain\n")
	}
}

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

// refTSV is the results pane's copyLines before CopyLines (ui, 329a941),
// with whole values in place of the cut display form: the header, then
// each line's cells, quoted when they hold a tab or a line break or
// start with a double quote.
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
				v := FormatValue(c.Type, cell.V)
				if strings.ContainsAny(v, "\t\n\r") || strings.HasPrefix(v, `"`) {
					v = `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
				}

				b.WriteString(v)
			case Null:
				b.WriteString("null")
			case Blank, Empty:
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

// flatGrid is a one-row grid of the given STRING and JSON values.
func flatGrid(t *testing.T, fields []Field, row []any) *Grid {
	t.Helper()

	m := &MemoryStore{}
	g := NewGrid(fields, m)
	AppendRows(g, m, [][]any{row})
	g.Finish(nil)

	return g
}

// TestCopyLinesTSVWholeValues checks Copy Rows copies each value whole,
// not the grid's display form (cut at MaxCellRunes, ⏎ and ⇥): long text
// and JSON verbatim, a tab or line break quoted the way spreadsheets read
// pasted TSV, quotes alone left as they are.
func TestCopyLinesTSVWholeValues(t *testing.T) {
	long := strings.Repeat("0123456789abcdef", 40)[:600] // over MaxCellRunes
	js := `{"script_hex":"` + strings.Repeat("ab", 1000) + `"}`

	fields := []Field{
		{Name: "long", Type: TypeString},
		{Name: "json", Type: TypeJSON},
		{Name: "tabbed", Type: TypeString},
		{Name: "quoted", Type: TypeJSON},
		{Name: "crlf", Type: TypeString},
		{Name: "none", Type: TypeString},
	}

	g := flatGrid(t, fields, []any{long, js, "a\tb\nc \"q\"", `{"k":"v"}`, "x\r\ny", nil})

	out := mustCopy(t, g, CopyTSV, seq(1), CopyLimits{})

	want := "long\tjson\ttabbed\tquoted\tcrlf\tnone\n" +
		long + "\t" + js + "\t" + `"a` + "\tb\nc " + `""q"""` + "\t" + `{"k":"v"}` + "\t" + "\"x\r\ny\"" + "\tnull\n"
	if out.Text != want || out.Lines != 1 {
		t.Errorf("copy = %q\nwant   %q", out.Text, want)
	}

	if strings.ContainsAny(out.Text, "…⏎⇥") {
		t.Errorf("copy holds display symbols: %q", out.Text)
	}
}

// TestCopyLinesTSVWholeValueCap crosses the byte cap with one long cell:
// a value one byte over makes the copy refuse (Over), one at the cap
// copies whole.
func TestCopyLinesTSVWholeValueCap(t *testing.T) {
	const header = "v\n"

	cell := strings.Repeat("x", 4096)
	g := flatGrid(t, []Field{{Name: "v", Type: TypeString}}, []any{cell})
	size := len(header) + len(cell) + 1

	if out := mustCopy(t, g, CopyTSV, seq(1), CopyLimits{Bytes: size - 1}); out.Over != size || out.Text != "" || out.Lines != 0 {
		t.Errorf("one byte over the cap: Over %d (want %d), %d lines, %d bytes", out.Over, size, out.Lines, len(out.Text))
	}

	if out := mustCopy(t, g, CopyTSV, seq(1), CopyLimits{Bytes: size}); out.Over != 0 || out.Text != header+cell+"\n" {
		t.Errorf("at the cap: Over %d, %d bytes, want the whole value", out.Over, len(out.Text))
	}
}

// TestCopyLinesTSVLeadingQuote checks values that start with a double
// quote are quoted: a TSV reader takes a leading quote for an opening
// one (Python's csv excel-tab dialect read the unquoted forms as abc,
// Hello, she said and an empty string). Each field below reads back as
// its value in that dialect; a quote inside a value stays as it is.
func TestCopyLinesTSVLeadingQuote(t *testing.T) {
	for _, tc := range []struct{ value, field string }{
		{`"abc"`, `"""abc"""`},
		{`"Hello," she said`, `"""Hello,"" she said"`},
		{`""`, `""""""`},
		{`a"b`, `a"b`},             // control: a quote inside
		{`{"k":"v"}`, `{"k":"v"}`}, // control: a JSON object
	} {
		g := flatGrid(t, []Field{{Name: "v", Type: TypeJSON}}, []any{tc.value})

		if out := mustCopy(t, g, CopyTSV, seq(1), CopyLimits{}); out.Text != "v\n"+tc.field+"\n" {
			t.Errorf("%s copies as %q, want %q", tc.value, out.Text, "v\n"+tc.field+"\n")
		}
	}
}

// TestCopyLinesCancelledBeforeStart: a context cancelled before CopyLines
// starts makes it return context.Canceled.
func TestCopyLinesCancelledBeforeStart(t *testing.T) {
	g, _ := buildGrid(t, 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	out, err := CopyLines(ctx, g, CopyTSV, seq(10), CopyLimits{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CopyLines with already-cancelled ctx returned err=%v, Lines=%d; want context.Canceled", err, out.Lines)
	}
}

// TestCopyLinesTSVChecksLinesLimitBeforeLineLoad: a TSV copy stops at the
// Lines limit before loading the next line.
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
