//go:build darwin

package ui

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqlang/catalog"
	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

func newPreviewShell(t *testing.T, fake *app.FakeBackend) *Shell {
	t.Helper()

	return newPreviewShellQueries(t, fake, fake)
}

func newPreviewShellQueries(t *testing.T, fake *app.FakeBackend, queries app.QueryBackend) *Shell {
	t.Helper()

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: queries, Jobs: fake,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
			Config: userFileLoader(t),
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	return s
}

// showObject inspects the fixture object ref and opens the Preview tab,
// the way selecting it in the explorer does.
func showObject(t *testing.T, s *Shell, fake *app.FakeBackend, kind app.NodeKind, ref bq.TableRef) {
	t.Helper()

	tbl, err := fake.GetTable(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}

	showTable(t, s, kind, ref, tbl)
}

// showTable inspects ref with the metadata tbl and opens the Preview tab.
func showTable(t *testing.T, s *Shell, kind app.NodeKind, ref bq.TableRef, tbl *bigquery.Table) {
	t.Helper()

	info := app.ObjectInfo{Kind: kind, Project: ref.Project, Dataset: ref.Dataset, Name: ref.Table}

	onMain(t, func() {
		s.Inspector.ShowTable(info, tbl)
		s.Inspector.SelectSegment(segPreview)
		objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")
	})
}

// The view prompt and the preview pane's empty text are both centered on
// the Preview tab: while the prompt shows, no other text may print over
// it. Showing a table afterwards brings the empty text back.
func TestViewPromptHasNoTextOverIt(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	showObject(t, s, fake, app.KindView, bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"})

	onMain(t, func() {
		p := s.Inspector
		if !appkit.IsVisible(p.viewPrompt) {
			t.Fatal("the view prompt is not visible on the Preview tab")
		}

		if over := appkit.TextsOver(p.previewHolder, p.viewPrompt); len(over) > 0 {
			t.Errorf("text printed over the view prompt: %q", over)
		}
	})

	showObject(t, s, fake, app.KindTable, bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "users"})

	onMain(t, func() {
		p := s.Inspector
		if p.ViewPromptVisible() {
			t.Error("the view prompt stayed up for a table")
		}

		p.resetPreview()

		if got := objc.GoString(objc.Msg(p.preview.EmptyView(), "stringValue")); got != previewEmptyText {
			t.Errorf("empty text after the prompt = %q, want %q", got, previewEmptyText)
		}
	})
}

// waitPreview polls cond on the main thread for up to 10 s.
func waitPreview(t *testing.T, what string, cond func() bool) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var ok bool

		onMain(t, func() { ok = cond() })

		if ok {
			return
		}
	}

	t.Fatalf("timed out waiting for %s", what)
}

// The prompt names the object, explains the preview's limits, shows the
// dry run's estimate and ends with the Run Preview Query button.
func TestViewPromptTextsAndEstimate(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	view := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"}
	showObject(t, s, fake, app.KindView, view)

	want := app.EstimateText(app.PreviewPlan{Bytes: app.FakeDryRunBytes}, 0, nil)
	waitPreview(t, "the estimate", func() bool { _, _, e, _ := s.Inspector.ViewPromptTexts(); return e == want })

	onMain(t, func() {
		title, body, _, button := s.Inspector.ViewPromptTexts()
		wantP := app.ViewPromptFor("VIEW", s.BillingProject(), s.Runner.PreviewRows())

		if title != "This is a view" || body != wantP.Body || button != "Run Preview Query" {
			t.Errorf("prompt %q / %q / button %q", title, body, button)
		}
	})

	mvRef := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "events_daily"}
	mv := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: mvRef.Project, DatasetId: mvRef.Dataset, TableId: mvRef.Table},
		Type:           "MATERIALIZED_VIEW",
		Schema:         &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "day", Type: "DATE"}}},
	}
	showTable(t, s, app.KindMaterializedView, mvRef, mv)
	waitPreview(t, "the materialized view's estimate", func() bool { _, _, e, _ := s.Inspector.ViewPromptTexts(); return e == want })

	onMain(t, func() {
		if title, _, _, _ := s.Inspector.ViewPromptTexts(); title != "This is a materialized view" {
			t.Errorf("materialized view title %q", title)
		}
	})
}

