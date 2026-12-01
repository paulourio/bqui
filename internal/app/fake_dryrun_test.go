package app

import (
	"context"
	"testing"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/results"
)

// TestFakeDryRunPreview: the dry run of a view's or a materialized
// view's preview query reports the whole scan (FakeDryRunBytes), as the
// preview prompt's checks expect, while another LIMIT query and a
// re-sort keep the per-row estimate that column sorting expects, and
// DryRunBytes still overrides both.
func TestFakeDryRunPreview(t *testing.T) {
	view := bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "v_active_users"}
	mv := bq.TableRef{Project: FakeProject, Dataset: "analytics", Table: "events_daily"}
	resort := ResortSQL(bq.JobRef{Project: FakeProject, JobID: "job_1"},
		bq.TableRef{Project: FakeProject, Dataset: FakeStorageDataset, Table: fakeStorageTable + "500"}, results.Column{Name: "total"}, true)

	cases := []struct {
		name     string
		sql      string
		override int64
		want     int64
	}{
		{"view preview", previewSQL(view, 128), 0, FakeDryRunBytes},
		{"materialized view preview", previewSQL(mv, 128), 0, FakeDryRunBytes},
		{"LIMIT query (control)", "SELECT order_id FROM `" + FakeProject + ".analytics.events` LIMIT 128", 0, 128 * fakeBytesPerRow},
		{"re-sort (control)", resort, 0, 500 * fakeBytesPerRow},
		{"view preview, override", previewSQL(view, 128), 2 << 30, 2 << 30},
	}

	for _, c := range cases {
		be := &FakeBackend{DryRunBytes: c.override}

		res, err := be.Query(context.Background(), bq.QueryRequest{SQL: c.sql, DryRun: true})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}

		if res.BytesProc != c.want {
			t.Errorf("%s: dry run of %q = %d bytes, want %d", c.name, c.sql, res.BytesProc, c.want)
		}
	}
}
