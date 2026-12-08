package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

// FakeStorageDataset holds the result tables of fake queries that read
// "orders_storage" when FakeBackend.StorageResults is set; table
// "orders_<n>" holds the first n fake orders.
const FakeStorageDataset = "_storage"

const (
	fakeStorageTable = "orders_"
	fakeUsersDataset = "analytics"
	fakeUsersTable   = "users"
	fakeUsersRows    = 1234 // matches syntheticTable NumRows (>= PreviewWindow)
)

// fakeUsersArrowSchema matches FakeBackend.GetTable's schema for
// bqui-demo.analytics.users (internal/app/fake.go).
func fakeUsersArrowSchema() *arrow.Schema {
	return arrow.NewSchema([]arrow.Field{
		{Name: "id", Type: arrow.PrimitiveTypes.Int64},
		{Name: "created_at", Type: &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}, Nullable: true},
		{Name: "payload", Type: arrow.BinaryTypes.String, Nullable: true},
		{Name: "account_id", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
	}, nil)
}

// fakeUsersBatch encodes deterministic synthetic users [start, start+n)
// as an Arrow record matching fakeUsersArrowSchema.
func fakeUsersBatch(sc *arrow.Schema, start, n int) (arrow.RecordBatch, error) {
	bld := array.NewRecordBuilder(memory.DefaultAllocator, sc)
	defer bld.Release()

	ids, ok1 := bld.Field(0).(*array.Int64Builder)
	ts, ok2 := bld.Field(1).(*array.TimestampBuilder)
	payload, ok3 := bld.Field(2).(*array.StringBuilder)
	acct, ok4 := bld.Field(3).(*array.Int64Builder)

	if !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, errBuilder
	}

	plans := []string{"free", "pro", "team"}

	for offset := range n {
		id := start + offset
		ids.Append(int64(id + 1))
		ts.Append(arrow.Timestamp(int64(1_704_067_200_000_000) + int64(id)*60_000_000))
		payload.Append(fmt.Sprintf(`{"user":%d,"plan":%q}`, id+1, plans[id%len(plans)]))

		if id%5 == 0 {
			acct.AppendNull()
		} else {
			acct.Append(int64(100 + id%50))
		}
	}

	return bld.NewRecordBatch(), nil
}

