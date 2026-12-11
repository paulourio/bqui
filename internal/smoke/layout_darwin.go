//go:build darwin

package smoke

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/theme"
	"github.com/paulourio/bqui/internal/ui"
)

const (
	layoutInspectorWide   = 440.0
	layoutInspectorNarrow = 300.0
	layoutNarrowWidth     = 900.0
	layoutNarrowHeight    = 600.0
	layoutToolbarWidth    = 1280.0
	layoutLineBreakWord   = 0
	layoutLineBreakChar   = 1
	layoutMinJSONPx       = 2400.0
	layoutTabPadMin       = 12.0
	layoutThemeGridSize   = 18.0
	layoutThemeMinRowH    = 28.0
	layoutInsetTol        = 2.5
	layoutBoundTol        = 0.5
)

type layoutResult struct {
	NestedRenderedOK     bool
	NestedRenderedDetail string

	InspectorWrapOK     bool
	InspectorWrapDetail string

	InspectorSegOK     bool
	InspectorSegDetail string

	BottomTabsOK     bool
	BottomTabsDetail string

	ToolbarOK     bool
	ToolbarDetail string

	SidebarHeadOK     bool
	SidebarHeadDetail string

	HistoryNotesThemeOK     bool
	HistoryNotesThemeDetail string

	NarrowWindowOK     bool
	NarrowWindowDetail string

	Screenshots []string
}

type smokeNestedBackend struct{}

func (*smokeNestedBackend) Query(context.Context, bq.QueryRequest) (*bq.QueryResult, error) {
	longSummary := strings.Repeat("nested_payload_segment_", 18) + "end"

	schema := &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER", Mode: "REQUIRED"},
		{Name: "repo", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{
			{Name: "name", Type: "STRING"},
			{Name: "url", Type: "STRING"},
		}},
		{Name: "payload", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{
			{Name: "action", Type: "STRING"},
			{Name: "pull_request", Type: "RECORD", Fields: []*bigquery.TableFieldSchema{
				{Name: "title", Type: "STRING"},
				{Name: "merged", Type: "BOOLEAN"},
			}},
			{Name: "pages", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
				{Name: "page_name", Type: "STRING"},
				{Name: "summary", Type: "STRING"},
			}},
		}},
		{Name: "hits", Type: "RECORD", Mode: "REPEATED", Fields: []*bigquery.TableFieldSchema{
			{Name: "hit_number", Type: "INTEGER"},
			{Name: "tags", Type: "STRING", Mode: "REPEATED"},
		}},
		{Name: "notes", Type: "STRING"},
	}}

	rows := []*bigquery.TableRow{
		{F: []*bigquery.TableCell{
			{V: "101"},
			{V: map[string]any{"f": []any{
				map[string]any{"v": "paulourio/bqui"},
				map[string]any{"v": "https://github.com/paulourio/bqui/tree/main/internal/smoke/nested_rendering_verification_path"},
			}}},
			{V: map[string]any{"f": []any{
				map[string]any{"v": "opened"},
				map[string]any{"v": map[string]any{"f": []any{
					map[string]any{"v": "Fix nested STRUCT and REPEATED RECORD rendering in Results and JSON panes"},
					map[string]any{"v": "true"},
				}}},
				map[string]any{"v": []any{
					map[string]any{"v": map[string]any{"f": []any{
						map[string]any{"v": "Home"},
						map[string]any{"v": longSummary},
					}}},
					map[string]any{"v": map[string]any{"f": []any{
						map[string]any{"v": "NestedSubRow"},
						map[string]any{"v": "second_page_summary"},
					}}},
				}},
			}}},
			{V: []any{
				map[string]any{"v": map[string]any{"f": []any{
					map[string]any{"v": "1"},
					map[string]any{"v": []any{map[string]any{"v": "nested"}, map[string]any{"v": "storage"}}},
				}}},
				map[string]any{"v": map[string]any{"f": []any{
					map[string]any{"v": "2"},
					map[string]any{"v": []any{map[string]any{"v": "json"}, map[string]any{"v": "wrapping"}}},
				}}},
			}},
			{V: "café · naïve · 日本語\nline2"},
		}},
		{F: []*bigquery.TableCell{
			{V: "102"},
			{V: nil},
			{V: map[string]any{"f": []any{
				map[string]any{"v": "closed"},
				map[string]any{"v": nil},
				map[string]any{"v": []any{}},
			}}},
			{V: []any{}},
			{V: nil},
		}},
		{F: []*bigquery.TableCell{
			{V: "103"},
			{V: map[string]any{"f": []any{
				map[string]any{"v": "bigquery-public-data/samples"},
				map[string]any{"v": "https://console.cloud.google.com/bigquery"},
			}}},
			{V: map[string]any{"f": []any{
				map[string]any{"v": "edited"},
				map[string]any{"v": map[string]any{"f": []any{
					map[string]any{"v": "Add github_nested fixture"},
					map[string]any{"v": "false"},
				}}},
				map[string]any{"v": []any{
					map[string]any{"v": map[string]any{"f": []any{
						map[string]any{"v": "Overview"},
						map[string]any{"v": "Short summary"},
					}}},
				}},
			}}},
			{V: []any{
				map[string]any{"v": map[string]any{"f": []any{
					map[string]any{"v": "1"},
					map[string]any{"v": []any{map[string]any{"v": "smoke"}}},
				}}},
			}},
			{V: "ok"},
		}},
	}

	raw, err := bq.EncodeRows(rows)
	if err != nil {
		return nil, err
	}

	return &bq.QueryResult{
		Statement: "SELECT",
		Schema:    schema,
		TotalRows: uint64(len(rows)),
		RawRows:   raw,
	}, nil
}

func (*smokeNestedBackend) CancelJob(context.Context, bq.JobRef) error { return nil }

func (*smokeNestedBackend) ResultPage(context.Context, bq.JobRef, string, int64) (*bigquery.GetQueryResultsResponse, error) {
	return &bigquery.GetQueryResultsResponse{}, nil
}

func smokeCMEKTable() *bigquery.Table {
	return &bigquery.Table{
		TableReference: &bigquery.TableReference{
			ProjectId: "my-long-project-id",
			DatasetId: "analytics_prod_dataset",
			TableId:   "customer_events_partitioned_2026_long_table_name",
		},
		Type:        "VIEW",
		Location:    "US",
		Description: "This prose description explains how customer events are ingested from upstream pipelines and should wrap cleanly at word boundaries across narrow inspector panes without clipping.",
		EncryptionConfiguration: &bigquery.EncryptionConfiguration{
			KmsKeyName: "projects/my-long-project-id/locations/us/keyRings/main-ring/cryptoKeys/bq-cmek-key-very-long-identifier-01",
		},
		View: &bigquery.ViewDefinition{
			Query: "SELECT\n  event_id,\n  user_id,\n  COUNT(*) AS total_events\nFROM `my-long-project-id.analytics_prod_dataset.raw_events`\nGROUP BY 1, 2",
		},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "very_long_unbroken_bigquery_nested_field_identifier", Type: "STRING", Mode: "NULLABLE", Description: "Long unbroken identifier field"},
			{Name: "event_id", Type: "STRING", Mode: "REQUIRED", Description: "Unique identifier for each ingested customer event across regions."},
		}},
	}
}

func layoutFlow(s *ui.Shell, dir string) layoutResult {
	var r layoutResult

	var origFrame appkit.Rect

	onMain(func() {
		origFrame = objc.Send[appkit.Rect](s.Window, "frame")
	})

	runNestedChecks(s, dir, &r)

	// Restore rich 5000-row orders run so Plan, Job, Results, JSON remain populated.
	waitRun(s, func() { s.RunSQL("SELECT order_id, created_at, customer, items, total FROM orders LIMIT 5000") })

	runInspectorLayoutChecks(s, dir, &r)
	runBottomTabsAndToolbarChecks(s, &r)
	runHistoryNotesAndThemeChecks(s, dir, &r)
	runNarrowWindowChecks(s, origFrame, &r)

	return r
}

