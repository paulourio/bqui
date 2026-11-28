package results

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"testing"
)

// jsonDecode stands in for Arrow decoding: blobs are JSON arrays of rows.
func jsonDecode(data []byte) ([][]any, error) {
	var raw [][]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}

	// JSON numbers decode as float64; that is fine for layout tests.
	return raw, nil
}

func TestSpillStoreRoundTripAndCleanup(t *testing.T) {
	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}

	s, err := NewSpillStore(t.TempDir(), jsonDecode)
	if err != nil {
		t.Fatal(err)
	}

	g := NewGrid(fields, s)

	blobs := []string{
		`[[1, ["a","b"]], [2, []]]`, // 2 + 1 lines
		`[[3, ["c"]]]`,              // 1 line
	}

	for _, b := range blobs {
		if err = AppendSpilled(g, s, []byte(b)); err != nil {
			t.Fatal(err)
		}
	}

	g.Finish(nil)

	rows, lines, _ := g.Size()
	if rows != 3 || lines != 4 {
		t.Fatalf("size = %d rows / %d lines", rows, lines)
	}

	c, p, err := g.Cell(1, 1)
	if err != nil || c.V != "b" || p.Row != 0 || p.Sub != 1 {
		t.Fatalf("cell(1,1) = %+v %+v %v", c, p, err)
	}

	c, p, _ = g.Cell(3, 1)
	if c.V != "c" || p.Row != 2 {
		t.Fatalf("cell(3,1) = %+v %+v", c, p)
	}

	if s.Bytes() != int64(len(blobs[0])+len(blobs[1])) {
		t.Errorf("spill size = %d", s.Bytes())
	}

	name := s.f.Name()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("spill file not removed: %v", err)
	}

	if _, err := s.Load(0); !errors.Is(err, ErrClosed) {
		t.Errorf("Load after Close: %v", err)
	}
}

// jsonBlob encodes n rows of (id, tags) with 0 to 3 tags each.
func jsonBlob(t *testing.T, first, n int) []byte {
	t.Helper()

	rows := make([][]any, n)
	for i := range rows {
		id := first + i

		tags := []any{}
		for k := range id % 4 {
			tags = append(tags, "t"+strconv.Itoa(k))
		}

		rows[i] = []any{id, tags}
	}

	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}

	return data
}

// TestSpillSplitMatchesWhole checks that splitting blobs into chunks of at
// most maxRows rows changes no answer of the grid, only its chunking.
func TestSpillSplitMatchesWhole(t *testing.T) {
	const maxRows = 7

	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}
	ranges := 0
	decodeRange := func(data []byte, lo, hi int) ([][]any, error) {
		ranges++

		rows, err := jsonDecode(data)
		if err != nil {
			return nil, err
		}

		return rows[lo:hi:hi], nil
	}

	whole, err := NewSpillStore(t.TempDir(), jsonDecode)
	if err != nil {
		t.Fatal(err)
	}
	defer whole.Close()

	split, err := NewSpillStore(t.TempDir(), jsonDecode, WithRowSplit(maxRows, decodeRange))
	if err != nil {
		t.Fatal(err)
	}
	defer split.Close()

	gw, gs := NewGrid(fields, whole), NewGrid(fields, split)
	wantChunks, first := 0, 0

	for _, n := range []int{1, 7, 8, 20, 50, 3} {
		blob := jsonBlob(t, first, n)
		first += n
		wantChunks += (n + maxRows - 1) / maxRows

		if err := AppendSpilled(gw, whole, blob); err != nil {
			t.Fatal(err)
		}

		if err := AppendSpilled(gs, split, blob); err != nil {
			t.Fatal(err)
		}
	}

	gw.Finish(nil)
	gs.Finish(nil)

	if got := len(split.chunks); got != wantChunks {
		t.Fatalf("split store has %d chunks, want %d", got, wantChunks)
	}

	for _, c := range split.chunks {
		if !c.whole && c.hi-c.lo > maxRows {
			t.Fatalf("chunk %+v has more than %d rows", c, maxRows)
		}
	}

	rows, lines, _ := gw.Size()
	if r, l, _ := gs.Size(); r != rows || l != lines {
		t.Fatalf("size %d/%d split vs %d/%d whole", r, l, rows, lines)
	}

	for line := range lines {
		pw, _ := gw.Locate(line)
		if ps, _ := gs.Locate(line); ps != pw {
			t.Fatalf("Locate(%d): %+v split vs %+v whole", line, ps, pw)
		}

		for col := range len(gw.Columns()) {
			cw, _, _ := gw.Cell(line, col)
			if cs, _, err := gs.Cell(line, col); err != nil || !reflect.DeepEqual(cs, cw) {
				t.Fatalf("Cell(%d, %d): %+v %v split vs %+v whole", line, col, cs, err, cw)
			}
		}
	}

	for row := range rows {
		rw, _ := gw.Row(row)
		if rs, err := gs.Row(row); err != nil || !reflect.DeepEqual(rs, rw) {
			t.Fatalf("Row(%d): %v %v split vs %v whole", row, rs, err, rw)
		}

		fw, _ := gw.FirstLine(row)
		if fs, _ := gs.FirstLine(row); fs != fw {
			t.Fatalf("FirstLine(%d): %d split vs %d whole", row, fs, fw)
		}
	}

	if ranges == 0 {
		t.Fatal("no chunk was loaded through decodeRange")
	}

	// Append itself never splits.
	if _, err := split.Append(fields, jsonBlob(t, 0, 20)); err != nil || !split.chunks[len(split.chunks)-1].whole {
		t.Fatalf("Append split a blob (err %v)", err)
	}
}

