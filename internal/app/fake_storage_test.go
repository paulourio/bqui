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

	// Every line, so a value that only some rows hold cannot differ unseen.
	var differ int

	for line := range rlines {
		sc, _, serr := sg.LineCells(line, nil)
		rc, _, rerr := rg.LineCells(line, nil)

		if serr != nil || rerr != nil {
			t.Fatalf("line %d: %v / %v", line, serr, rerr)
		}

		if st, rt := texts(sg.Columns(), sc), texts(rg.Columns(), rc); !slices.Equal(st, rt) {
			if differ++; differ <= 3 {
				t.Errorf("line %d:\n storage %q\n rest    %q", line, st, rt)
			}
		}
	}

	if differ > 0 {
		t.Errorf("%d of %d lines differ", differ, rlines)
	}

	// Control: the fixture keeps a NUMERIC whose fraction ends in zero
	// (row 10's first item costs 10.10), which BigQuery sends as "10.1".
	price := slices.IndexFunc(rg.Columns(), func(c results.Column) bool { return c.Name == "items.price" })
	if price < 0 {
		t.Fatal("no items.price column")
	}

	first, _ := rg.FirstLine(10)

	for _, g := range []*results.Grid{sg, rg} {
		cells, _, err := g.LineCells(first, nil)
		if err != nil {
			t.Fatalf("row 10: %v", err)
		}

		if got := results.FormatCell(g.Columns()[price].Type, cells[price].V); got != "10.1" {
			t.Errorf("row 10 first price = %q, want \"10.1\"", got)
		}
	}

	s := fs.Stats()
	if s.Sessions != 1 || s.Batches != 7 || s.LineCounts != 7 {
		t.Errorf("stats = %+v, want 1 session, 7 batches counted at ingest", s)
	}
}

// TestFakeNumericText pins the REST text of fake prices, including a zero
// fraction, which the fixture rows never hold (orders whose id%100 is 0
// have no items).
func TestFakeNumericText(t *testing.T) {
	for cents, want := range map[int64]string{
		0: "0", 5: "0.05", 1000: "10", 1001: "10.01", 1010: "10.1", 1099: "10.99", 1300: "13",
		-5: "-0.05", -1000: "-10", -1010: "-10.1", -1999: "-19.99",
	} {
		if got := fakeNumericText(cents); got != want {
			t.Errorf("fakeNumericText(%d) = %q, want %q", cents, got, want)
		}
	}
}

// TestFakeStorageCountsRecordDecodes reads every row of two 50k-row
// batches: each chunk load is one batch decode, of either kind, so the
// profile's decode count matches the grid's chunk loads.
func TestFakeStorageCountsRecordDecodes(t *testing.T) {
	const rows, batch = 100_000, 50_000

	fs, err := NewFakeStorage(t.TempDir(), rows, batch)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	be := &FakeBackend{StorageResults: true}
	rn := NewRunner(RunnerOptions{
		Backend: be, Metadata: be, Storage: fs.Opener(), Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	r := rn.Start(bq.QueryRequest{SQL: fmt.Sprintf("SELECT order_id, created_at, customer, items, total FROM orders_storage LIMIT %d", rows)})
	t.Cleanup(r.Close)

	if s := wait(t, r); s.Source != "storage" {
		t.Fatalf("source = %q (%v)", s.Source, s.Err)
	}

	if n := fetchAll(t, r); n != rows {
		t.Fatalf("rows = %d", n)
	}

	g := r.Snapshot().Grid
	s0, l0 := fs.Stats(), g.ChunkLoads()

	for row := range int64(rows) {
		if _, err := g.Row(row); err != nil {
			t.Fatal(err)
		}
	}

	s := fs.Stats()
	decodes := s.DecodeRows - s0.DecodeRows + s.DecodeRecords - s0.DecodeRecords
	loads := g.ChunkLoads() - l0

	// Each 50k-row batch is one record chunk, decoded once.
	if decodes != loads || loads != 2 {
		t.Fatalf("decodes = %d (rows %d, records %d), chunk loads = %d; want 2 of each",
			decodes, s.DecodeRows-s0.DecodeRows, s.DecodeRecords-s0.DecodeRecords, loads)
	}
}

type storagePreviewMeta struct{ Backend }

// TestFakeStorageServesUsersPreview verifies that FakeStorage serves
// FakeProject.analytics.users through PreviewTable when StorageResults is on
// (used by select-scroll in profile mode).
func TestFakeStorageServesUsersPreview(t *testing.T) {
	fs, err := NewFakeStorage(t.TempDir(), 2_000, 500)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = fs.Close() })

	be := &FakeBackend{StorageResults: true}
	rn := NewRunner(RunnerOptions{
		Backend: be, Metadata: storagePreviewMeta{be}, Storage: fs.Opener(), Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})
	rn.SetPreviewRows(results.MaxPreviewRows)

	ref := bq.TableRef{Project: FakeProject, Dataset: fakeUsersDataset, Table: fakeUsersTable}
	r := rn.PreviewTable(ref, nil)
	t.Cleanup(r.Close)

	s := wait(t, r)
	if s.Err != nil || s.Source != "storage" {
		t.Fatalf("source = %q, err = %v", s.Source, s.Err)
	}

	if s.Grid == nil {
		t.Fatal("preview grid is nil")
	}

	rows, _, _ := s.Grid.Size()
	if rows != PreviewWindow || !s.More {
		t.Fatalf("rows = %d (more %v), want %d with more=true", rows, s.More, PreviewWindow)
	}

	cols := s.Grid.Columns()
	if len(cols) != 4 || cols[0].Name != "id" || cols[1].Name != "created_at" || cols[2].Name != "payload" || cols[3].Name != "account_id" {
		t.Fatalf("columns = %+v", cols)
	}

	row0, err := s.Grid.Row(0)
	if err != nil {
		t.Fatalf("row 0: %v", err)
	}

	if row0[0] != int64(1) || row0[3] != nil {
		t.Errorf("row 0 = %#v, want id=1 and nil account_id", row0)
	}

	lastRow, err := s.Grid.Row(rows - 1)
	if err != nil {
		t.Fatalf("last row: %v", err)
	}

	if lastRow[0] != rows {
		t.Errorf("last row id = %#v, want %d", lastRow[0], rows)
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