func runNestedChecks(s *ui.Shell, dir string, r *layoutResult) {
	rn := app.NewRunner(app.RunnerOptions{
		Backend:  &smokeNestedBackend{},
		Post:     objc.Main,
		SpillDir: dir,
	})
	run := rn.Start(bq.QueryRequest{SQL: "SELECT id, repo, payload, hits, notes FROM nested_smoke"})
	<-run.Done()

	onMain(func() {
		s.ShowRun(run)
		s.SelectTab(ui.TabResults)
	})
	waitMain(loadTimeout, func() bool {
		return s.Results.Table.Rows() > 3 && s.JSON.Rows() == 3
	})

	var errs []string

	onMain(func() {
		errs = append(errs, checkNestedResults(s, dir, r)...)
		errs = append(errs, checkNestedJSON(s, dir, r)...)
		s.SelectTab(ui.TabResults)
	})

	r.NestedRenderedOK = len(errs) == 0
	if len(errs) == 0 {
		r.NestedRenderedDetail = "TableRenderedCell verified on Results nested parent/sub-rows and >2400px JSON row"
	} else {
		r.NestedRenderedDetail = strings.Join(errs, "; ")
	}
}

func checkNestedResults(s *ui.Shell, dir string, r *layoutResult) []string {
	var errs []string

	s.SelectTab(ui.TabResults)
	layoutWindow(s.Window)

	if s.Results.Table.Rows() <= 3 {
		errs = append(errs, fmt.Sprintf("Results.Table.Rows() = %d, want > 3", s.Results.Table.Rows()))
	}

	forceTableCell(s.Results.Table, 0, "c1")
	cParent := appkit.TableRenderedCell(s.Results.Table, 0, "c1")
	if !cParent.Found || cParent.Hidden || cParent.Text != "paulourio/bqui" {
		errs = append(errs, fmt.Sprintf("Results parent cell (0,c1) = %+v, want paulourio/bqui", cParent))
	}

	// Find nested sub-row columns dynamically from the grid schema.
	pageColID, tagsColID := "c6", "c9"
	if cur := s.Results.Current(); cur != nil {
		if g := cur.Snapshot().Grid; g != nil {
			for idx, col := range g.Columns() {
				switch col.Name {
				case "payload.pages.page_name":
					pageColID = "c" + strconv.Itoa(idx)
				case "hits.tags":
					tagsColID = "c" + strconv.Itoa(idx)
				}
			}
		}
	}

	forceTableCell(s.Results.Table, 1, pageColID)
	cSub := appkit.TableRenderedCell(s.Results.Table, 1, pageColID)
	if !cSub.Found || cSub.Hidden || cSub.Text != "NestedSubRow" {
		errs = append(errs, fmt.Sprintf("Results nested sub-row cell (1,%s) = %+v, want NestedSubRow", pageColID, cSub))
	}

	forceTableCell(s.Results.Table, 1, tagsColID)
	cTags := appkit.TableRenderedCell(s.Results.Table, 1, tagsColID)
	if !cTags.Found || cTags.Hidden || cTags.Text == "" {
		errs = append(errs, fmt.Sprintf("Results nested tags cell (1,%s) = %+v, want non-empty", tagsColID, cTags))
	}

	layoutWindow(s.Window)

	if err := capturePane(s.Results.View, filepath.Join(dir, "pane-results-nested.png")); err != nil {
		errs = append(errs, "pane-results-nested.png: "+err.Error())
	} else {
		r.Screenshots = append(r.Screenshots, "pane-results-nested.png")
	}

	return errs
}

func checkNestedJSON(s *ui.Shell, dir string, r *layoutResult) []string {
	var errs []string

	s.SelectTab(ui.TabJSON)
	layoutWindow(s.Window)

	wantJSON := s.JSON.Line(0)
	jsonW := appkit.MeasureGridTextWidth(wantJSON, true)
	if jsonW <= layoutMinJSONPx {
		errs = append(errs, fmt.Sprintf("nested JSON line width = %.1f, want > %.0f", jsonW, layoutMinJSONPx))
	}

	forceTableCell(s.JSON.Table, 0, "json")
	jc := appkit.TableRenderedCell(s.JSON.Table, 0, "json")
	if !jc.Found || jc.Hidden || jc.Text != wantJSON || jc.ColWidth <= layoutMinJSONPx {
		errs = append(errs, fmt.Sprintf("JSON TableRenderedCell (0,json) found=%v hidden=%v len=%d/%d colW=%.1f",
			jc.Found, jc.Hidden, len(jc.Text), len(wantJSON), jc.ColWidth))
	}

	if err := capturePane(s.JSON.View, filepath.Join(dir, "pane-json-nested.png")); err != nil {
		errs = append(errs, "pane-json-nested.png: "+err.Error())
	} else {
		r.Screenshots = append(r.Screenshots, "pane-json-nested.png")
	}

	return errs
}

func runInspectorLayoutChecks(s *ui.Shell, dir string, r *layoutResult) {
	var errs []string

	h440KMS, h440Desc, segDetail, detErrs, segErrs := checkInspectorDetails440And300(s, dir, r)
	errs = append(errs, detErrs...)
	errs = append(errs, checkInspectorNatalitySchema(s, dir, r)...)
	errs = append(errs, checkInspectorPageviewsSchema(s)...)
	errs = append(errs, checkInspectorValueTree(s, dir, r)...)

	r.InspectorSegOK = len(segErrs) == 0
	if len(segErrs) == 0 {
		r.InspectorSegDetail = segDetail
	} else {
		r.InspectorSegDetail = strings.Join(segErrs, "; ")
	}

	r.InspectorWrapOK = len(errs) == 0
	if len(errs) == 0 {
		r.InspectorWrapDetail = fmt.Sprintf("440pt (kms=%.0f, desc=%.0f) and 300pt wrapping/resize, CharWrap, title/subtitle, Schema child_race height > 28 verified", h440KMS, h440Desc)
	} else {
		r.InspectorWrapDetail = strings.Join(errs, "; ")
	}
}

func checkInspectorSegments(s *ui.Shell) (string, []string) {
	tb := s.Inspector.TabBar()
	btns := make([]objc.ID, 0, 3)
	names := make([]string, 0, 3)

	var errs []string

	for i := range 3 {
		b := tb.Button(i)
		btns = append(btns, b)
		names = append(names, fmt.Sprintf("seg%d", i))

		if w := appkit.ViewBounds(b).Size.Width; w <= 0 {
			errs = append(errs, fmt.Sprintf("button %d width=%v", i, w))
		}
	}

	if ok, detail := checkNoOverlap(s.Inspector.View, btns, names); !ok {
		errs = append(errs, detail)
	}

	errs = append(errs, checkTabHitAreas(tb)...)

	return s.Inspector.SegmentGeometry(), errs
}

// captureIconHover captures the inspector with the pointer over Query, to
// review the hover glow.
func captureIconHover(s *ui.Shell, dir string, r *layoutResult) []string {
	_, actions := s.Inspector.ActionViews()
	icons := shownIcons(actions)
	if len(icons) == 0 {
		return []string{"pane-inspector-hover.png: no inspector action shown"}
	}

	query := icons[0]

	appkit.SetIconHover(query, true)
	defer appkit.SetIconHover(query, false)

	if err := capturePane(s.Inspector.View, filepath.Join(dir, "pane-inspector-hover.png")); err != nil {
		return []string{"pane-inspector-hover.png: " + err.Error()}
	}

	r.Screenshots = append(r.Screenshots, "pane-inspector-hover.png")

	return nil
}

// checkTabHitAreas clicks, by hit-testing, 3pt inside each segment's
// edges, well away from its centered title: the whole segment must belong
// to its tab, not only the title text.
func checkTabHitAreas(tb *appkit.TabBar) []string {
	bar := tb.View
	b := appkit.ViewBounds(bar)

	var errs []string

	if b.Size.Height < 24 {
		errs = append(errs, fmt.Sprintf("tab bar height %.0f, want >= 24", b.Size.Height))
	}

	n := tb.Len()
	if n < 3 {
		errs = append(errs, fmt.Sprintf("tab bar has %d tabs, want >= 3", n))

		return errs
	}

	segW := b.Size.Width / float64(n)

	for i := range n {
		for _, x := range []float64{float64(i)*segW + 3, float64(i+1)*segW - 3} {
			p := objc.Send[appkit.Point](bar, "convertPoint:toView:", appkit.Point{X: x, Y: b.Size.Height / 2}, objc.Msg(bar, "superview"))
			hit := objc.Msg(bar, "hitTest:", p)
			if btn := tb.Button(i); hit != btn && !objc.Send[bool](hit, "isDescendantOf:", btn) {
				errs = append(errs, fmt.Sprintf("tab %d: a click at x=%.0f of %.0f misses it", i, x, b.Size.Width))
			}
		}
	}

	return errs
}