// TestWithRowSplitRejectsBadArguments checks that a split without a range
// decoder, or without a positive row bound, fails when configured rather
// than on the first load of a split chunk.
func TestWithRowSplitRejectsBadArguments(t *testing.T) {
	decodeRange := func([]byte, int, int) ([][]any, error) { return nil, nil }

	for name, opt := range map[string]func(){
		"nil decoder":  func() { WithRowSplit(7, nil) },
		"zero maxRows": func() { WithRowSplit(0, decodeRange) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: WithRowSplit did not panic", name)
				}
			}()

			opt()
		}()
	}
}

func TestSpillStoreRejectsBadBlob(t *testing.T) {
	s, err := NewSpillStore(t.TempDir(), jsonDecode)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Append(nil, []byte("{nope")); err == nil {
		t.Fatal("expected decode error")
	}

	if s.Bytes() != 0 {
		t.Error("bad blob must not be written")
	}
}

func TestSpillStoreLineCounter(t *testing.T) {
	fields := []Field{{Name: "id", Type: TypeInt64}, {Name: "tags", Type: TypeString, Repeated: true}}
	blob := []byte(`[[1, ["a","b","c"]], [2, []]]`)

	decodes := 0
	decode := func(data []byte) ([][]any, error) {
		decodes++

		return jsonDecode(data)
	}

	counter := func(data []byte) ([]int, error) {
		rows, err := jsonDecode(data)
		if err != nil {
			return nil, err
		}

		return LineCounts(fields, rows), nil
	}

	s, err := NewSpillStore(t.TempDir(), decode, WithLineCounter(counter))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	g := NewGrid(fields, s)
	if err := AppendSpilled(g, s, blob); err != nil {
		t.Fatal(err)
	}

	if decodes != 0 {
		t.Fatalf("Append decoded %d times with a line counter", decodes)
	}

	if rows, lines, _ := g.Size(); rows != 2 || lines != 4 {
		t.Fatalf("size = %d rows / %d lines", rows, lines)
	}

	if c, _, err := g.Cell(2, 1); err != nil || c.V != "c" || decodes != 1 {
		t.Fatalf("cell(2,1) = %+v %v after %d decodes", c, err, decodes)
	}

	if _, err := s.Append(fields, []byte("{nope")); err == nil || s.Bytes() != int64(len(blob)) {
		t.Fatalf("bad blob: err %v, spill size %d", err, s.Bytes())
	}
}
