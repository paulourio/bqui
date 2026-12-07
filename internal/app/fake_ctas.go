package app

import (
	"context"
	"fmt"
	"strconv"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// fakeCTASRows is how many fake orders a table a fake CTAS created holds
// when its SELECT has no LIMIT.
const fakeCTASRows = 12

// noteCTAS records a table a fake CREATE TABLE … AS SELECT created: n
// fake orders (the SELECT's LIMIT, else fakeCTASRows).
func (f *FakeBackend) noteCTAS(ref bq.TableRef, sql string) {
	n := fakeCTASRows
	if m := fakeLimit.FindStringSubmatch(sql); m != nil {
		n, _ = strconv.Atoi(m[1])
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.ctas == nil {
		f.ctas = map[bq.TableRef]int{}
	}

	if _, ok := f.ctas[ref]; !ok && len(f.ctas) >= fakeMaxCreated {
		return // the fake keeps a bounded set, as it does its created tables
	}

	f.ctas[ref] = min(n, fakeMaxRows)
}

// dropCTAS marks a created table dropped: it reads as not found.
func (f *FakeBackend) dropCTAS(ref bq.TableRef) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if _, ok := f.ctas[ref]; ok {
		f.ctas[ref] = -1
	}
}

// CTASReads counts the reads of tables fake CTAS statements created:
// their metadata and their rows (smoke checks).
func (f *FakeBackend) CTASReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.ctasReads
}

// ctasTable is a created table's metadata: ok is false for any other
// table; a dropped one is not found. Each call on a created table counts
// as a read (CTASReads).
func (f *FakeBackend) ctasTable(ref bq.TableRef) (*bigquery.Table, bool, error) {
	f.mu.Lock()
	n, ok := f.ctas[ref]

	if ok {
		f.ctasReads++
	}
	f.mu.Unlock()

	switch {
	case !ok:
		return nil, false, nil
	case n < 0:
		return nil, true, fmt.Errorf("%w: table %s", ErrFakeNotFound, ref)
	}

	return &bigquery.Table{
		TableReference: restTable(ref), Type: "TABLE", Schema: FakeOrdersSchema(),
		NumRows: uint64(n), NumBytes: int64(n) * fakeBytesPerRow,
	}, true, nil
}

// ListRowsRaw pages a created table's fake orders as tabledata.list
// does; any other table is not found.
func (f *FakeBackend) ListRowsRaw(ctx context.Context, ref bq.TableRef, pageToken string, maxRows int64) (*bq.RawPage, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}

	t, ok, err := f.ctasTable(ref)

	switch {
	case err != nil:
		return nil, err
	case !ok:
		return nil, fmt.Errorf("%w: table %s", ErrFakeNotFound, ref)
	}

	total := int(t.NumRows) //nolint:gosec // bounded by fakeMaxRows

	start := 0
	if pageToken != "" {
		if start, err = strconv.Atoi(pageToken); err != nil {
			return nil, fmt.Errorf("fake: bad page token %q", pageToken)
		}
	}

	end := min(total, start+int(max(maxRows, 1)))
	page := &bq.RawPage{
		Schema: FakeOrdersSchema(), Rows: appendFakeOrdersJSON(make([]byte, 0, fakeRowJSONBytes*(end-start)+2), start, end-start, false),
		TotalRows: t.NumRows, JobComplete: true,
	}

	if end < total {
		page.PageToken = strconv.Itoa(end)
	}

	return page, nil
}
