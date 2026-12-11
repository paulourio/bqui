//go:build live

// Live check of the Partitions tab's queries. It creates a scratch
// dataset in BQUI_LIVE_PROJECT (US, tables expiring after a day), lists
// the partitions of each partitioning kind, finds the base tables of
// views (one requiring a partition filter), reads a copy of
// INFORMATION_SCHEMA.PARTITIONS, and drops the dataset. Run with:
//
//	BQUI_LIVE_PROJECT=my-project go test -tags live ./internal/app \
//	  -run TestLivePartitions -v -count=1

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/bq"
)

const livePartitionsDDL = `
CREATE SCHEMA ` + "`%[1]s`" + ` OPTIONS (location = 'US', default_table_expiration_days = 1);

CREATE TABLE ` + "`%[1]s.t_day`" + ` (dt DATE, id INT64)
  PARTITION BY dt OPTIONS (require_partition_filter = TRUE);
INSERT INTO ` + "`%[1]s.t_day`" + ` VALUES ('2026-11-29', 1), ('2026-11-30', 2), (NULL, 3);

CREATE TABLE ` + "`%[1]s.t_hour`" + ` (ts TIMESTAMP, id INT64) PARTITION BY TIMESTAMP_TRUNC(ts, HOUR);
INSERT INTO ` + "`%[1]s.t_hour`" + ` VALUES ('2026-11-30 10:15:00', 2), ('2026-11-30 11:45:00', 3);

CREATE TABLE ` + "`%[1]s.t_month`" + ` (dtm DATETIME, id INT64) PARTITION BY DATETIME_TRUNC(dtm, MONTH);
INSERT INTO ` + "`%[1]s.t_month`" + ` VALUES ('2026-10-05 08:00:00', 1), ('2026-11-17 09:00:00', 2);

CREATE TABLE ` + "`%[1]s.t_range`" + ` (n INT64, id INT64) PARTITION BY RANGE_BUCKET(n, GENERATE_ARRAY(0, 1000, 10));
INSERT INTO ` + "`%[1]s.t_range`" + ` VALUES (5, 1), (95, 2), (101, 3);

CREATE TABLE ` + "`%[1]s.t_plain`" + ` AS SELECT 1 AS id;

CREATE VIEW ` + "`%[1]s.v_day`" + ` AS SELECT * FROM ` + "`%[1]s.t_day`" + `;
CREATE VIEW ` + "`%[1]s.v_join`" + ` AS
  SELECT d.dt, d.id, h.ts FROM ` + "`%[1]s.t_day`" + ` d JOIN ` + "`%[1]s.t_hour`" + ` h USING (id);
CREATE VIEW ` + "`%[1]s.v_plain`" + ` AS SELECT * FROM ` + "`%[1]s.t_plain`" + `;

CREATE TABLE ` + "`%[1]s.partitions_copy`" + ` PARTITION BY updated_at AS
  SELECT *, DATE_SUB(CURRENT_DATE(), INTERVAL 1 DAY) AS updated_at
  FROM ` + "`%[1]s.INFORMATION_SCHEMA.PARTITIONS`" + `;
`

