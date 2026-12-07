package app

import (
	"context"
	"sync/atomic"
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// countingTables counts every table read: metadata, tabledata.list and
// Storage Read sessions.
type countingTables struct {
	*FakeBackend

	reads atomic.Int64
}

func (c *countingTables) GetTable(ctx context.Context, ref bq.TableRef) (*bigquery.Table, error) {
	c.reads.Add(1)

	return c.FakeBackend.GetTable(ctx, ref)
}

func (c *countingTables) ListRowsRaw(ctx context.Context, ref bq.TableRef, token string, maxRows int64) (*bq.RawPage, error) {
	c.reads.Add(1)

	return c.FakeBackend.ListRowsRaw(ctx, ref, token, maxRows)
}

// Only a CTAS reads a table for its results: a plain CREATE TABLE, DROP,
// ALTER and DML show their summary alone, run and reopened, and read no
// table at all (the control: a CTAS reads its created table).
func TestStatementsReadNoTable(t *testing.T) {
	for _, storage := range []bool{false, true} {
		be := &countingTables{FakeBackend: &FakeBackend{}}
		opts := RunnerOptions{Backend: be, Metadata: be, Jobs: be, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()}

		if storage {
			opts.Storage = func(context.Context, bq.TableRef) (StorageSession, error) {
				be.reads.Add(1)

				return fakeStorage{rows: 10, perBlob: 10}, nil
			}
		}

		rn := NewRunner(opts)

		for _, sql := range []string{
			"CREATE TABLE `bqui-demo.analytics.plain_2026` (x INT64)",
			"ALTER TABLE `bqui-demo.analytics.plain_2026` ADD COLUMN y INT64",
			"DROP TABLE `bqui-demo.analytics.plain_2026`",
			"INSERT INTO analytics.users SELECT 1",
			"MERGE analytics.users t USING s ON FALSE WHEN NOT MATCHED THEN INSERT ROW",
		} {
			at := be.reads.Load()

			run := wait(t, rn.Start(bq.QueryRequest{SQL: sql}))
			if run.Job == nil {
				t.Fatalf("%s: no job", sql)
			}

			reopened := wait(t, rn.OpenJob(*run.Job))

			if n := be.reads.Load() - at; n != 0 || run.Grid != nil || reopened.Grid != nil || reopened.Summary == nil {
				t.Errorf("storage %v, %s: %d table reads, grid %v/%v, summary %v", storage, sql, n,
					run.Grid != nil, reopened.Grid != nil, reopened.Summary != nil)
			}
		}

		at := be.reads.Load()
		wait(t, rn.Start(bq.QueryRequest{SQL: "CREATE TABLE `bqui-demo.analytics.ctas_2026` AS SELECT 1 AS x"}))

		if be.reads.Load() == at {
			t.Errorf("storage %v: the CTAS control read no table", storage)
		}
	}
}