// requiresFilter dry-runs a view as reading a table that requires a
// partition filter on dt: unfiltered, it fails as BigQuery does.
type requiresFilter struct{ app.FakeBackend }

func (r *requiresFilter) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if !req.DryRun {
		return r.FakeBackend.Query(ctx, req)
	}

	if !strings.Contains(req.SQL, "`dt` >= ") {
		return nil, &bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "Cannot query over table " +
			"'bqui-demo.raw.events' without a filter over column(s) 'dt' that can be used for partition elimination"}
	}

	return &bq.QueryResult{DryRun: true, BytesProc: 4096}, nil
}

// gatedFinder answers once its gate opens and records prefetches.
type gatedFinder struct {
	gate chan struct{}

	mu        sync.Mutex
	prefetchs []bq.TableRef
}

func (g *gatedFinder) LatestPartition(ctx context.Context, _ bq.TableRef, _ bq.QueryRequest) (app.PartitionFilter, error) {
	select {
	case <-g.gate:
		return app.PartitionFilter{Column: "dt", Since: "'2026-11-20'"}, nil
	case <-ctx.Done():
		return app.PartitionFilter{}, ctx.Err()
	}
}

func (g *gatedFinder) Prefetch(ref bq.TableRef) {
	g.mu.Lock()
	g.prefetchs = append(g.prefetchs, ref)
	g.mu.Unlock()
}

func (g *gatedFinder) ViewLayout(context.Context, bq.TableRef) (*catalog.TableMeta, bool) {
	return nil, false
}

func (g *gatedFinder) prefetched() []bq.TableRef {
	g.mu.Lock()
	defer g.mu.Unlock()

	return append([]bq.TableRef(nil), g.prefetchs...)
}

