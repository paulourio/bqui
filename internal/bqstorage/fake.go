package bqstorage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"

	"cloud.google.com/go/bigquery/storage/apiv1/storagepb"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const (
	// fakeBuffer is the in-memory connection's buffer size.
	fakeBuffer = 1 << 20
	// fakeStream suffixes a table path to name its only stream.
	fakeStream = "/streams/0"
)

// FakeTable is a table served by a Fake: its serialized Arrow schema
// message (EncodeSchema) and its batches in order.
type FakeTable struct {
	Schema []byte
	// BatchRows is the row count of each batch.
	BatchRows []int64
	// Batch returns serialized batch i (EncodeBatch).
	Batch func(i int) ([]byte, error)
}

// FakeStats counts what a Fake served.
type FakeStats struct {
	Sessions, Batches, Bytes int64
}

// Fake is an in-process BigQuery Storage Read server on an in-memory
// connection (no network): each table is one stream, so rows arrive in
// table order. Profiles and tests read fixture results through the real
// Client with it.
type Fake struct {
	storagepb.UnimplementedBigQueryReadServer

	tables func(Table) (FakeTable, bool)
	srv    *grpc.Server
	lis    *bufconn.Listener

	sessions, batches, bytes atomic.Int64
}

// NewFake starts a Fake serving the tables that lookup returns and
// returns it with a Client connected to it. Close the client, then the
// Fake.
func NewFake(lookup func(Table) (FakeTable, bool)) (*Fake, *Client, error) {
	f := &Fake{tables: lookup, srv: grpc.NewServer(), lis: bufconn.Listen(fakeBuffer)}

	storagepb.RegisterBigQueryReadServer(f.srv, f)

	go func() { _ = f.srv.Serve(f.lis) }()

	conn, err := grpc.NewClient("passthrough:///bqstorage-fake",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return f.lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		f.Close()

		return nil, nil, fmt.Errorf("bqstorage: fake client: %w", err)
	}

	c, err := New(context.Background(), option.WithGRPCConn(conn))
	if err != nil {
		f.Close()

		return nil, nil, err
	}

	return f, c, nil
}

// Close stops the server.
func (f *Fake) Close() { f.srv.Stop() }

// Stats returns what the Fake served so far.
func (f *Fake) Stats() FakeStats {
	return FakeStats{Sessions: f.sessions.Load(), Batches: f.batches.Load(), Bytes: f.bytes.Load()}
}

// table looks up a table by its resource path.
func (f *Fake) table(path string) (FakeTable, bool) {
	p := strings.Split(path, "/")
	if len(p) != 6 || p[0] != "projects" || p[2] != "datasets" || p[4] != "tables" {
		return FakeTable{}, false
	}

	return f.tables(Table{Project: p[1], Dataset: p[3], Table: p[5]})
}

// CreateReadSession implements storagepb.BigQueryReadServer.
func (f *Fake) CreateReadSession(_ context.Context, req *storagepb.CreateReadSessionRequest) (*storagepb.ReadSession, error) {
	path := req.GetReadSession().GetTable()

	t, ok := f.table(path)
	if !ok {
		return nil, status.Errorf(codes.NotFound, "fake: no table %s", path)
	}

	var rows int64
	for _, n := range t.BatchRows {
		rows += n
	}

	f.sessions.Add(1)

	rs := &storagepb.ReadSession{
		Name:              path + "/sessions/fake",
		Table:             path,
		DataFormat:        storagepb.DataFormat_ARROW,
		EstimatedRowCount: rows,
		Schema:            &storagepb.ReadSession_ArrowSchema{ArrowSchema: &storagepb.ArrowSchema{SerializedSchema: t.Schema}},
	}

	if rows > 0 {
		rs.Streams = []*storagepb.ReadStream{{Name: path + fakeStream}}
	}

	return rs, nil
}

// ReadRows implements storagepb.BigQueryReadServer. A resumed read must
// start at a batch boundary.
func (f *Fake) ReadRows(req *storagepb.ReadRowsRequest, srv storagepb.BigQueryRead_ReadRowsServer) error {
	path := strings.TrimSuffix(req.GetReadStream(), fakeStream)

	t, ok := f.table(path)
	if !ok {
		return status.Errorf(codes.NotFound, "fake: no stream %s", req.GetReadStream())
	}

	first, at := 0, int64(0)
	for first < len(t.BatchRows) && at < req.GetOffset() {
		at += t.BatchRows[first]
		first++
	}

	if at != req.GetOffset() {
		return status.Errorf(codes.InvalidArgument, "fake: offset %d is not at a batch boundary", req.GetOffset())
	}

	for i := first; i < len(t.BatchRows); i++ {
		data, err := t.Batch(i)
		if err != nil {
			return status.Errorf(codes.Internal, "fake: batch %d: %v", i, err)
		}

		err = srv.Send(&storagepb.ReadRowsResponse{
			RowCount: t.BatchRows[i],
			Rows:     &storagepb.ReadRowsResponse_ArrowRecordBatch{ArrowRecordBatch: &storagepb.ArrowRecordBatch{SerializedRecordBatch: data}},
		})
		if err != nil {
			return err
		}

		f.batches.Add(1)
		f.bytes.Add(int64(len(data)))
	}

	return nil
}

// arrowEOS is the end-of-stream marker an IPC writer appends on Close.
const arrowEOS = 8

// EncodeSchema returns schema as BigQuery sends it: the IPC schema
// message without the end-of-stream marker.
func EncodeSchema(schema *arrow.Schema) ([]byte, error) {
	var buf bytes.Buffer

	w := ipc.NewWriter(&buf, ipc.WithSchema(schema), ipc.WithAllocator(memory.NewGoAllocator()))
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("bqstorage: encode schema: %w", err)
	}

	return bytes.Clone(buf.Bytes()[:buf.Len()-arrowEOS]), nil
}

var errSchemaPrefix = errors.New("bqstorage: batch does not start with the schema message")

// EncodeBatch returns rec as BigQuery sends it: one LZ4-compressed IPC
// record batch message, without the schema message (EncodeSchema) that
// precedes it in a stream.
func EncodeBatch(schemaMsg []byte, rec arrow.RecordBatch) ([]byte, error) {
	var buf bytes.Buffer

	w := ipc.NewWriter(&buf, ipc.WithSchema(rec.Schema()), ipc.WithAllocator(memory.NewGoAllocator()), ipc.WithLZ4())
	if err := w.Write(rec); err != nil {
		return nil, fmt.Errorf("bqstorage: encode batch: %w", err)
	}

	if !bytes.HasPrefix(buf.Bytes(), schemaMsg) {
		return nil, errSchemaPrefix
	}

	return bytes.Clone(buf.Bytes()[len(schemaMsg):]), nil
}
