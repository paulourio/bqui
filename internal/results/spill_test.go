package results

import (
	"encoding/json"
	"errors"
	"os"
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