// Opening a view prefetches its partition column; its estimate says it
// is finding the most recent partition while the search runs, then
// which data the preview keeps.
func TestViewPromptFindingPartition(t *testing.T) {
	fake := &app.FakeBackend{}
	finder := &gatedFinder{gate: make(chan struct{})}

	var s *Shell

	onMain(t, func() {
		var err error

		s, err = NewShell(Options{
			Deterministic: true, Backend: fake, Queries: &requiresFilter{}, Jobs: fake, Partitions: finder,
			SpillDir: t.TempDir(), Settings: &store.Settings{BillingProject: "bqui-test"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	view := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"}
	showObject(t, s, fake, app.KindView, view)

	waitPreview(t, "the finding hint", func() bool {
		_, _, e, _ := s.Inspector.ViewPromptTexts()
		return e == app.FindingPartitionText
	})

	if got := finder.prefetched(); len(got) != 1 || got[0] != view {
		t.Errorf("prefetched %v, want [%v]", got, view)
	}

	close(finder.gate)

	want := "Shows the most recent data of bqui-demo.raw.events (dt >= '2026-11-20'), which requires a partition filter."
	waitPreview(t, "the filtered estimate", func() bool {
		_, _, e, _ := s.Inspector.ViewPromptTexts()
		return strings.HasPrefix(e, want)
	})
}

// gatedDryRuns holds each view's dry run until its gate opens, ignoring
// cancellation: an answer that arrives after the inspector moved on.
type gatedDryRuns struct {
	app.FakeBackend

	mu    sync.Mutex
	gates map[string]chan struct{}
}

func (g *gatedDryRuns) gate(view string) chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.gates[view] == nil {
		g.gates[view] = make(chan struct{})
	}

	return g.gates[view]
}

func (g *gatedDryRuns) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	if !req.DryRun {
		return g.FakeBackend.Query(ctx, req)
	}

	for _, v := range []string{"v_first", "v_second"} {
		if strings.Contains(req.SQL, v) {
			<-g.gate(v)

			return &bq.QueryResult{DryRun: true, BytesProc: map[string]int64{"v_first": 1 << 40, "v_second": 2 << 30}[v]}, nil
		}
	}

	return g.FakeBackend.Query(ctx, req)
}

// An estimate that answers after the inspector moved to another view is
// dropped; the current view's answer shows.
func TestViewPromptDropsLateEstimate(t *testing.T) {
	fake := &app.FakeBackend{}
	gated := &gatedDryRuns{gates: map[string]chan struct{}{}}
	s := newPreviewShellQueries(t, fake, gated)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	first := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_first"}
	second := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_second"}

	showObject(t, s, fake, app.KindView, first)
	showObject(t, s, fake, app.KindView, second)

	close(gated.gate("v_first"))
	time.Sleep(200 * time.Millisecond)
	pumpMain(t)

	onMain(t, func() {
		if _, _, e, _ := s.Inspector.ViewPromptTexts(); e != app.EstimatingText {
			t.Errorf("after the first view's late answer the estimate reads %q, want %q", e, app.EstimatingText)
		}
	})

	close(gated.gate("v_second"))

	want := app.EstimateText(app.PreviewPlan{Bytes: 2 << 30}, 0, nil)
	waitPreview(t, "the second view's estimate", func() bool { _, _, e, _ := s.Inspector.ViewPromptTexts(); return e == want })
}

// The button is the prompt's last view and stays inside the Preview tab
// at the inspector's widths.
func TestViewPromptButtonInside(t *testing.T) {
	var (
		p   *InspectorPane
		win objc.ID
	)

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		win = appkit.NewWindow("view-prompt-button", appkit.MakeRect(0, 0, 440, 640))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)

		p.prompt.set(app.ViewPromptFor("MATERIALIZED_VIEW", "a-rather-long-billing-project-name", 10_000))
		appkit.SetString(p.prompt.estimate, app.EstimateText(app.PreviewPlan{Bytes: app.FakeDryRunBytes}, 0, nil))
		p.showViewPrompt(true)
		appkit.SetHidden(p.schema.Scroll, true)
		appkit.SetHidden(p.details.Scroll, true)
		appkit.SetHidden(p.previewHolder, false)
	})

	defer onMain(t, func() { objc.Msg(win, "close") })

	for _, w := range []float64{440, 300, 240} {
		onMain(t, func() {
			appkit.WindowResize(win, w, 640)
			objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")

			views := objc.ArrayItems(objc.Msg(p.viewPrompt, "arrangedSubviews"))
			if len(views) == 0 || views[len(views)-1] != p.prompt.button {
				t.Fatalf("at %.0f: the button is not the prompt's last view", w)
			}

			holder := appkit.ViewBounds(p.previewHolder)
			b := appkit.ViewFrameIn(p.prompt.button, p.previewHolder)

			if b.Origin.X < 0 || b.Origin.Y < 0 || b.Origin.X+b.Size.Width > holder.Size.Width || b.Origin.Y+b.Size.Height > holder.Size.Height {
				t.Errorf("at %.0f: button %+v outside the holder %+v", w, b, holder)
			}

			if over := appkit.TextsOver(p.previewHolder, p.viewPrompt); len(over) > 0 {
				t.Errorf("at %.0f: text over the prompt %q", w, over)
			}
		})
	}
}

// Showing the same view again while its dry run runs (another explorer
// row for it, a workbook's table group, a layout restore) keeps the
// preview and its dry run: the answer must still show. Control: shown
// once. (Found in review: the answer was dropped by the inspector's
// generation and "Estimating the scan…" stayed up.)
func TestViewPromptKeepsEstimateWhenReshown(t *testing.T) {
	for _, again := range []bool{false, true} {
		fake := &app.FakeBackend{}
		gated := &gatedDryRuns{gates: map[string]chan struct{}{}}
		s := newPreviewShellQueries(t, fake, gated)

		ref := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_first"}
		showObject(t, s, fake, app.KindView, ref)

		if again {
			info := app.ObjectInfo{Kind: app.KindView, Project: ref.Project, Dataset: ref.Dataset, Name: ref.Table}
			onMain(t, func() { s.Inspector.Show(info) })
			waitPreview(t, "the view's metadata again", func() bool { return s.Inspector.TableLoaded() })
			pumpMain(t)
		}

		close(gated.gate("v_first"))

		want := app.EstimateText(app.PreviewPlan{Bytes: 1 << 40}, 0, nil)
		waitPreview(t, "the estimate (shown again: "+strconv.FormatBool(again)+")", func() bool {
			_, _, e, _ := s.Inspector.ViewPromptTexts()

			return e == want
		})

		onMain(t, func() { objc.Msg(s.Window, "close") })
	}
}