func checkInspectorDetails440And300(s *ui.Shell, dir string, r *layoutResult) (h440KMS, h440Desc float64, segDetail string, errs, segErrs []string) {
	cmekInfo := app.ObjectInfo{
		Kind:    app.KindView,
		Project: "my-long-project-id",
		Dataset: "analytics_prod_dataset",
		Name:    "customer_events_partitioned_2026_long_table_name",
	}

	onMain(func() {
		setInspectorWidth(s, layoutInspectorWide)
		s.Inspector.ShowTable(cmekInfo, smokeCMEKTable())
		s.Inspector.SelectSegment(1)
		layoutWindow(s.Window)
	})
	pumpMainLoop()

	onMain(func() {
		layoutWindow(s.Window)
		segDetail, segErrs = checkInspectorSegments(s)
		h440KMS, h440Desc, errs = inspectDetailsAt440(s, dir, r)
		errs = append(errs, headerProblems(s, "cmek@440")...)
		setInspectorWidth(s, layoutInspectorNarrow)
	})
	pumpMainLoop()

	onMain(func() {
		layoutWindow(s.Window)
		errs = append(errs, inspectDetailsAt300(s, h440KMS, h440Desc)...)
		errs = append(errs, headerProblems(s, "cmek@300")...)
		setInspectorWidth(s, layoutInspectorWide)
	})
	pumpMainLoop()

	return h440KMS, h440Desc, segDetail, errs, segErrs
}

func inspectDetailsAt440(s *ui.Shell, dir string, r *layoutResult) (h440KMS, h440Desc float64, errs []string) {
	details := s.Inspector.DetailsOutline()
	if ok, detail := checkOutlineNoHorizontalOverflow(details); !ok {
		errs = append(errs, "details@440: "+detail)
	}

	kmsRow := findOutlineRow(details, "key", "Encryption key")
	descRow := findOutlineRow(details, "key", "Description")
	sqlRow := findOutlineRow(details, "key", "View query")

	if kmsRow < 0 || descRow < 0 || sqlRow < 0 {
		errs = append(errs, fmt.Sprintf("details@440 missing rows kms=%d desc=%d sql=%d", kmsRow, descRow, sqlRow))
	} else {
		if g, ok, d := checkOutlineRowWrapped(details, kmsRow, "value", layoutLineBreakChar, 24); !ok {
			errs = append(errs, "details@440 kms: "+d)
		} else {
			h440KMS = g.RowBounds.Size.Height
		}

		if g, ok, d := checkOutlineRowWrapped(details, descRow, "value", layoutLineBreakWord, 24); !ok {
			errs = append(errs, "details@440 desc: "+d)
		} else {
			h440Desc = g.RowBounds.Size.Height
		}

		if _, ok, d := checkOutlineRowWrapped(details, sqlRow, "value", layoutLineBreakChar, 24); !ok {
			errs = append(errs, "details@440 sql: "+d)
		}
	}

	if err := capturePane(s.Inspector.View, filepath.Join(dir, "pane-inspector-details.png")); err != nil {
		errs = append(errs, "pane-inspector-details.png: "+err.Error())
	} else {
		r.Screenshots = append(r.Screenshots, "pane-inspector-details.png")
	}

	return h440KMS, h440Desc, errs
}

func inspectDetailsAt300(s *ui.Shell, h440KMS, h440Desc float64) []string {
	var errs []string

	details := s.Inspector.DetailsOutline()

	if ok, detail := checkOutlineNoHorizontalOverflow(details); !ok {
		errs = append(errs, "details@300: "+detail)
	}

	if row := findOutlineRow(details, "key", "Encryption key"); row < 0 {
		errs = append(errs, "details@300 missing Encryption key row")
	} else {
		if g, ok, d := checkOutlineRowWrapped(details, row, "value", layoutLineBreakChar, 24); !ok {
			errs = append(errs, "details@300 kms: "+d)
		} else if h440KMS > 0 && g.RowBounds.Size.Height < h440KMS {
			errs = append(errs, fmt.Sprintf("details@300 kms height %v < @440 %v", g.RowBounds.Size.Height, h440KMS))
		}
	}

	if row := findOutlineRow(details, "key", "Description"); row < 0 {
		errs = append(errs, "details@300 missing Description row")
	} else {
		if g, ok, d := checkOutlineRowWrapped(details, row, "value", layoutLineBreakWord, 24); !ok {
			errs = append(errs, "details@300 desc: "+d)
		} else if h440Desc > 0 && g.RowBounds.Size.Height < h440Desc {
			errs = append(errs, fmt.Sprintf("details@300 desc height %v < @440 %v", g.RowBounds.Size.Height, h440Desc))
		}
	}

	titleV := s.Inspector.TitleView()
	if objc.Send[bool](titleV, "usesSingleLineMode") {
		errs = append(errs, "Inspector title usesSingleLineMode=true")
	}

	if ok, d := checkContainment(s.Inspector.View, titleV, 12); !ok {
		errs = append(errs, "title@300: "+d)
	}

	if ok, d := checkTextFits(titleV, 0); !ok {
		errs = append(errs, "title@300 fit: "+d)
	}

	subV := s.Inspector.SubtitleView()
	if ok, d := checkContainment(s.Inspector.View, subV, 12); !ok {
		errs = append(errs, "subtitle@300: "+d)
	}

	if ok, d := checkTextFits(subV, 0); !ok {
		errs = append(errs, "subtitle@300 fit: "+d)
	}

	return errs
}

// headerProblems checks the inspector's title row (see actionsRowProblem)
// and that neither the title nor the subtitle runs under a visible icon.
func headerProblems(s *ui.Shell, where string) []string {
	copyButton, actions := s.Inspector.ActionViews()

	var errs []string

	if d := actionsRowProblem(s.Inspector.View, s.Inspector.TitleView(), copyButton, actions); d != "" {
		errs = append(errs, where+" header: "+d)
	}

	icons := append([]objc.ID{copyButton}, shownIcons(actions)...)
	texts := []objc.ID{s.Inspector.TitleView(), s.Inspector.SubtitleView()}

	for _, icon := range icons {
		if !appkit.IsVisible(icon) {
			continue
		}

		name := objc.GoString(objc.Msg(icon, "toolTip"))
		if f := appkit.ViewBounds(icon).Size; math.Abs(f.Width-24) > 0.5 || math.Abs(f.Height-22) > 0.5 {
			errs = append(errs, fmt.Sprintf("%s header: %s is %.1fx%.1f, want 24x22", where, name, f.Width, f.Height))
		}

		for i, text := range texts {
			if ok, d := checkNoOverlap(s.Inspector.View, []objc.ID{text, icon}, []string{[]string{"title", "subtitle"}[i], name}); !ok {
				errs = append(errs, where+" header: "+d)
			}
		}
	}

	return errs
}

