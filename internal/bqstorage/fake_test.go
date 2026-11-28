package bqstorage

import (
	"context"
	"slices"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func newTestFake(t *testing.T, batches int) (*Fake, *Client, Table) {
	t.Helper()

	schema, err := EncodeSchema(testSchema)
	if err != nil {
		t.Fatal(err)
	}

	mem := memory.NewGoAllocator()
	data := make([][]byte, batches)
	rows := make([]int64, batches)

	for i := range batches {
		rec := makeBatch(mem, int64(i*rowsPerBatch))
		data[i], err = EncodeBatch(schema, rec)
		rows[i] = rec.NumRows()

		rec.Release()

		if err != nil {
			t.Fatal(err)
		}
	}

	table := Table{"p", "d", "t"}

	f, c, err := NewFake(func(t Table) (FakeTable, bool) {
		return FakeTable{Schema: schema, BatchRows: rows, Batch: func(i int) ([]byte, error) { return data[i], nil }}, t == table
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(); f.Close() })

	return f, c, table
}

func TestFakeServesOneOrderedStream(t *testing.T) {
	f, c, table := newTestFake(t, 3)

	mem := memory.NewCheckedAllocator(memory.NewGoAllocator())
	defer mem.AssertSize(t, 0)

	sess, err := c.Open(context.Background(), table, ReadOptions{Allocator: mem})
	if err != nil {
		t.Fatal(err)
	}

	if sess.Streams() != 1 || sess.EstimatedRows() != 3*rowsPerBatch || !sess.Schema().Equal(testSchema) {
		t.Fatalf("streams=%d rows=%d schema=%v", sess.Streams(), sess.EstimatedRows(), sess.Schema())
	}

	var ids []int64

	for b, err := range sess.Batches(context.Background()) {
		if err != nil {
			t.Fatal(err)
		}

		col := b.Record.Column(0).(*array.Int64)
		for i := range col.Len() {
			ids = append(ids, col.Value(i))
		}

		b.Record.Release()
	}

	want := make([]int64, 3*rowsPerBatch)
	for i := range want {
		want[i] = int64(i)
	}

	if !slices.Equal(ids, want) {
		t.Fatalf("ids = %v, want %v in order", ids, want)
	}

	if s := f.Stats(); s.Sessions != 1 || s.Batches != 3 || s.Bytes <= 0 {
		t.Errorf("stats = %+v", s)
	}

	if _, err := c.Open(context.Background(), Table{"p", "d", "missing"}, ReadOptions{}); err == nil {
		t.Error("opened a table the fake does not serve")
	}
}

func TestFakeResumesAtBatchBoundaries(t *testing.T) {
	_, c, table := newTestFake(t, 3)

	sess, err := c.Open(context.Background(), table, ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}

	out := make(chan item, 8)
	name := sess.pb.GetStreams()[0].GetName()

	n, err := sess.readFrom(context.Background(), 0, name, rowsPerBatch, false, out)
	if err != nil || n != 2*rowsPerBatch {
		t.Fatalf("resume at row %d read %d rows: %v", rowsPerBatch, n, err)
	}

	if len(out) != 2 {
		t.Errorf("%d batches after resuming, want 2", len(out))
	}

	if _, err := sess.readFrom(context.Background(), 0, name, 1, false, out); err == nil {
		t.Error("an offset inside a batch must fail")
	}
}
