package app

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	"cloud.google.com/go/bigquery/storage/apiv1/storagepb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
	"github.com/paulourio/bqui/internal/results"
)

// schemaOnlyRead is a BigQueryRead server that only opens sessions with a
// fixed Arrow schema: enough to build a real storageSession.
type schemaOnlyRead struct {
	storagepb.UnimplementedBigQueryReadServer

	schema []byte
}

func (f *schemaOnlyRead) CreateReadSession(context.Context, *storagepb.CreateReadSessionRequest) (*storagepb.ReadSession, error) {
	return &storagepb.ReadSession{
		Name:   "projects/p/locations/us/sessions/s1",
		Schema: &storagepb.ReadSession_ArrowSchema{ArrowSchema: &storagepb.ArrowSchema{SerializedSchema: f.schema}},
	}, nil
}

// openFixtureSession opens a session through NewStorageOpener against an
// in-process server serving the orders fixture schema.
func openFixtureSession(t *testing.T, schemaMsg []byte) StorageSession {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	storagepb.RegisterBigQueryReadServer(srv, &schemaOnlyRead{schema: schemaMsg})

	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}

	c, err := bqstorage.New(t.Context(), option.WithGRPCConn(conn))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	sess, err := NewStorageOpener(c, func() string { return "p" })(t.Context(), bq.TableRef{Project: "p", Dataset: "d", Table: "orders"})
	if err != nil {
		t.Fatal(err)
	}

	return sess
}

// TestStorageSessionLineCounts checks the real session's line counter:
// newStorageSpill uses it only through the optional lineCounter
// interface, so a renamed method would silently fall back to decoding.
func TestStorageSessionLineCounts(t *testing.T) {
	_, schemaMsg, raws := storageFixture(t, 3, 500)
	sess := openFixtureSession(t, schemaMsg)
	fields := storageFields()

	lc, ok := sess.(lineCounter)
	if !ok {
		t.Fatalf("%T does not count lines", sess)
	}

	multi := 0

	for i, raw := range raws {
		got, err := lc.LineCounts(fields, raw)
		if err != nil {
			t.Fatal(err)
		}

		rows, err := sess.DecodeRows(fields, raw)
		if err != nil {
			t.Fatal(err)
		}

		if want := results.LineCounts(fields, rows); !slices.Equal(got, want) {
			t.Fatalf("batch %d: LineCounts differs from the decoded rows' counts", i)
		}

		for _, n := range got {
			if n > 1 {
				multi++
			}
		}
	}

	if multi == 0 {
		t.Fatal("no row spans several lines; the fixture lost its repeated fields")
	}

	if _, err := lc.LineCounts(fields, raws[0][:len(raws[0])/2]); err == nil {
		t.Error("a truncated batch gave no error")
	}

	if _, err := lc.LineCounts(fields[:2], raws[0]); !errors.Is(err, results.ErrArrowMismatch) {
		t.Errorf("fewer fields: %v, want ErrArrowMismatch", err)
	}
}