func checkInspectorNatalitySchema(s *ui.Shell, dir string, r *layoutResult) []string {
	natTbl, err := (&app.FakeBackend{}).GetTable(context.Background(), bq.TableRef{
		Project: "bigquery-public-data", Dataset: "samples", Table: "natality",
	})
	if err != nil {
		return []string{"load natality: " + err.Error()}
	}

	natInfo := app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "natality"}

	onMain(func() {
		s.Inspector.ShowTable(natInfo, natTbl)
		s.Inspector.SelectSegment(0)
		layoutWindow(s.Window)
	})
	pumpMainLoop()

	var errs []string

	onMain(func() {
		schema := s.Inspector.SchemaOutline()
		if !objc.Send[bool](schema.Scroll, "hasHorizontalScroller") {
			errs = append(errs, "natality@440: hasHorizontalScroller=false")
		}

		descCol := objc.Msg(schema.View, "tableColumnWithIdentifier:", objc.String("description"))
		if w := objc.Send[float64](descCol, "width"); w < 100 {
			errs = append(errs, fmt.Sprintf("natality@440 description col width = %.1f, want >= 100", w))
		}

		raceRow := findOutlineRow(schema, "name", "child_race")
		if raceRow < 0 {
			errs = append(errs, "natality@440 missing child_race")
		} else if _, ok, d := checkOutlineRowWrapped(schema, raceRow, "description", layoutLineBreakWord, 28); !ok {
			errs = append(errs, "natality@440 child_race: "+d)
		}

		errs = append(errs, headerProblems(s, "natality@440")...)

		if err := capturePane(s.Inspector.View, filepath.Join(dir, "pane-inspector-schema.png")); err != nil {
			errs = append(errs, "pane-inspector-schema.png: "+err.Error())
		} else {
			r.Screenshots = append(r.Screenshots, "pane-inspector-schema.png")
		}

		errs = append(errs, captureIconHover(s, dir, r)...)
		setInspectorWidth(s, layoutInspectorNarrow)
	})
	pumpMainLoop()

	onMain(func() {
		schema := s.Inspector.SchemaOutline()

		if colW, textW, found := appkit.OutlineHeaderGeometry(schema, "name"); !found || colW < math.Ceil(textW)+8 {
			errs = append(errs, fmt.Sprintf("natality@300 Field name header truncated: colW=%.1f textW=%.1f found=%v", colW, textW, found))
		}

		if raceRow := findOutlineRow(schema, "name", "child_race"); raceRow < 0 {
			errs = append(errs, "natality@300 missing child_race")
		} else if _, ok, d := checkOutlineRowWrapped(schema, raceRow, "description", layoutLineBreakWord, 28); !ok {
			errs = append(errs, "natality@300 child_race: "+d)
		}

		setInspectorWidth(s, layoutInspectorWide)
	})
	pumpMainLoop()

	return errs
}

func checkInspectorPageviewsSchema(s *ui.Shell) []string {
	pvTbl, err := (&app.FakeBackend{}).GetTable(context.Background(), bq.TableRef{
		Project: "bigquery-public-data", Dataset: "wikipedia", Table: "pageviews_2024",
	})
	if err != nil {
		return []string{"load pageviews_2024: " + err.Error()}
	}

	pvInfo := app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "wikipedia", Name: "pageviews_2024"}

	onMain(func() {
		s.Inspector.ShowTable(pvInfo, pvTbl)
		s.Inspector.SelectSegment(0)
		layoutWindow(s.Window)
	})
	pumpMainLoop()

	var errs []string

	onMain(func() {
		schema := s.Inspector.SchemaOutline()
		attrCol := objc.Msg(schema.View, "tableColumnWithIdentifier:", objc.String("attr"))
		if objc.Send[bool](attrCol, "isHidden") {
			errs = append(errs, "pageviews@440 Attr column unexpectedly hidden")
		}

		if !objc.Send[bool](schema.Scroll, "hasHorizontalScroller") {
			errs = append(errs, "pageviews@440: hasHorizontalScroller=false")
		}

		setInspectorWidth(s, layoutInspectorNarrow)
	})
	pumpMainLoop()

	onMain(func() {
		schema := s.Inspector.SchemaOutline()

		if colW, textW, found := appkit.OutlineHeaderGeometry(schema, "name"); !found || colW < math.Ceil(textW)+8 {
			errs = append(errs, fmt.Sprintf("pageviews@300 Field name header truncated: colW=%.1f textW=%.1f found=%v", colW, textW, found))
		}

		attrCol := objc.Msg(schema.View, "tableColumnWithIdentifier:", objc.String("attr"))
		if objc.Send[bool](attrCol, "isHidden") {
			errs = append(errs, "pageviews@300 Attr column unexpectedly hidden")
		}

		// The Attr column fits its widest code exactly and never truncates it.
		if dateRow := findOutlineRow(schema, "name", "datehour"); dateRow < 0 {
			errs = append(errs, "pageviews@300 missing datehour row")
		} else if g := appkit.OutlineRowGeometry(schema, dateRow, "attr"); !g.Found || !slices.Contains(strings.Split(g.Text, "+"), "P") {
			errs = append(errs, fmt.Sprintf("pageviews@300 datehour attr = %+v, want a P code", g))
		} else if aw := objc.Send[float64](attrCol, "width"); aw < appkit.TextWidth(g.Text, appkit.FontRegular) || aw > appkit.TextWidth(g.Text, appkit.FontRegular)+40 {
			errs = append(errs, fmt.Sprintf("pageviews@300 Attr width %.1f for %q: truncated or too wide", aw, g.Text))
		}

		setInspectorWidth(s, layoutInspectorWide)
	})
	pumpMainLoop()

	return errs
}

func checkInspectorValueTree(s *ui.Shell, dir string, r *layoutResult) []string {
	var errs []string

	onMain(func() {
		if cur := s.Results.Current(); cur != nil {
			if g := cur.Snapshot().Grid; g != nil {
				if first, ferr := g.FirstLine(2); ferr == nil {
					s.Results.InspectCell(int(first)+1, 7)
				}
			}
		}

		layoutWindow(s.Window)

		if ok, d := checkOutlineNoHorizontalOverflow(s.Inspector.ValuesOutline()); !ok {
			errs = append(errs, "values@440: "+d)
		}

		if err := capturePane(s.Inspector.View, filepath.Join(dir, "pane-inspector-value.png")); err != nil {
			errs = append(errs, "pane-inspector-value.png: "+err.Error())
		} else {
			r.Screenshots = append(r.Screenshots, "pane-inspector-value.png")
		}
	})

	return errs
}

func runBottomTabsAndToolbarChecks(s *ui.Shell, r *layoutResult) {
	onMain(func() {
		s.SetBillingProject(app.FakeProject)
		layoutWindow(s.Window)

		r.BottomTabsOK, r.BottomTabsDetail = checkBottomTabs(s, true)
		r.SidebarHeadOK, r.SidebarHeadDetail = checkSidebarHead(s)
	})

	// The toolbar must fit at 1280 pt whatever the smoke window's size.
	var origFrame appkit.Rect

	onMain(func() {
		origFrame = objc.Send[appkit.Rect](s.Window, "frame")
		h := appkit.ViewBounds(objc.Msg(s.Window, "contentView")).Size.Height
		appkit.WindowResize(s.Window, layoutToolbarWidth, h)
		layoutWindow(s.Window)
	})
	pumpMainLoop()

	onMain(func() {
		w := appkit.ViewBounds(objc.Msg(s.Window, "contentView")).Size.Width
		total, vis, overflowed := appkit.ToolbarOverflow(s.Window)
		r.ToolbarOK = math.Abs(w-layoutToolbarWidth) <= 1.5 && total >= 5 && vis == total && len(overflowed) == 0
		r.ToolbarDetail = fmt.Sprintf("toolbar@%.0f total=%d visible=%d hidden=%d (%v)", w, total, vis, len(overflowed), overflowed)

		objc.Msg(s.Window, "setFrame:display:", origFrame, true)
		layoutWindow(s.Window)
	})
}

// bottomTabCount is the number of bottom-pane tabs: Results, JSON,
// Chart, Lineage (on by default), Diags, Plan, Graph, Job and History.
const bottomTabCount = 9

