package app

import (
	"fmt"
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// TestFakeStorageMatchesREST loads the same fake query over the Storage
// Read path and over REST: both must render the same lines.
func TestFakeStorageMatchesREST(t *testing.T) {
	const rows, batch = 20_000, 3_000 // a partial last batch, too

	fs, err := NewFakeStorage(t.TempDir(), rows, batch)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	be := &FakeBackend{StorageResults: true}
	rn := NewRunner(RunnerOptions{
		Backend: be, Metadata: be, Storage: fs.Opener(), Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	sql := "SELECT order_id, created_at, customer, items, total FROM %s LIMIT %d"
	st := rn.Start(bq.QueryRequest{SQL: fmt.Sprintf(sql, "orders_storage", rows)})
	rest := rn.Start(bq.QueryRequest{SQL: fmt.Sprintf(sql, "orders", rows)})

	ss, rs := wait(t, st), wait(t, rest)
	if ss.Source != "storage" || rs.Source != "rest" {
		t.Fatalf("sources = %q, %q", ss.Source, rs.Source)
	}

	if n := fetchAll(t, st); n != rows {
		t.Fatalf("storage rows = %d", n)
	}

	if n := fetchAll(t, rest); n != rows {
		t.Fatalf("rest rows = %d", n)
	}

	sg, rg := st.Snapshot().Grid, rest.Snapshot().Grid
	_, slines, _ := sg.Size()
	_, rlines, _ := rg.Size()

	if slines != rlines {
		t.Fatalf("lines: storage %d, rest %d", slines, rlines)
	}

	for _, row := range []int64{0, 1, 2, rows / 2, rows/2 + 1, rows - 1} {
		first, _ := rg.FirstLine(row)
		sfirst, _ := sg.FirstLine(row)

		if first != sfirst {
			t.Fatalf("row %d starts at line %d (storage) vs %d (rest)", row, sfirst, first)
		}

		for line := first; line < first+4 && line < rlines; line++ {
			sc, _, serr := sg.LineCells(line, nil)
			rc, _, rerr := rg.LineCells(line, nil)

			if serr != nil || rerr != nil {
				t.Fatalf("line %d: %v / %v", line, serr, rerr)
			}

			if st, rt := texts(sg.Columns(), sc), texts(rg.Columns(), rc); !slices.Equal(st, rt) {
				t.Errorf("line %d:\n storage %q\n rest    %q", line, st, rt)
			}
		}
	}

	s := fs.Stats()
	if s.Sessions != 1 || s.Batches != 7 || s.LineCounts != 7 {
		t.Errorf("stats = %+v, want 1 session, 7 batches counted at ingest", s)
	}
}

// texts renders cells as the grid shows them, with their kind.
func texts(cols []results.Column, cells []results.Cell) []string {
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = fmt.Sprintf("%d:%s", c.Kind, results.FormatCell(cols[i].Type, c.V))
	}

	return out
}
