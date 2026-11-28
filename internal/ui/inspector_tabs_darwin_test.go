//go:build darwin

package ui

import (
	"testing"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
)

// A table without a schema opens its Schema tab on the "no columns" note;
// a job shown after it (p.table still holds the table) has neither Schema
// nor Preview.
func TestInspectorTabsFollowTheObject(t *testing.T) {
	tbl := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "empty"},
		Type:           "TABLE",
	}
	p := schemaPane(t, "empty", tbl)

	onMain(t, func() {
		text, shown := p.SchemaEmptyText()
		if !p.SegmentEnabled(segSchema) || !shown || text != "This table has no columns." {
			t.Errorf("no-schema table: Schema enabled %v, note %q shown %v", p.SegmentEnabled(segSchema), text, shown)
		}

		info := app.ObjectInfo{Kind: app.KindPlaceholder, Project: "p", Name: "job_1"}
		p.current = info
		p.gen++
		p.apply(p.gen, info, &bigquery.Job{JobReference: &bigquery.JobReference{ProjectId: "p", JobId: "job_1"}}, nil)

		if p.SegmentEnabled(segSchema) || p.SegmentEnabled(segPreview) {
			t.Errorf("job after a table: Schema enabled %v, Preview enabled %v; want both disabled",
				p.SegmentEnabled(segSchema), p.SegmentEnabled(segPreview))
		}
	})
}