func checkBottomTabs(s *ui.Shell, requireUnscrolled bool) (bool, string) {
	tabs := s.Tabs()
	n := tabs.SegmentCount()
	if n != bottomTabCount {
		return false, fmt.Sprintf("segment count=%d, want %d", n, bottomTabCount)
	}

	var segSum float64
	for i := range n {
		segSum += tabs.SegmentWidth(i)
	}

	tabsB := appkit.ViewBounds(tabs.View)
	if segSum > tabsB.Size.Width+1 {
		return false, fmt.Sprintf("sum(SegmentWidth)=%.1f > Tabs.View.Width=%.1f", segSum, tabsB.Size.Width)
	}

	for _, g := range appkit.SegmentedGeometry(tabs) {
		if g.Frame.Size.Width < math.Ceil(g.TextWidth)+layoutTabPadMin {
			return false, fmt.Sprintf("segment %q width %.1f < TextWidth %.1f + %.0f", g.Label, g.Frame.Size.Width, g.TextWidth, layoutTabPadMin)
		}
	}

	clip := objc.Msg(tabs.View, "superview")
	scroll := objc.Msg(clip, "superview")
	bottom := objc.Msg(scroll, "superview")
	bottomB := appkit.ViewBounds(bottom)
	scrollF := appkit.ViewFrameIn(scroll, bottom)
	if scrollF.Origin.X < 9.5 || scrollF.Origin.X+scrollF.Size.Width > bottomB.Size.Width-9.5 {
		return false, fmt.Sprintf("tabScroll frame %+v outside bottomPane %+v", scrollF, bottomB)
	}

	clipB := appkit.ViewBounds(clip)
	if clipB.Size.Height < tabsB.Size.Height-layoutBoundTol {
		return false, fmt.Sprintf("tabScroll NSClipView height %.1f < Tabs.View height %.1f", clipB.Size.Height, tabsB.Size.Height)
	}

	if hScroller := objc.Msg(scroll, "horizontalScroller"); appkit.IsVisible(hScroller) {
		sf := appkit.ViewFrameIn(hScroller, scroll)
		tf := appkit.ViewFrameIn(tabs.View, scroll)
		if sf.Origin.Y < tf.Origin.Y+tf.Size.Height-layoutBoundTol && sf.Origin.Y+sf.Size.Height > tf.Origin.Y+layoutBoundTol {
			return false, fmt.Sprintf("tabScroll horizontalScroller %+v occludes tabs %+v", sf, tf)
		}
	}

	if requireUnscrolled {
		tabF := appkit.ViewFrameIn(tabs.View, clip)
		if tabF.Origin.X < -layoutBoundTol || tabF.Origin.X+tabF.Size.Width > clipB.Size.Width+layoutBoundTol {
			return false, fmt.Sprintf("%d bottom tabs clipped by NSClipView: tabF=%+v clipB=%+v", n, tabF, clipB)
		}
	}

	return true, fmt.Sprintf("%d bottom tabs ok (sum=%.0f, clip=%.0f)", n, segSum, clipB.Size.Width)
}

func runHistoryNotesAndThemeChecks(s *ui.Shell, dir string, r *layoutResult) {
	var errs []string

	onMain(func() {
		s.SelectTab(ui.TabHistory)
		s.History.Shown()
		s.History.SetScope(ui.HistoryScopeMine)
	})
	waitMain(loadTimeout, func() bool { return len(s.History.Rows()) > 0 && !s.History.Model.Loading() })

	onMain(func() {
		layoutWindow(s.Window)

		if ok, d := checkHistoryHeader(s); !ok {
			errs = append(errs, "history@1280: "+d)
		}

		errs = append(errs, capturePaneTabs(s, dir, r)...)
		errs = append(errs, checkPlanAndGraphRuntime(s)...)
		errs = append(errs, checkCenteredNotes(s)...)
		errs = append(errs, checkPrefsMultiLineError(s)...)
		errs = append(errs, checkThemeGridScaling(s)...)
		s.SelectTab(ui.TabResults)
	})

	r.HistoryNotesThemeOK = len(errs) == 0
	if len(errs) == 0 {
		r.HistoryNotesThemeDetail = "History header, Plan/Graph boxes, 7 centered notes, prefs multi-line/CharWrap message, and theme GridSize scaling verified"
	} else {
		r.HistoryNotesThemeDetail = strings.Join(errs, "; ")
	}
}

func checkPlanAndGraphRuntime(s *ui.Shell) []string {
	var errs []string

	if rows := s.Plan.Rows(); rows < 1 {
		errs = append(errs, fmt.Sprintf("Plan.Rows() = %d, want >= 1", rows))
	}

	l := s.Graph.Layout()
	if len(l.Nodes) == 0 {
		return append(errs, "Graph.Layout() has 0 nodes")
	}

	nodes := make([]*plan.Node, 0, len(l.Nodes))
	for _, n := range l.Nodes {
		nodes = append(nodes, n)

		if n.X < -layoutBoundTol || n.Y < -layoutBoundTol ||
			n.X+l.NodeW > l.Width+layoutBoundTol ||
			n.Y+l.NodeH > l.Height+layoutBoundTol {
			errs = append(errs, fmt.Sprintf("graph stage %d (%v,%v) exceeds canvas %.0fx%.0f", n.ID, n.X, n.Y, l.Width, l.Height))
		}
	}

	for i := range nodes {
		for j := i + 1; j < len(nodes); j++ {
			a, b := nodes[i], nodes[j]
			overlapX := a.X < b.X+l.NodeW-layoutBoundTol && b.X < a.X+l.NodeW-layoutBoundTol
			overlapY := a.Y < b.Y+l.NodeH-layoutBoundTol && b.Y < a.Y+l.NodeH-layoutBoundTol

			if overlapX && overlapY {
				errs = append(errs, fmt.Sprintf("graph stage %d overlaps stage %d", a.ID, b.ID))
			}
		}
	}

	return errs
}

func capturePaneTabs(s *ui.Shell, dir string, r *layoutResult) []string {
	var errs []string

	const noScope = -1

	tabs := []struct {
		tab, scope int
		view       objc.ID
		name       string
	}{
		{ui.TabHistory, ui.HistoryScopeMine, s.History.View, "pane-history.png"},
		{ui.TabPlan, noScope, s.Plan.View, "pane-plan.png"},
		{ui.TabGraph, noScope, s.Graph.View, "pane-graph.png"},
		{ui.TabJob, noScope, s.Job.View, "pane-job.png"},
		{ui.TabHistory, ui.HistoryScopeRuns, s.History.View, "pane-runs.png"},
	}

	defer s.History.SetScope(ui.HistoryScopeMine)

	for _, tc := range tabs {
		s.SelectTab(tc.tab)

		if tc.scope != noScope {
			s.History.SetScope(tc.scope)
		}

		layoutWindow(s.Window)

		if err := capturePane(tc.view, filepath.Join(dir, tc.name)); err != nil {
			errs = append(errs, tc.name+": "+err.Error())
		} else {
			r.Screenshots = append(r.Screenshots, tc.name)
		}
	}

	return errs
}

func checkCenteredNotes(s *ui.Shell) []string {
	var errs []string

	// The runs note sits in History's Runs scope: show it so it has a frame.
	// The jobs note keeps the text and frame it got in My jobs ("Loading
	// jobs…").
	s.SelectTab(ui.TabHistory)
	s.History.SetScope(ui.HistoryScopeMine)
	layoutWindow(s.Window)
	s.History.SetScope(ui.HistoryScopeRuns)
	layoutWindow(s.Window)

	defer s.History.SetScope(ui.HistoryScopeMine)

	notes := []struct {
		name   string
		parent objc.ID
		view   objc.ID
	}{
		{"results.empty", s.Results.View, s.Results.EmptyView()},
		{"json.note", s.JSON.View, s.JSON.NoteView()},
		{"plan.note", s.Plan.View, s.Plan.NoteView()},
		{"graph.note", s.Graph.View, s.Graph.NoteView()},
		{"job.note", s.Job.View, s.Job.NoteView()},
		{"runs.note", s.Runs.View, s.Runs.NoteView()},
		{"history.note", s.History.View, s.History.NoteView()},
		{"diags.note", s.Diags.View, s.Diags.NoteView()},
		{"inspector.status", s.Inspector.View, s.Inspector.StatusView()},
	}

	for _, n := range notes {
		if got := objc.Send[int64](n.view, "alignment"); got != appkit.TextAlignmentCenter {
			errs = append(errs, fmt.Sprintf("%s alignment=%d want %d", n.name, got, appkit.TextAlignmentCenter))
		}

		pb := appkit.ViewBounds(n.parent)
		lf := appkit.ViewFrameIn(n.view, n.parent)
		if lf.Size.Width > 0 && (lf.Origin.X < 12-layoutBoundTol || lf.Origin.X+lf.Size.Width > pb.Size.Width-12+layoutBoundTol) {
			errs = append(errs, fmt.Sprintf("%s frame %+v outside [12, %.0f]", n.name, lf, pb.Size.Width-12))
		}
	}

	return errs
}

