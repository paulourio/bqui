//go:build darwin

package ui

import (
	"context"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

// wideRowsMeta serves the fake orders schema with rows wide enough
// (4 KiB on average) for previews to read the Storage API.
type wideRowsMeta struct{ app.FakeBackend }

func (*wideRowsMeta) GetTable(context.Context, bq.TableRef) (*bigquery.Table, error) {
	return &bigquery.Table{Type: "TABLE", Schema: app.FakeOrdersSchema(), NumRows: 5000, NumBytes: 5000 * 4096}, nil
}

// A preview streams its rows (here one row per Storage batch); the columns
// must fit the rows that arrive after the first update, not only those
// the first update carried. Before auto-fit moved into the table, the
// total column stayed at 48 pt where its rows need 59 pt.
func TestPreviewRefitsAsRowsArrive(t *testing.T) {
	fs, err := app.NewFakeStorage(t.TempDir(), 5000, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()

	ref := bq.TableRef{Project: app.FakeProject, Dataset: app.FakeStorageDataset, Table: "orders_5000"}
	meta := &wideRowsMeta{}
	tbl, _ := meta.GetTable(context.Background(), ref)

	var (
		p   *ResultsPane
		win objc.ID
	)

	onMain(t, func() {
		p = newResultsPane(objc.Main)
		win = appkit.NewWindow("preview-widths", appkit.MakeRect(0, 0, 400, 400))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	runner := app.NewRunner(app.RunnerOptions{
		Backend: &app.FakeBackend{}, Metadata: meta, SpillDir: t.TempDir(), Storage: fs.Opener(),
		Post: objc.Main, OnUpdate: func(r *app.Run) { p.Update(r) },
	})

	var run *app.Run

	onMain(t, func() {
		run = runner.PreviewTable(ref, tbl)
		p.Show(run)
	})
	<-run.Done()

	defer run.Close()

	// The last throttled updates reach the pane on the main loop.
	time.Sleep(1500 * time.Millisecond)
	pumpMain(t)

	onMain(t, func() {
		if s := run.Snapshot(); s.Err != nil || s.Source != "storage" {
			t.Errorf("preview source %q, err %v; want a Storage preview", s.Source, s.Err)

			return
		}

		for _, c := range p.columns() {
			if c.Fixed {
				continue
			}

			if got, want := p.Table.ColumnWidth(c.ID), p.Table.FitWidth(c.ID); got != want {
				t.Errorf("column %s (%s) = %v, want its fit %v", c.ID, c.Title, got, want)
			}
		}
	})
}