// FakeOrdersArrowSchema is FakeOrdersSchema as the Storage Read API sends
// it in Arrow.
func FakeOrdersArrowSchema() *arrow.Schema {
	item := arrow.StructOf(
		arrow.Field{Name: "sku", Type: arrow.BinaryTypes.String, Nullable: true},
		arrow.Field{Name: "qty", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		arrow.Field{Name: "price", Type: &arrow.Decimal128Type{Precision: 38, Scale: 9}, Nullable: true},
		arrow.Field{Name: "tags", Type: arrow.ListOf(arrow.BinaryTypes.String)},
	)

	return arrow.NewSchema([]arrow.Field{
		{Name: "order_id", Type: arrow.PrimitiveTypes.Int64},
		{Name: "created_at", Type: &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}, Nullable: true},
		{Name: "customer", Type: arrow.StructOf(
			arrow.Field{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
			arrow.Field{Name: "tier", Type: arrow.BinaryTypes.String, Nullable: true},
		), Nullable: true},
		{Name: "items", Type: arrow.ListOf(item)},
		{Name: "total", Type: arrow.PrimitiveTypes.Float64, Nullable: true},
	}, nil)
}

var errBuilder = errors.New("fake storage: unexpected Arrow builder")

// fakeOrdersBatch encodes fake orders [start, start+n) as an Arrow record,
// the same values fakeOrderRows returns over REST.
func fakeOrdersBatch(sc *arrow.Schema, start, n int) (arrow.RecordBatch, error) {
	ids := make([]int, n)
	for i := range ids {
		ids[i] = start + i
	}

	return fakeOrdersBatchIDs(sc, ids)
}

// fakeOrdersBatchIDs builds the fake orders with the given 0-based ids,
// in that order.
func fakeOrdersBatchIDs(sc *arrow.Schema, order []int) (arrow.RecordBatch, error) {
	bld := array.NewRecordBuilder(memory.DefaultAllocator, sc)
	defer bld.Release()

	if err := fillFakeOrdersBuilder(bld, order); err != nil {
		return nil, err
	}

	return bld.NewRecordBatch(), nil
}

func fillFakeOrdersBuilder(bld *array.RecordBuilder, order []int) error {
	ids, ok1 := bld.Field(0).(*array.Int64Builder)
	ts, ok2 := bld.Field(1).(*array.TimestampBuilder)
	cust, ok3 := bld.Field(2).(*array.StructBuilder)
	items, ok4 := bld.Field(3).(*array.ListBuilder)
	total, ok5 := bld.Field(4).(*array.Float64Builder)

	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 {
		return errBuilder
	}

	name, ok1 := cust.FieldBuilder(0).(*array.StringBuilder)
	tier, ok2 := cust.FieldBuilder(1).(*array.StringBuilder)
	it, ok3 := items.ValueBuilder().(*array.StructBuilder)

	if !ok1 || !ok2 || !ok3 {
		return errBuilder
	}

	sku, ok1 := it.FieldBuilder(0).(*array.StringBuilder)
	qty, ok2 := it.FieldBuilder(1).(*array.Int64Builder)
	price, ok3 := it.FieldBuilder(2).(*array.Decimal128Builder)
	tags, ok4 := it.FieldBuilder(3).(*array.ListBuilder)

	if !ok1 || !ok2 || !ok3 || !ok4 {
		return errBuilder
	}

	tag, ok := tags.ValueBuilder().(*array.StringBuilder)
	if !ok {
		return errBuilder
	}

	names := []string{"Ana", "Bruno", "Carla", "Diego", "Elisa"}
	tiers := []string{"gold", "silver", ""}
	skus := []string{"A-1", "B-7", "C-3", "D-9"}

	for _, id := range order {
		ids.Append(int64(id + 1))
		ts.Append(arrow.Timestamp(int64(1_704_067_200_000_000) + int64(id)*3_600_000_000))
		cust.Append(true)
		name.Append(names[id%len(names)])

		if t := tiers[id%len(tiers)]; t == "" {
			tier.AppendNull()
		} else {
			tier.Append(t)
		}

		items.Append(true)

		for k := range id % 4 {
			it.Append(true)
			sku.Append(skus[(id+k)%len(skus)])
			qty.Append(int64(k + 1))
			price.Append(decimal128.FromI64(fakePriceCents(id, k) * 10_000_000)) // scale 9
			tags.Append(true)

			for t := range (id + k) % 3 {
				tag.Append("tag" + strconv.Itoa(t))
			}
		}

		total.Append(float64(id%1000) * 1.25)
	}

	return nil
}

// FakeStorageStats counts what the fake Storage Read path did.
type FakeStorageStats struct {
	bqstorage.FakeStats
	// DecodeRows counts batch decodes into rows (grid chunk cache misses);
	// DecodeRecords counts batch decodes into Arrow records (split chunk
	// misses and exports); LineCounts counts line counts read at ingest.
	DecodeRows, DecodeRecords, LineCounts int64
}

// FakeStorage serves fake query results through an in-process Storage
// Read server. The batches are encoded once into a file in dir and read
// back per request, so they stay out of the Go heap.
type FakeStorage struct {
	fake   *bqstorage.Fake
	client *bqstorage.Client
	file   *os.File

	schema      []byte
	usersSchema []byte
	batchRows   int
	maxRows     int
	offsets     []int64 // batch i is file[offsets[i]:offsets[i+1]]
	decodeRows  atomic.Int64
	decodeRecs  atomic.Int64
	lineCounts  atomic.Int64
}

// NewFakeStorage encodes rows fake orders in batches of batchRows into a
// file in dir and starts the server. Close removes the file.
func NewFakeStorage(dir string, rows, batchRows int) (*FakeStorage, error) {
	sc := FakeOrdersArrowSchema()

	schema, err := bqstorage.EncodeSchema(sc)
	if err != nil {
		return nil, err
	}

	usersSchema, err := bqstorage.EncodeSchema(fakeUsersArrowSchema())
	if err != nil {
		return nil, err
	}

	f, err := os.CreateTemp(dir, "bqui-fake-storage-*.arrow")
	if err != nil {
		return nil, fmt.Errorf("fake storage: %w", err)
	}

	s := &FakeStorage{file: f, schema: schema, usersSchema: usersSchema, batchRows: batchRows, maxRows: rows, offsets: []int64{0}}

	for start := 0; start < rows; start += batchRows {
		data, eerr := encodeOrders(sc, schema, start, min(batchRows, rows-start))
		if eerr == nil {
			_, eerr = f.Write(data)
		}

		if eerr != nil {
			_ = s.Close()

			return nil, fmt.Errorf("fake storage: %w", eerr)
		}

		s.offsets = append(s.offsets, s.offsets[len(s.offsets)-1]+int64(len(data)))
	}

	s.fake, s.client, err = bqstorage.NewFake(s.table)
	if err != nil {
		_ = s.Close()

		return nil, err
	}

	return s, nil
}

func encodeOrders(sc *arrow.Schema, schemaMsg []byte, start, n int) ([]byte, error) {
	rec, err := fakeOrdersBatch(sc, start, n)
	if err != nil {
		return nil, err
	}
	defer rec.Release()

	return bqstorage.EncodeBatch(schemaMsg, rec)
}

// table serves orders_<n>: the first n orders, the last batch encoded on
// demand when n is not a multiple of the batch size;
// orders_<n>_by_<column>_<asc|desc>, the same orders sorted (a server
// sort's result table); derived-column tables with __drv_ suffixes; and
// analytics.users for profile table previews.
func (s *FakeStorage) table(t bqstorage.Table) (bqstorage.FakeTable, bool) {
	if t.Project == FakeProject && t.Dataset == fakeUsersDataset && t.Table == fakeUsersTable {
		return s.usersTable()
	}

	if t.Project != FakeProject || t.Dataset != FakeStorageDataset {
		return bqstorage.FakeTable{}, false
	}

	n, sortCol, sortDesc, steps, ok := parseFakeStorageTable(t.Table)
	if !ok || n < 0 || n > s.maxRows {
		return bqstorage.FakeTable{}, false
	}

	if len(steps) > 0 {
		return s.derivedTable(n, sortCol, sortDesc, steps)
	}

	if sortCol != "" {
		dir := "asc"
		if sortDesc {
			dir = "desc"
		}

		return s.sortedTable(n, sortCol+"_"+dir)
	}

	full, rest := n/s.batchRows, n%s.batchRows
	rows := make([]int64, full, full+1)

	for i := range rows {
		rows[i] = int64(s.batchRows)
	}

	if rest > 0 {
		rows = append(rows, int64(rest))
	}

	return bqstorage.FakeTable{Schema: s.schema, BatchRows: rows, Batch: func(i int) ([]byte, error) {
		if i == full {
			return encodeOrders(FakeOrdersArrowSchema(), s.schema, i*s.batchRows, rest)
		}

		buf := make([]byte, s.offsets[i+1]-s.offsets[i])
		_, err := s.file.ReadAt(buf, s.offsets[i])

		return buf, err
	}}, true
}

// usersTable serves FakeProject.analytics.users in batches so table
// previews work when StorageResults is enabled (profile mode).
func (s *FakeStorage) usersTable() (bqstorage.FakeTable, bool) {
	step := max(s.batchRows, 1)

	var rows []int64
	for start := 0; start < fakeUsersRows; start += step {
		rows = append(rows, int64(min(step, fakeUsersRows-start)))
	}

	return bqstorage.FakeTable{Schema: s.usersSchema, BatchRows: rows, Batch: func(i int) ([]byte, error) {
		start := i * step
		n := min(step, fakeUsersRows-start)

		rec, err := fakeUsersBatch(fakeUsersArrowSchema(), start, n)
		if err != nil {
			return nil, err
		}
		defer rec.Release()

		return bqstorage.EncodeBatch(s.usersSchema, rec)
	}}, true
}

// sortedTable serves the first n orders sorted by spec ("total_desc",
// "order_id_asc": the direction follows the last underscore).
func (s *FakeStorage) sortedTable(n int, spec string) (bqstorage.FakeTable, bool) {
	col, dir, ok := strings.CutLast(spec, "_")
	if !ok {
		return bqstorage.FakeTable{}, false
	}

	order, ok := FakeSortedOrders(n, col, dir == "desc")
	if !ok {
		return bqstorage.FakeTable{}, false
	}

	var rows []int64
	for start := 0; start < n; start += s.batchRows {
		rows = append(rows, int64(min(s.batchRows, n-start)))
	}

	return bqstorage.FakeTable{Schema: s.schema, BatchRows: rows, Batch: func(i int) ([]byte, error) {
		start := i * s.batchRows

		rec, err := fakeOrdersBatchIDs(FakeOrdersArrowSchema(), order[start:min(n, start+s.batchRows)])
		if err != nil {
			return nil, err
		}
		defer rec.Release()

		return bqstorage.EncodeBatch(s.schema, rec)
	}}, true
}

func (s *FakeStorage) derivedTable(n int, sortCol string, sortDesc bool, steps []fakeDeriveStep) (bqstorage.FakeTable, bool) {
	order, vals, ok := fakeComputeDerived(n, sortCol, sortDesc, steps)
	if !ok {
		return bqstorage.FakeTable{}, false
	}

	base := FakeOrdersArrowSchema()
	fields := append([]arrow.Field(nil), base.Fields()...)
	for _, st := range steps {
		fields = append(fields, arrow.Field{Name: st.Alias, Type: arrow.PrimitiveTypes.Float64, Nullable: true})
	}

	sc := arrow.NewSchema(fields, nil)

	schemaMsg, err := bqstorage.EncodeSchema(sc)
	if err != nil {
		return bqstorage.FakeTable{}, false
	}

	var rows []int64
	for start := 0; start < n; start += s.batchRows {
		rows = append(rows, int64(min(s.batchRows, n-start)))
	}

	return bqstorage.FakeTable{Schema: schemaMsg, BatchRows: rows, Batch: func(i int) ([]byte, error) {
		start := i * s.batchRows
		end := min(n, start+s.batchRows)
		batchOrder := order[start:end]

		bld := array.NewRecordBuilder(memory.DefaultAllocator, sc)
		defer bld.Release()

		if err := fillFakeOrdersBuilder(bld, batchOrder); err != nil {
			return nil, err
		}

		for si, colVals := range vals {
			fb, ok := bld.Field(len(base.Fields()) + si).(*array.Float64Builder)
			if !ok {
				return nil, errBuilder
			}

			for _, id := range batchOrder {
				fb.Append(colVals[id])
			}
		}

		rec := bld.NewRecordBatch()
		defer rec.Release()

		return bqstorage.EncodeBatch(schemaMsg, rec)
	}}, true
}

// FakeSortedOrders orders the 0-based ids of the first n fake orders by
// order_id or total, stable, ascending or descending; ok is false for
// another column.
func FakeSortedOrders(n int, col string, desc bool) ([]int, bool) {
	key := map[string]func(id int) float64{
		"order_id": func(id int) float64 { return float64(id + 1) },
		"total":    func(id int) float64 { return float64(id%1000) * 1.25 },
	}[col]
	if key == nil {
		return nil, false
	}

	ids := make([]int, n)
	for i := range ids {
		ids[i] = i
	}

	slices.SortStableFunc(ids, func(a, b int) int {
		if desc {
			return cmp.Compare(key(b), key(a))
		}

		return cmp.Compare(key(a), key(b))
	})

	return ids, true
}

// Opener returns the StorageOpener for fake results; its sessions count
// decodes and line counts (Stats).
func (s *FakeStorage) Opener() StorageOpener {
	open := NewStorageOpener(s.client, func() string { return FakeProject })

	return func(ctx context.Context, ref bq.TableRef) (StorageSession, error) {
		sess, err := open(ctx, ref)
		if err != nil {
			return nil, err
		}

		return countingSession{StorageSession: sess, s: s}, nil
	}
}

// Stats returns what the fake storage path did so far.
func (s *FakeStorage) Stats() FakeStorageStats {
	return FakeStorageStats{
		FakeStats:     s.fake.Stats(),
		DecodeRows:    s.decodeRows.Load(),
		DecodeRecords: s.decodeRecs.Load(),
		LineCounts:    s.lineCounts.Load(),
	}
}

// Close stops the server and removes the batch file.
func (s *FakeStorage) Close() error {
	if s.client != nil {
		_ = s.client.Close()
	}

	if s.fake != nil {
		s.fake.Close()
	}

	err := s.file.Close()
	if rerr := os.Remove(s.file.Name()); err == nil {
		err = rerr
	}

	return err
}

// countingSession counts row and record decodes and line counts of a
// session.
type countingSession struct {
	StorageSession

	s *FakeStorage
}

func (c countingSession) DecodeRows(fields []results.Field, raw []byte) ([][]any, error) {
	c.s.decodeRows.Add(1)

	return c.StorageSession.DecodeRows(fields, raw)
}

func (c countingSession) DecodeRecord(raw []byte) (arrow.RecordBatch, error) {
	c.s.decodeRecs.Add(1)

	return c.StorageSession.DecodeRecord(raw)
}

// LineCounts forwards to the session's line counter: without it the spill
// store would decode every batch at ingest.
func (c countingSession) LineCounts(fields []results.Field, raw []byte) ([]int, error) {
	c.s.lineCounts.Add(1)

	lc, ok := c.StorageSession.(lineCounter)
	if !ok {
		return nil, errNoLineCounter
	}

	return lc.LineCounts(fields, raw)
}

var errNoLineCounter = errors.New("fake storage: session cannot count lines")