func checkPrefsMultiLineError(s *ui.Shell) []string {
	var errs []string

	s.ShowPreferences()
	pw := s.PreferencesWindow()
	msg := s.PreferencesMessageView()
	s.SetPreferencesMessage("✕ Invalid preference configuration: cost warning threshold must be a positive dollar amount such as 1.50 or blank to disable. Please review all fields.")
	layoutWindow(pw)

	cv := objc.Msg(pw, "contentView")
	cvB := appkit.ViewBounds(cv)
	msgF := appkit.ViewFrameIn(msg, cv)

	if msgF.Size.Height <= appkit.MeasureText(msg, 0).Height {
		errs = append(errs, fmt.Sprintf("prefs message did not wrap (h=%v)", msgF.Size.Height))
	}

	for _, sub := range objc.ArrayItems(objc.Msg(cv, "subviews")) {
		sf := appkit.ViewFrameIn(sub, cv)
		if sf.Origin.Y < -layoutBoundTol || sf.Origin.Y+sf.Size.Height > cvB.Size.Height+layoutBoundTol {
			errs = append(errs, fmt.Sprintf("prefs subview %+v exceeds content bounds %+v", sf, cvB))
		}
	}

	s.SetPreferencesMessage("✕ default dataset: invalid_very_long_project_and_dataset_identifier_without_spaces_2026")
	layoutWindow(pw)

	if got := objc.Send[int64](msg, "lineBreakMode"); got != layoutLineBreakChar {
		errs = append(errs, fmt.Sprintf("prefs long token lineBreakMode = %d, want %d", got, layoutLineBreakChar))
	}

	charF := appkit.ViewFrameIn(msg, cv)
	if charF.Size.Height <= appkit.MeasureText(msg, 0).Height || charF.Origin.X+charF.Size.Width > cvB.Size.Width+layoutBoundTol {
		errs = append(errs, fmt.Sprintf("prefs long token frame %+v invalid inside %+v", charF, cvB))
	}

	objc.Msg(pw, "orderOut:", objc.Nil)

	return errs
}

func checkThemeGridScaling(s *ui.Shell) []string {
	var errs []string

	base := theme.Find(s.Themes, theme.DefaultName)
	if base == nil {
		return []string{"missing default theme"}
	}

	large := *base
	large.Name = "SmokeLargeGrid"
	large.Fonts.GridSize = layoutThemeGridSize
	s.Themes = append(s.Themes, &large)
	s.ApplyTheme("SmokeLargeGrid")

	for name, tbl := range map[string]*appkit.Table{
		"Results": s.Results.Table,
		"JSON":    s.JSON.Table,
		"History": s.History.Table,
		"Runs":    s.Runs.Table,
		"Diags":   s.Diags.Table,
		"Preview": s.Inspector.PreviewPane().Table,
	} {
		if rh := objc.Send[float64](tbl.View, "rowHeight"); rh < layoutThemeMinRowH {
			errs = append(errs, fmt.Sprintf("%s rowHeight=%v < %v", name, rh, layoutThemeMinRowH))
		}
	}

	s.ApplyTheme(theme.DefaultName)

	return errs
}

func checkHistoryHeader(s *ui.Shell) (bool, string) {
	scope, refresh, count, search := s.History.HeaderViews()
	if cw := appkit.ViewBounds(count).Size.Width; cw < 40 {
		return false, fmt.Sprintf("count width=%v < 40", cw)
	}

	for _, g := range appkit.SegmentedGeometry(scope) {
		if g.Frame.Size.Width < math.Ceil(g.TextWidth)+14 {
			return false, fmt.Sprintf("history scope %q width %.1f < TextWidth %.1f + 14", g.Label, g.Frame.Size.Width, g.TextWidth)
		}
	}

	help, _ := s.History.HelpButton()

	// Within the header's row, which scrolls sideways when the tab is
	// narrower than it.
	row := objc.Msg(s.History.Header(), "documentView")

	return checkNoOverlap(row, []objc.ID{scope.View, refresh, count, search, help}, []string{"scope", "refresh", "count", "search", "help"})
}

func runNarrowWindowChecks(s *ui.Shell, origFrame appkit.Rect, r *layoutResult) {
	restoreWideLayout(s)

	onMain(func() {
		appkit.WindowResize(s.Window, layoutNarrowWidth, layoutNarrowHeight)
		layoutWindow(s.Window)
	})
	pumpMainLoop()

	var errs []string

	onMain(func() {
		errs = verifyNarrowLayout(s)
		objc.Msg(s.Window, "setFrame:display:", origFrame, true)
		setInspectorWidth(s, layoutInspectorWide)
		s.SelectTab(ui.TabResults)
		layoutWindow(s.Window)
	})

	restoreWideLayout(s)

	r.NarrowWindowOK = len(errs) == 0
	if len(errs) == 0 {
		r.NarrowWindowDetail = "900x600 narrow window containment, non-overlap, split panes, bottom tabs (job tree folded: all fit; unfolded: the picked tab in view), schema header/rows, results status/gutter, editor bounds, explorer alignment, history header, toolbar, and status bar verified"
	} else {
		r.NarrowWindowDetail = strings.Join(errs, "; ")
	}
}

// splitWidths describes the main split view's panes for a failed size
// check: each pane's width and minimum thickness, the divider, and the
// window's minimum size.
func splitWidths(s *ui.Shell, items []objc.ID) string {
	parts := make([]string, 0, len(items)+2)

	for i, it := range items {
		vw := objc.Msg(objc.Msg(it, "viewController"), "view")
		parts = append(parts, fmt.Sprintf("pane%d %.1f (min %.1f, frame x %.1f)", i,
			appkit.ViewBounds(vw).Size.Width, objc.Send[float64](it, "minimumThickness"),
			objc.Send[appkit.Rect](vw, "frame").Origin.X))
	}

	parts = append(parts,
		fmt.Sprintf("divider %.1f", objc.Send[float64](objc.Msg(s.Split, "splitView"), "dividerThickness")),
		fmt.Sprintf("window minSize %+v", objc.Send[appkit.Size](s.Window, "contentMinSize")))

	return strings.Join(parts, ", ")
}

func verifyNarrowLayout(s *ui.Shell) []string {
	var errs []string

	items := objc.ArrayItems(objc.Msg(s.Split, "splitViewItems"))

	cvB := appkit.ViewBounds(objc.Msg(s.Window, "contentView"))
	if math.Abs(cvB.Size.Width-layoutNarrowWidth) > 1.5 || math.Abs(cvB.Size.Height-layoutNarrowHeight) > 1.5 {
		errs = append(errs, fmt.Sprintf("contentView size=%.0fx%.0f want 900x600 (%s)", cvB.Size.Width, cvB.Size.Height, splitWidths(s, items)))
	}
	var contentView objc.ID

	for idx, name := range []string{"sidebar", "content", "inspector"} {
		if idx >= len(items) {
			break
		}

		vw := objc.Msg(objc.Msg(items[idx], "viewController"), "view")
		if name == "content" {
			contentView = vw
		}

		if w := appkit.ViewBounds(vw).Size.Width; w <= 36 {
			errs = append(errs, fmt.Sprintf("%s pane width=%v <= 36", name, w))
		}
	}

	// At 900x600 (400 pt center pane), tabScroll may scroll horizontally;
	// every tab stays reachable with the job tree folded and unfolded.
	folded := s.JobList().Folded()
	s.JobList().SetFolded(true)
	layoutWindow(s.Window)

	if ok, d := checkBottomTabs(s, false); !ok {
		errs = append(errs, "tabs@900x600: "+d)
	}

	errs = append(errs, checkNarrowTabsVisible(s, "tree folded@900x600")...)
	errs = append(errs, checkNarrowTreeOpen(s)...)
	s.JobList().SetFolded(folded)
	layoutWindow(s.Window)

	errs = append(errs, checkNarrowToolbar(s)...)
	errs = append(errs, checkNarrowSchema(s)...)
	errs = append(errs, checkNarrowResults(s)...)
	errs = append(errs, checkNarrowEditor(s, contentView)...)
	errs = append(errs, checkNarrowExplorer(s)...)
	errs = append(errs, checkStatusBar(s)...)

	s.SelectTab(ui.TabDiags)
	layoutWindow(s.Window)

	if ok, d := checkDiagsHeader(s); !ok {
		errs = append(errs, "diags@900x600: "+d)
	}

	s.SelectTab(ui.TabHistory)
	layoutWindow(s.Window)

	if ok, d := checkHistoryHeader(s); !ok {
		errs = append(errs, "history@900x600: "+d)
	}

	s.SelectTab(ui.TabResults)

	return errs
}

