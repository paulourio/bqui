//go:build live

// Live check of view previews over tables that require a partition
// filter. It creates a scratch dataset in BQUI_LIVE_PROJECT (US, tables
// expiring after a day), previews views of each partitioning kind, and
// drops the dataset. Run with:
//
//	BQUI_LIVE_PROJECT=my-project go test -tags live ./internal/app \
//	  -run TestLivePreviewPartitionFilter -v -count=1

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/catalog"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/bqstorage"
)

const livePartitionDDL = `
CREATE SCHEMA ` + "`%[1]s`" + ` OPTIONS (location = 'US', default_table_expiration_days = 1);

CREATE TABLE ` + "`%[1]s.t_day`" + ` (dt DATE, id INT64)
  PARTITION BY dt OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_day`" + ` VALUES
  ('2026-11-29', 1), ('2026-11-29', 2), ('2026-11-30', 3), ('2026-11-30', 4);

CREATE TABLE ` + "`%[1]s.t_hour`" + ` (ts TIMESTAMP, id INT64)
  PARTITION BY TIMESTAMP_TRUNC(ts, HOUR) OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_hour`" + ` VALUES
  ('2026-11-30 10:15:00', 3), ('2026-11-30 11:45:00', 4), ('2026-11-30 11:50:00', 5);

CREATE TABLE ` + "`%[1]s.t_month`" + ` (dtm DATETIME, id INT64)
  PARTITION BY DATETIME_TRUNC(dtm, MONTH) OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_month`" + ` VALUES ('2026-10-05 08:00:00', 1), ('2026-11-17 09:00:00', 2);

CREATE TABLE ` + "`%[1]s.t_range`" + ` (n INT64, id INT64)
  PARTITION BY RANGE_BUCKET(n, GENERATE_ARRAY(0, 1000, 10)) OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_range`" + ` VALUES (5, 1), (95, 2), (101, 3);

CREATE TABLE ` + "`%[1]s.t_ingest`" + ` (id INT64)
  PARTITION BY _PARTITIONDATE OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_ingest`" + ` (_PARTITIONTIME, id) VALUES (TIMESTAMP '2026-11-30', 1);

CREATE TABLE ` + "`%[1]s.t_plain`" + ` AS SELECT 1 AS id;

CREATE TABLE ` + "`%[1]s.t_wide`" + ` (dt DATE, body STRING)
  PARTITION BY dt OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_wide`" + `
  SELECT DATE '2026-11-30' + MOD(i, 2), REPEAT('x', 4096) FROM UNNEST(GENERATE_ARRAY(1, 20)) AS i;

CREATE VIEW ` + "`%[1]s.v_day`" + ` AS SELECT * FROM ` + "`%[1]s.t_day`" + `;
CREATE VIEW ` + "`%[1]s.v_hour`" + ` AS SELECT * FROM ` + "`%[1]s.t_hour`" + `;
CREATE VIEW ` + "`%[1]s.v_month`" + ` AS SELECT * FROM ` + "`%[1]s.t_month`" + `;
CREATE VIEW ` + "`%[1]s.v_range`" + ` AS SELECT * FROM ` + "`%[1]s.t_range`" + `;
CREATE VIEW ` + "`%[1]s.v_join`" + ` AS
  SELECT d.dt, d.id, h.ts FROM ` + "`%[1]s.t_day`" + ` d JOIN ` + "`%[1]s.t_hour`" + ` h USING (id);