func TestLivePartitions(t *testing.T) {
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

	dataset := fmt.Sprintf("bqui_live_partitions_%d", time.Now().UnixNano())
	full := project + "." + dataset

	t.Cleanup(func() {
		if _, err := client.Query(context.Background(), bq.QueryRequest{
			SQL: "DROP SCHEMA `" + full + "` CASCADE", Location: "US",
		}); err != nil {
			t.Errorf("drop %s: %v", full, err)
		}
	})

	if _, err := client.Query(ctx, bq.QueryRequest{SQL: fmt.Sprintf(livePartitionsDDL, full), Location: "US"}); err != nil {
		t.Fatalf("setup: %v", err)
	}

	rn := NewRunner(RunnerOptions{Backend: client, Metadata: client, Post: func(fn func()) { fn() }, SpillDir: t.TempDir()})
	ref := func(name string) bq.TableRef { return bq.TableRef{Project: project, Dataset: dataset, Table: name} }
	base := bq.QueryRequest{Project: project, Location: "US", MaxBytesBilled: 1 << 30}

	for _, tc := range []struct {
		view string
		want []string // base tables, in the order offered
	}{
		{view: "v_day", want: []string{"t_day"}}, // through the always-true filter
		{view: "v_join", want: []string{"t_day", "t_hour"}},
		{view: "t_range", want: []string{"t_range"}}, // a table lists itself
		{view: "v_plain"}, // nothing partitioned
	} {
		targets, err := rn.PartitionTargets(ctx, ref(tc.view), nil, base)
		t.Logf("%s: targets %+v, err %v", tc.view, targets, err)

		var got []string
		for _, tg := range targets {
			got = append(got, tg.Table.Table)
		}

		switch {
		case tc.want == nil && !errors.Is(err, ErrNotPartitioned):
			t.Errorf("%s: err %v, want ErrNotPartitioned", tc.view, err)
		case tc.want != nil && (err != nil || !slices.Equal(got, tc.want)):
			t.Errorf("%s: tables %v, %v; want %v", tc.view, got, err, tc.want)
		}
	}

	list := func(target PartitionTarget, snap PartitionSnapshot) []string {
		t.Helper()

		s := wait(t, rn.Partitions(target, base, snap))
		if s.State != RunDone || s.Grid == nil {
			t.Fatalf("%s: %v %v", target.Table, s.State, s.Err)
		}

		n, _, _ := s.Grid.Size()

		var ids []string

		for i := range n {
			row, err := s.Grid.Row(i)
			if err != nil {
				t.Fatal(err)
			}

			ids = append(ids, fmt.Sprint(row[0]))
		}

		t.Logf("%s (%s): %v, %d bytes billed", target.Table.Table, s.Title, ids, s.Result.BytesBilled)

		return ids
	}

	target := func(name string) PartitionTarget {
		ts, err := rn.PartitionTargets(ctx, ref(name), nil, base)
		if err != nil || len(ts) != 1 {
			t.Fatalf("%s: %+v, %v", name, ts, err)
		}

		return ts[0]
	}

	for name, want := range map[string][]string{
		"t_day":   {"__NULL__", "2026-11-30", "2026-11-29"},
		"t_hour":  {"2026-11-30 11:00", "2026-11-30 10:00"},
		"t_month": {"2026-11", "2026-10"},
		"t_range": {"100", "90", "0"},
	} {
		if got := list(target(name), PartitionSnapshot{}); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}

	// A table the caller cannot read, from the copy: its unit unknown,
	// the IDs read by their shape.
	hidden := PartitionTarget{Table: ref("t_hour")}
	snap := PartitionSnapshot{ID: full + ".partitions_copy"}

	if got := list(hidden, snap); !slices.Equal(got, []string{"2026-11-30 11:00", "2026-11-30 10:00"}) {
		t.Errorf("from the copy: %v", got)
	}
}

// TestLivePartitionOrder checks partitionOrderSQL on BigQuery over
// literal IDs, which bills nothing: newest first, __UNPARTITIONED__ first
// and __NULL__ last, for time and integer-range IDs.
func TestLivePartitionOrder(t *testing.T) {
	project := os.Getenv("BQUI_LIVE_PROJECT")
	if project == "" {
		t.Skip("BQUI_LIVE_PROJECT not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	client, err := bq.New(ctx, bq.Options{Project: project})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range [][]string{
		{"__UNPARTITIONED__", "20261210", "20261209", "20261130", "__NULL__"},
		{"__UNPARTITIONED__", "100", "20", "10", "0", "__NULL__"},
	} {
		ids := slices.Clone(want)
		slices.Reverse(ids)

		list := "'" + strings.Join(ids, "', '") + "'"
		//nolint:unqueryvet // literal IDs
		sql := "SELECT id FROM UNNEST([" + list + "]) AS id ORDER BY " + partitionOrderSQL("id")

		res, err := client.Query(ctx, bq.QueryRequest{SQL: sql, Location: "US"})
		if err != nil {
			t.Fatal(err)
		}

		var page []struct {
			F []struct {
				V string `json:"v"`
			} `json:"f"`
		}
		if err := json.Unmarshal(res.RawRows, &page); err != nil {
			t.Fatal(err)
		}

		got := make([]string, len(page))
		for i, r := range page {
			got[i] = r.F[0].V
		}

		if !slices.Equal(got, want) {
			t.Errorf("order = %v, want %v", got, want)
		}
	}
}