// sidebarNoteID is the view ID of the note under the sidebar's Search
// field.
const sidebarNoteID = "sidebar-search-note"

// checkSidebarHead verifies the unified sidebar's filter field heads the
// sidebar, with no billing project picker (the status bar has it): the
// sidebar holds exactly five views, the Search field, its "?" button, the
// star button, the note under the field (hidden while it has nothing to
// say) and the outline, and no pop-up.
func checkSidebarHead(s *ui.Shell) (ok bool, detail string) {
	tabs := s.SidebarHead()
	t := appkit.ViewFrameIn(tabs, objc.Nil)
	subviews := objc.ArrayItems(objc.Msg(objc.Msg(tabs, "superview"), "subviews"))
	help, _ := s.SidebarHelp()
	star := s.SidebarStar()

	popups, known, notes := 0, 0, 0

	for _, v := range subviews {
		if objc.Send[bool](v, "isKindOfClass:", objc.Cls("NSPopUpButton")) {
			popups++
		}

		switch {
		case v == tabs || v == help || v == star:
			known++
		case objc.GoString(objc.Msg(v, "identifier")) == sidebarNoteID:
			notes++
		}
	}

	// The three head views and the note are named; the fifth is the
	// outline. Anything else, such as a project picker, fails the count.
	ok = appkit.IsVisible(tabs) && t.Size.Height > 0 && appkit.IsVisible(star) && appkit.IsVisible(help) &&
		len(subviews) == 5 && known == 3 && notes == 1 && popups == 0

	return ok, fmt.Sprintf("filter visible %v frame %+v; help visible %v; sidebar subviews %d (head %d, note %d), pop-ups %d",
		appkit.IsVisible(tabs), t, appkit.IsVisible(help), len(subviews), known, notes, popups)
}

func checkDiagsHeader(s *ui.Shell) (bool, string) {
	count, fixBtn, copyBtn, search := s.Diags.HeaderViews()

	return checkNoOverlap(s.Diags.View, []objc.ID{count, fixBtn, copyBtn, search}, []string{"count", "fix", "copy", "search"})
}

// checkNarrowTreeOpen unfolds the job tree beside the tabs at 900x600:
// the tab bar may then scroll, but every tab stays reachable and the
// picked one is always scrolled into view.
func checkNarrowTreeOpen(s *ui.Shell) []string {
	s.JobList().SetFolded(false)
	layoutWindow(s.Window)

	return checkNarrowTabsVisible(s, "tree open@900x600")
}

func checkNarrowTabsVisible(s *ui.Shell, where string) []string {
	var errs []string

	tabs := s.Tabs()
	clip := objc.Msg(tabs.View, "superview")

	for _, id := range []int{ui.TabResults, ui.TabJSON, ui.TabChart, ui.TabLineage, ui.TabDiags, ui.TabPlan, ui.TabGraph, ui.TabJob, ui.TabHistory} {
		s.SelectTab(id)
		layoutWindow(s.Window)

		seg := int(objc.Send[int64](tabs.View, "selectedSegment"))
		geo := appkit.SegmentedGeometry(tabs)

		if seg < 0 || seg >= len(geo) {
			continue
		}

		vis := appkit.ViewBounds(clip)
		f := geo[seg].Frame

		if f.Origin.X < vis.Origin.X-layoutBoundTol || f.Origin.X+f.Size.Width > vis.Origin.X+vis.Size.Width+layoutBoundTol {
			errs = append(errs, fmt.Sprintf("%s: picked tab %q %+v outside the tab bar's view %+v", where, geo[seg].Label, f, vis))
		}
	}

	s.SelectTab(ui.TabResults)

	return errs
}

func checkNarrowToolbar(s *ui.Shell) []string {
	_, vis, over := appkit.ToolbarOverflow(s.Window)
	if vis < 5 {
		return []string{fmt.Sprintf("toolbar@900x600 visible=%d < 5 over=%v", vis, over)}
	}

	if len(over) > 0 {
		return []string{fmt.Sprintf("toolbar@900x600 items overflowed: %v", over)}
	}

	return nil
}

func checkNarrowSchema(s *ui.Shell) []string {
	var errs []string

	schema := s.Inspector.SchemaOutline()
	if !objc.Send[bool](schema.Scroll, "hasHorizontalScroller") {
		errs = append(errs, "schema@900x600: hasHorizontalScroller=false")
	}

	if colW, textW, found := appkit.OutlineHeaderGeometry(schema, "name"); !found || colW < math.Ceil(textW)+8 {
		errs = append(errs, fmt.Sprintf("schema@900x600 Field name header truncated: colW=%.1f textW=%.1f found=%v", colW, textW, found))
	}

	for _, fieldName := range []string{"repository", "created_at"} {
		row := findOutlineRow(schema, "name", fieldName)
		if row < 0 {
			continue
		}

		g := appkit.OutlineRowGeometry(schema, row, "name")
		if g.Found && g.RowBounds.Size.Height > g.SingleLineSize.Height+10 {
			errs = append(errs, fmt.Sprintf("schema@900x600 field %q wrapped unnecessarily (rowH=%.1f singleH=%.1f)", fieldName, g.RowBounds.Size.Height, g.SingleLineSize.Height))
		}
	}

	return errs
}

func checkNarrowResults(s *ui.Shell) []string {
	var errs []string

	s.SelectTab(ui.TabResults)
	layoutWindow(s.Window)

	statusV := s.Results.StatusView()
	if ok, d := checkContainment(s.Results.View, statusV, 8); !ok {
		errs = append(errs, "results.status@900x600: "+d)
	}

	if ok, d := checkTextFits(statusV, 0); !ok {
		errs = append(errs, "results.status@900x600 fit: "+d)
	}

	stB := appkit.ViewBounds(statusV)
	single := appkit.MeasureText(statusV, 0)
	if stB.Size.Height > single.Height+2.5 {
		errs = append(errs, fmt.Sprintf("results.status@900x600 wrapped to multiple lines (h=%.1f single=%.1f text=%q)", stB.Size.Height, single.Height, s.Results.StatusText()))
	}

	tblScroll := s.Results.Table.Scroll
	if ok, d := checkContainment(s.Results.View, tblScroll, 0); !ok {
		errs = append(errs, "results.table@900x600: "+d)
	}

	colIdx := objc.Send[int64](s.Results.Table.View, "columnWithIdentifier:", objc.String("__row"))
	if colIdx < 0 {
		errs = append(errs, "results.table@900x600 missing __row gutter column")
	}

	return errs
}

func checkNarrowEditor(s *ui.Shell, contentView objc.ID) []string {
	if contentView == objc.Nil {
		return []string{"editor@900x600 missing contentView"}
	}

	edF := appkit.ViewFrameIn(s.Editor.Web.View, contentView)
	if edF.Size.Width < 200 || edF.Size.Height < 100 {
		return []string{fmt.Sprintf("editor@900x600 frame too small: %+v", edF)}
	}

	return nil
}

func checkNarrowExplorer(s *ui.Shell) []string {
	var errs []string

	// The unified sidebar holds the explorer: its outline must not overflow,
	// and its Search field and star must not overlap.
	if ok, d := checkOutlineNoHorizontalOverflow(s.SidebarOutline()); !ok {
		errs = append(errs, "sidebar@900x600: "+d)
	}

	search, star := s.SidebarHead(), s.SidebarStar()
	help, _ := s.SidebarHelp()
	if ok, d := checkNoOverlap(objc.Msg(search, "superview"), []objc.ID{search, help, star}, []string{"sidebar.search", "sidebar.help", "sidebar.star"}); !ok {
		errs = append(errs, "sidebar.header@900x600: "+d)
	}

	return errs
}

func restoreWideLayout(s *ui.Shell) {
	tbl, err := (&app.FakeBackend{}).GetTable(context.Background(), bq.TableRef{
		Project: "bigquery-public-data", Dataset: "samples", Table: "github_nested",
	})

	onMain(func() {
		if err == nil {
			info := app.ObjectInfo{Kind: app.KindTable, Project: "bigquery-public-data", Dataset: "samples", Name: "github_nested"}
			s.Inspector.ShowTable(info, tbl)
			s.Inspector.SelectSegment(0)
		}

		if cur := s.Results.Current(); cur != nil {
			if g := cur.Snapshot().Grid; g != nil && len(g.Columns()) > 0 {
				s.Results.Table.ScrollToColumn("c" + strconv.Itoa(len(g.Columns())-1))
			}
		}

		layoutWindow(s.Window)
	})
}