// Settings' byte limit applies to view previews: the prompt warns when
// the estimate is over it, and the preview fails like BigQuery would.
func TestViewPreviewObeysTheByteLimit(t *testing.T) {
	fake := &app.FakeBackend{}
	s := newPreviewShell(t, fake)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	onMain(t, func() {
		if err := s.ApplyPreferences(store.PreferenceText{DefaultDataset: "other.ds"}); err != nil {
			t.Fatal(err)
		}

		setUserByteLimit(t, s, "1 MB")
	})

	view := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"}
	showObject(t, s, fake, app.KindView, view)

	onMain(t, func() {
		req, err := s.previewRequest("EU")
		if err != nil || req.MaxBytesBilled != 1_000_000 || req.Location != "EU" || req.Project != s.BillingProject() ||
			req.DefaultDataset != nil {
			t.Errorf("preview request %+v, %v", req, err)
		}
	})

	want := app.EstimateText(app.PreviewPlan{Bytes: app.FakeDryRunBytes}, 1_000_000, nil)
	waitPreview(t, "the estimate with the limit", func() bool { _, _, e, _ := s.Inspector.ViewPromptTexts(); return e == want })

	onMain(t, func() { s.Inspector.LoadViewPreview() })
	waitPreview(t, "the preview to fail", func() bool {
		snap, ok := s.Inspector.PreviewPane().Snapshot()

		return ok && snap.State == app.RunFailed
	})

	onMain(t, func() {
		snap, _ := s.Inspector.PreviewPane().Snapshot()
		if got := app.Explain(snap.Err).Title; got != "Over the bytes-billed limit" {
			t.Errorf("preview failed with %q (%v)", got, snap.Err)
		}
	})
}

// recordingQueries records the requests a Shell's Runner sends.
type recordingQueries struct {
	app.FakeBackend

	mu   sync.Mutex
	reqs []bq.QueryRequest
}

func (q *recordingQueries) Query(ctx context.Context, req bq.QueryRequest) (*bq.QueryResult, error) {
	q.mu.Lock()
	q.reqs = append(q.reqs, req)
	q.mu.Unlock()

	return q.FakeBackend.Query(ctx, req)
}

// The view preview the inspector runs carries bqui's preview labels.
func TestViewPreviewJobLabels(t *testing.T) {
	fake := &app.FakeBackend{}
	rec := &recordingQueries{}
	s := newPreviewShellQueries(t, fake, rec)

	defer onMain(t, func() { objc.Msg(s.Window, "close") })

	view := bq.TableRef{Project: app.FakeProject, Dataset: "analytics", Table: "v_active_users"}
	showObject(t, s, fake, app.KindView, view)

	onMain(t, func() { s.Inspector.LoadViewPreview() })
	waitPreview(t, "the preview", func() bool {
		snap, ok := s.Inspector.PreviewPane().Snapshot()

		return ok && snap.State == app.RunDone
	})

	rec.mu.Lock()
	defer rec.mu.Unlock()

	for _, req := range rec.reqs {
		if !req.DryRun {
			if req.Labels[app.LabelOp] != "preview" || req.Labels[app.LabelObject] != "bqui-demo-analytics-v_active_users" {
				t.Errorf("preview job labels %v", req.Labels)
			}

			return
		}
	}

	t.Errorf("no preview job among %d requests", len(rec.reqs))
}