CREATE VIEW ` + "`%[1]s.v_ingest`" + ` AS SELECT id, _PARTITIONTIME AS pt FROM ` + "`%[1]s.t_ingest`" + `;
CREATE VIEW ` + "`%[1]s.v_renamed`" + ` AS SELECT dt AS day, id FROM ` + "`%[1]s.t_day`" + `;
CREATE VIEW ` + "`%[1]s.v_wrapped`" + ` AS SELECT FORMAT_DATE('%%F', dt) AS dt, id FROM ` + "`%[1]s.t_day`" + `;
CREATE VIEW ` + "`%[1]s.v_plain`" + ` AS SELECT * FROM ` + "`%[1]s.t_plain`" + `;
CREATE VIEW ` + "`%[1]s.v_search`" + ` AS
  SELECT d.dt, d.id FROM ` + "`%[1]s.t_day`" + ` d JOIN ` + "`%[1]s.t_plain`" + ` p USING (id);
`

func TestLivePreviewPartitionFilter(t *testing.T) {
	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("BQUI_LIVE_PROJECT not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	client, err := bq.New(ctx, bq.Options{Project: project})
	if err != nil {
		t.Fatal(err)
	}

	sc, err := bqstorage.New(ctx, option.WithTokenSource(client.Tokens()))
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()

	dataset := fmt.Sprintf("bqui_live_partfilter_%d", time.Now().UnixNano())
	full := project + "." + dataset

	t.Cleanup(func() {
		_, err := client.Query(context.Background(), bq.QueryRequest{
			SQL: "DROP SCHEMA `" + full + "` CASCADE", Location: "US",
		})
		if err != nil {
			t.Errorf("drop %s: %v", full, err)
		}
	})

	if _, err := client.Query(ctx, bq.QueryRequest{SQL: fmt.Sprintf(livePartitionDDL, full), Location: "US"}); err != nil {
		t.Fatalf("setup: %v", err)
	}

	rn := NewRunner(RunnerOptions{
		Backend: client, Metadata: client, Storage: NewStorageOpener(sc, func() string { return project }),
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})
	ref := func(name string) bq.TableRef { return bq.TableRef{Project: project, Dataset: dataset, Table: name} }
	base := bq.QueryRequest{Project: project, Location: "US", MaxBytesBilled: 1 << 30}

	cases := []struct {
		view    string
		filters int    // want this many filters, and the preview to load
		rows    int64  // rows the preview shows
		failing string // or: want ErrPreviewFilter with this text
	}{
		{view: "v_day", filters: 1, rows: 2},
		{view: "v_hour", filters: 1, rows: 2},
		{view: "v_month", filters: 1, rows: 1},
		{view: "v_range", filters: 1, rows: 1},
		{view: "v_join", filters: 2, rows: 1},
		{view: "v_plain", rows: 1},
		{view: "v_ingest", failing: "the view does not have as a column"},
		{view: "v_renamed", failing: "the view does not have as a column"},
		{view: "v_wrapped", failing: "still requires a filter"},
	}

	for _, tc := range cases {
		t.Run(tc.view, func(t *testing.T) {
			plan, perr := rn.EstimatePreview(ctx, ref(tc.view), base, nil)
			t.Logf("estimate: %s", EstimateText(plan, base.MaxBytesBilled, perr))

			s := wait(t, rn.PreviewQuery(ref(tc.view), base, time.Minute))
			t.Logf("preview: %q, state %v, rows %d, err %v", s.Title, s.State, s.TotalRows, s.Err)

			if tc.failing != "" {
				if !errors.Is(perr, ErrPreviewFilter) || !strings.Contains(perr.Error(), tc.failing) {
					t.Errorf("estimate err %v, want %q", perr, tc.failing)
				}

				if !errors.Is(s.Err, ErrPreviewFilter) || !strings.Contains(s.Err.Error(), tc.failing) {
					t.Errorf("preview err %v, want %q", s.Err, tc.failing)
				}

				return
			}

			if perr != nil || len(plan.Filters) != tc.filters {
				t.Fatalf("plan %+v, %v; want %d filters", plan, perr, tc.filters)
			}

			if s.State != RunDone || s.Err != nil || s.TotalRows != tc.rows {
				t.Errorf("preview %v, %d rows, %v; want %d rows", s.State, s.TotalRows, s.Err, tc.rows)
			}
		})
	}

	// Table previews read storage or tabledata.list, not a query: they
	// need no filter. t_wide's rows are wide enough for a read session,
	// which BigQuery refuses without a filter: it falls back to
	// tabledata.list.
	for _, name := range []string{"t_day", "t_hour", "t_wide"} {
		if meta, err := client.GetTable(ctx, ref(name)); err == nil {
			t.Logf("%s: %d rows, %d bytes, over REST: %v", name, meta.NumRows, meta.NumBytes, previewOverREST(meta))
		}

		s := wait(t, rn.Preview(ref(name)))
		t.Logf("table preview %s: state %v, rows %d, err %v", name, s.State, s.TotalRows, s.Err)

		if s.State != RunDone || s.Err != nil {
			t.Errorf("table preview %s: %v, %v", name, s.State, s.Err)
		}
	}

	// Small tables preview over tabledata.list; larger ones open a read
	// session, which BigQuery refuses on a table requiring a filter.
	_, err = NewStorageOpener(sc, func() string { return project })(ctx, ref("t_day"))
	t.Logf("storage session on t_day: err %v", err)

	if _, _, ok := requiredPartitionFilter(err); !ok {
		t.Errorf("storage session: %v; want BigQuery's partition filter error (the reason for the fallback)", err)
	}

	livePreviewThroughCatalog(ctx, t, client, project, ref, base)
}

// livePreviewThroughCatalog previews through bqlang's catalog store
// alone: no table metadata, so bqui's own partitions lookup cannot run,
// as for an authorized view whose tables are out of reach.
func livePreviewThroughCatalog(ctx context.Context, t *testing.T, client *bq.Client, project string,
	ref func(string) bq.TableRef, base bq.QueryRequest,
) {
	t.Helper()

	opts := bqconfig.DefaultLSPOptions()
	opts.DefaultProject, opts.BigQueryAPIEnabled, opts.CacheDir = project, true, t.TempDir()

	st, err := catalog.NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rn := NewRunner(RunnerOptions{
		Backend: client, Partitions: CatalogPartitions(func() *catalog.Store { return st }),
		Post: func(fn func()) { fn() }, SpillDir: t.TempDir(),
	})

	for _, tc := range []struct {
		view string
		rows int64
	}{{"v_day", 2}, {"v_hour", 2}, {"v_month", 1}, {"v_range", 1}, {"v_search", 1}} {
		t.Run("catalog/"+tc.view, func(t *testing.T) {
			var heard []string

			plan, perr := rn.EstimatePreview(ctx, ref(tc.view), base, func(s string) { heard = append(heard, s) })
			t.Logf("estimate: %s (heard %q)", EstimateText(plan, base.MaxBytesBilled, perr), heard)

			res, ok := st.CachedLatestPartition(catalogRef(ref(tc.view)))
			if ok {
				t.Logf("catalog answer: source %s, %s, window %d days", res.Source, res.FilterSQL, res.WindowDays)
			}

			// v_search reads two tables: no single one to ask, so the
			// catalog searches through the view, as for an authorized view.
			if tc.view == "v_search" && (!ok || res.Source != catalog.LatestPartitionSourceDryRunSearch) {
				t.Errorf("v_search answered by %+v; want the dry-run search", res)
			}

			if perr != nil || len(plan.Filters) != 1 || len(heard) != 1 {
				t.Fatalf("plan %+v, %v, heard %q; want 1 filter after the hint", plan, perr, heard)
			}

			s := wait(t, rn.PreviewQuery(ref(tc.view), base, time.Minute))
			t.Logf("preview: %q, state %v, rows %d, err %v", s.Title, s.State, s.TotalRows, s.Err)

			if s.State != RunDone || s.Err != nil || s.TotalRows != tc.rows {
				t.Errorf("preview %v, %d rows, %v; want %d rows", s.State, s.TotalRows, s.Err, tc.rows)
			}
		})
	}
}