func layoutChecks(rep *Report, r layoutResult) {
	rep.check("table-rendered-cells-nested", r.NestedRenderedOK, "%s", r.NestedRenderedDetail)
	rep.check("inspector-wrap-resize-440-300", r.InspectorWrapOK, "%s", r.InspectorWrapDetail)
	rep.check("inspector-segments", r.InspectorSegOK, "%s", r.InspectorSegDetail)
	rep.check("bottom-tabs-fit", r.BottomTabsOK, "%s", r.BottomTabsDetail)
	rep.check("toolbar-layout", r.ToolbarOK, "%s", r.ToolbarDetail)
	rep.check("sidebar-no-project-picker", r.SidebarHeadOK, "%s", r.SidebarHeadDetail)
	rep.check("history-notes-theme-layout", r.HistoryNotesThemeOK, "%s", r.HistoryNotesThemeDetail)
	rep.check("narrow-window-900x600", r.NarrowWindowOK, "%s", r.NarrowWindowDetail)
	rep.Screenshots = append(rep.Screenshots, r.Screenshots...)
}

func setInspectorWidth(s *ui.Shell, width float64) {
	outer := objc.Msg(s.Split, "splitView")
	totalW := appkit.ViewBounds(outer).Size.Width
	if totalW > width {
		objc.Msg(outer, "setPosition:ofDividerAtIndex:", totalW-width, int64(1))
	}

	layoutWindow(s.Window)
}

func layoutWindow(win objc.ID) {
	if win == objc.Nil {
		return
	}

	cv := objc.Msg(win, "contentView")
	if cv == objc.Nil {
		return
	}

	target := objc.Msg(cv, "superview")
	if target == objc.Nil {
		target = cv
	}

	objc.Msg(target, "layoutSubtreeIfNeeded")
	objc.Msg(target, "displayIfNeeded")
}

func pumpMainLoop() {
	onMain(func() {})
	time.Sleep(50 * time.Millisecond)
	onMain(func() {})
}

func capturePane(view objc.ID, path string) error {
	if view == objc.Nil {
		return fmt.Errorf("nil view for %s", filepath.Base(path))
	}

	objc.Msg(view, "layoutSubtreeIfNeeded")
	objc.Msg(view, "displayIfNeeded")

	return appkit.WritePNG(view, path)
}

func forceTableCell(t *appkit.Table, row int, colID string) {
	colIdx := objc.Send[int64](t.View, "columnWithIdentifier:", objc.String(colID))
	if colIdx < 0 {
		return
	}

	objc.Msg(t.View, "scrollRowToVisible:", int64(row))
	objc.Msg(t.View, "scrollColumnToVisible:", colIdx)
	objc.Msg(t.View, "viewAtColumn:row:makeIfNecessary:", colIdx, int64(row), true)
	objc.Msg(t.View, "layoutSubtreeIfNeeded")
}

func findOutlineRow(o *appkit.Outline, colID, want string) int {
	n := int(o.Rows())
	colIdx := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(colID))

	for row := range n {
		objc.Msg(o.View, "scrollRowToVisible:", int64(row))
		objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", colIdx, int64(row), true)

		g := appkit.OutlineRowGeometry(o, row, colID)
		if g.Found && g.Text == want {
			return row
		}
	}

	return -1
}

func checkOutlineRowWrapped(o *appkit.Outline, row int, colID string, wantBreak int, minHeight float64) (appkit.RowCellGeom, bool, string) {
	colIdx := objc.Send[int64](o.View, "columnWithIdentifier:", objc.String(colID))
	objc.Msg(o.View, "scrollRowToVisible:", int64(row))
	objc.Msg(o.View, "viewAtColumn:row:makeIfNecessary:", colIdx, int64(row), true)

	g := appkit.OutlineRowGeometry(o, row, colID)
	if !g.Found {
		return g, false, fmt.Sprintf("cell (%d,%s) not found", row, colID)
	}

	if g.UsesSingleLine {
		return g, false, "usesSingleLineMode=true"
	}

	if g.MaxLines != 0 {
		return g, false, fmt.Sprintf("maximumNumberOfLines=%d want 0", g.MaxLines)
	}

	if g.LineBreakMode != wantBreak {
		return g, false, fmt.Sprintf("lineBreakMode=%d want %d", g.LineBreakMode, wantBreak)
	}

	if g.RowBounds.Size.Height <= minHeight || g.RowBounds.Size.Height <= g.SingleLineSize.Height+10 {
		return g, false, fmt.Sprintf("row height=%.1f (single=%.1f) want > %.1f", g.RowBounds.Size.Height, g.SingleLineSize.Height, minHeight)
	}

	if g.WrappedSize.Height > g.TextFrame.Size.Height+2 {
		return g, false, fmt.Sprintf("clipped wrapped=%.1f > textFrame=%.1f", g.WrappedSize.Height, g.TextFrame.Size.Height)
	}

	return g, true, ""
}

func checkOutlineNoHorizontalOverflow(o *appkit.Outline) (bool, string) {
	if objc.Send[bool](o.Scroll, "hasHorizontalScroller") {
		return false, "hasHorizontalScroller=true"
	}

	contentW := objc.Send[appkit.Rect](objc.Msg(o.Scroll, "contentView"), "bounds").Size.Width
	docW := appkit.ViewBounds(o.View).Size.Width

	if docW > contentW+1.5 {
		return false, fmt.Sprintf("docW=%.1f > contentW=%.1f", docW, contentW)
	}

	return true, ""
}

func checkContainment(parent, child objc.ID, inset float64) (bool, string) {
	pb := appkit.ViewBounds(parent)
	cf := appkit.ViewFrameIn(child, parent)

	if cf.Origin.X < inset-layoutInsetTol ||
		cf.Origin.X+cf.Size.Width > pb.Size.Width-inset+layoutInsetTol ||
		cf.Origin.Y < -layoutBoundTol ||
		cf.Origin.Y+cf.Size.Height > pb.Size.Height+layoutBoundTol {
		return false, fmt.Sprintf("frame %+v outside parent %+v (inset %.0f)", cf, pb, inset)
	}

	return true, ""
}

func checkNoOverlap(parent objc.ID, views []objc.ID, names []string) (bool, string) {
	pb := appkit.ViewBounds(parent)
	rects := make([]appkit.Rect, len(views))

	for i, v := range views {
		r := appkit.ViewFrameIn(v, parent)
		rects[i] = r

		if r.Origin.X < -layoutBoundTol || r.Origin.Y < -layoutBoundTol ||
			r.Origin.X+r.Size.Width > pb.Size.Width+layoutBoundTol ||
			r.Origin.Y+r.Size.Height > pb.Size.Height+layoutBoundTol {
			return false, fmt.Sprintf("%s frame %+v outside parent %+v", names[i], r, pb)
		}
	}

	for i := range rects {
		for j := i + 1; j < len(rects); j++ {
			a, b := rects[i], rects[j]
			overlapX := a.Origin.X < b.Origin.X+b.Size.Width-layoutBoundTol && b.Origin.X < a.Origin.X+a.Size.Width-layoutBoundTol
			overlapY := a.Origin.Y < b.Origin.Y+b.Size.Height-layoutBoundTol && b.Origin.Y < a.Origin.Y+a.Size.Height-layoutBoundTol

			if overlapX && overlapY {
				return false, fmt.Sprintf("%s (%+v) overlaps %s (%+v)", names[i], a, names[j], b)
			}
		}
	}

	return true, ""
}

func checkTextFits(tf objc.ID, maxWidth float64) (bool, string) {
	b := appkit.ViewBounds(tf)
	w := maxWidth
	if w <= 0 {
		w = b.Size.Width
	}

	measured := appkit.MeasureText(tf, w)
	if measured.Height > b.Size.Height+2.5 {
		return false, fmt.Sprintf("measured=%.1f > bounds=%.1f", measured.Height, b.Size.Height)
	}

	return true, ""
}
