//go:build darwin

package ui

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/objc"
)

const longChild = "a_rather_long_nested_child_field_name"

// schemaPane builds an inspector in a 440pt window showing v.
func schemaPane(t *testing.T, name string, v any) *InspectorPane {
	t.Helper()

	var p *InspectorPane

	onMain(t, func() {
		p = newInspectorPane(nil, &app.FakeBackend{})
		win := appkit.NewWindow("schema-"+name, appkit.MakeRect(0, 0, 440, 640))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
		appkit.WindowResize(win, 440, 640)

		info := app.ObjectInfo{Kind: app.KindTable, Project: "p", Dataset: "d", Name: name}
		p.current = info
		p.apply(p.gen, info, v, nil)
		p.SelectSegment(segSchema)
		appkit.WindowResize(win, 440, 640)
	})
	pumpMain(t)

	return p
}

// settleSchema lets queued main-thread work (the refit, then the row
// height pass after the columns resize) and a layout cycle run.
func settleSchema(t *testing.T) {
	t.Helper()

	pumpMain(t)
	time.Sleep(100 * time.Millisecond)
	pumpMain(t)
}

func columnHidden(p *InspectorPane, id string) bool {
	return objc.Send[bool](objc.Msg(p.schema.View, "tableColumnWithIdentifier:", objc.String(id)), "isHidden")
}

func columnWidth(p *InspectorPane, id string) float64 { return p.schema.ColumnWidth(id) }

// assertNamesOnOneLine checks no field row wraps: with automatic row
// heights a wrapped cell makes its row taller than a one-line row (the
// fixtures have room for every cell on one line). Group rows are skipped.
func assertNamesOnOneLine(t *testing.T, p *InspectorPane, label string) {
	t.Helper()

	p.schema.InvalidateRowHeights()

	heights := map[string]float64{}
	lowest := math.Inf(1)

	for row := range int(p.schema.Rows()) {
		item := objc.Uint64(objc.Msg(p.schema.View, "itemAtRow:", int64(row)))
		if f := p.schemaSrc.fields[item]; f == nil || f.Group {
			continue
		}

		g := inspectOutlineCell(p.schema, row, "name")
		heights[g.Text] = g.RowBounds.Size.Height
		lowest = min(lowest, g.RowBounds.Size.Height)
	}

	for name, h := range heights {
		if h > lowest+0.5 {
			t.Errorf("%s: %q row is %.0fpt tall, one line is %.0fpt: a cell wraps", label, name, h, lowest)
		}
	}
}

func TestSchemaColumnsHideEmptyAndFollowExpansion(t *testing.T) {
	tbl := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "nested"},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "id", Type: "INTEGER", Description: "Row id"},
			{Name: "payload", Type: "RECORD", Description: "Nested values", Fields: []*bigquery.TableFieldSchema{
				{Name: longChild, Type: "STRING"},
				{Name: "n", Type: "INTEGER"},
			}},
		}},
	}
	p := schemaPane(t, "nested", tbl)

	var narrow, wide float64

	var item uint64

	onMain(t, func() {
		// No field is REQUIRED, REPEATED or a key: Attr is empty.
		if !columnHidden(p, "attr") || columnHidden(p, "type") || columnHidden(p, "description") {
			t.Errorf("hidden: attr %v type %v description %v, want only attr",
				columnHidden(p, "attr"), columnHidden(p, "type"), columnHidden(p, "description"))
		}

		narrow = columnWidth(p, "name")
		assertNamesOnOneLine(t, p, "collapsed")

		row := findOutlineRowByKey(p.schema, "name", "payload")
		item = objc.Uint64(objc.Msg(p.schema.View, "itemAtRow:", int64(row)))
		p.schema.Expand(item, false)
	})
	// The refit runs once the expansion settles.
	settleSchema(t)

	onMain(t, func() {
		wide = columnWidth(p, "name")
		if wide <= narrow {
			t.Errorf("Field name width %.0f after expanding, want > %.0f (collapsed)", wide, narrow)
		}

		assertNamesOnOneLine(t, p, "expanded")
		if !objc.Send[bool](p.schema.Scroll, "hasHorizontalScroller") {
			t.Error("schema outline expected hasHorizontalScroller == true")
		}
		p.schema.Collapse(item, false)
	})
	settleSchema(t)

	onMain(t, func() {
		if w := columnWidth(p, "name"); math.Abs(w-narrow) > 0.5 {
			t.Errorf("Field name width %.0f after collapsing, want %.0f", w, narrow)
		}
	})
}

func TestSchemaColumnsWithoutDescriptionsStayFixedOnResize(t *testing.T) {
	m, err := (&app.FakeBackend{}).GetModel(context.Background(),
		bq.ObjectRef{Project: "bigquery-public-data", Dataset: "ml_datasets", Table: "bqml_kmeans_model"})
	if err != nil {
		t.Fatal(err)
	}

	p := schemaPane(t, "model", m)

	var nameAt440, typeAt440 float64

	onMain(t, func() {
		if !columnHidden(p, "description") || !columnHidden(p, "attr") {
			t.Errorf("description hidden %v, attr hidden %v; want both hidden", columnHidden(p, "description"), columnHidden(p, "attr"))
		}

		nameAt440, typeAt440 = columnWidth(p, "name"), columnWidth(p, "type")
		assertNamesOnOneLine(t, p, "model")

		// Resizing the panel alone does not change Field name or Type widths.
		win := objc.Msg(p.View, "window")
		appkit.WindowResize(win, 760, 640)
	})
	settleSchema(t)

	onMain(t, func() {
		if got := columnWidth(p, "name"); math.Abs(got-nameAt440) > 0.5 {
			t.Errorf("name width after widening pane = %.1f, want %.1f", got, nameAt440)
		}

		if got := columnWidth(p, "type"); math.Abs(got-typeAt440) > 0.5 {
			t.Errorf("type width after widening pane = %.1f, want %.1f", got, typeAt440)
		}
	})
}

func TestSchemaColumnsCappedAutoFitAndPanelResize(t *testing.T) {
	longName := strings.Repeat("very_long_field_segment_", 6) // > 1000 px un-capped
	longDesc := strings.Repeat("Detailed business description for column. ", 12)
	tbl := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "capped"},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: longName, Type: "STRING", Mode: "REQUIRED", Description: longDesc},
			{Name: "id", Type: "INTEGER", Mode: "NULLABLE", Description: "Row id"},
		}},
	}
	p := schemaPane(t, "capped", tbl)

	var (
		nameW, typeW, attrW, descAt440, fullDesc float64
		win                                      objc.ID
	)

	onMain(t, func() {
		win = objc.Msg(p.View, "window")
		if !objc.Send[bool](p.schema.Scroll, "hasHorizontalScroller") {
			t.Error("schema outline expected hasHorizontalScroller == true")
		}

		raw := p.schema.ContentWidths()
		fullDesc = raw["description"]
		nameW, typeW, attrW, descAt440 = columnWidth(p, "name"), columnWidth(p, "type"), columnWidth(p, "attr"), columnWidth(p, "description")

		// Default caps keep a 1,000+ px field name and long description sensible.
		nameCap := p.schemaFit.scaledCap(schemaColumnMax["name"])
		descCap := p.schemaFit.scaledCap(schemaColumnMax["description"])

		if raw["name"] <= nameCap+100 {
			t.Errorf("fixture longName raw width = %.0f, expected well above cap %.0f", raw["name"], nameCap)
		}

		if math.Abs(nameW-nameCap) > 1 {
			t.Errorf("capped name width = %.1f, want %.1f", nameW, nameCap)
		}

		if math.Abs(descAt440-descCap) > 1 {
			t.Errorf("capped description width at 440 = %.1f, want %.1f", descAt440, descCap)
		}

		// Narrowing panel to 300pt keeps every column width unchanged (scrolls horizontally).
		appkit.WindowResize(win, 300, 640)
	})
	settleSchema(t)

	onMain(t, func() {
		if math.Abs(columnWidth(p, "name")-nameW) > 0.5 ||
			math.Abs(columnWidth(p, "type")-typeW) > 0.5 ||
			math.Abs(columnWidth(p, "attr")-attrW) > 0.5 ||
			math.Abs(columnWidth(p, "description")-descAt440) > 0.5 {
			t.Errorf("narrowing pane changed columns: got (%.1f, %.1f, %.1f, %.1f), want (%.1f, %.1f, %.1f, %.1f)",
				columnWidth(p, "name"), columnWidth(p, "type"), columnWidth(p, "attr"), columnWidth(p, "description"),
				nameW, typeW, attrW, descAt440)
		}

		// Growing panel past sum of capped widths gives extra space only to Description.
		appkit.WindowResize(win, 820, 640)
	})
	settleSchema(t)

	onMain(t, func() {
		if math.Abs(columnWidth(p, "name")-nameW) > 0.5 ||
			math.Abs(columnWidth(p, "type")-typeW) > 0.5 ||
			math.Abs(columnWidth(p, "attr")-attrW) > 0.5 {
			t.Errorf("widening pane changed non-description columns: got (%.1f, %.1f, %.1f), want (%.1f, %.1f, %.1f)",
				columnWidth(p, "name"), columnWidth(p, "type"), columnWidth(p, "attr"), nameW, typeW, attrW)
		}

		descAt820 := columnWidth(p, "description")
		if descAt820 <= descAt440+50 {
			t.Errorf("description at 820 = %.1f, want > %.1f", descAt820, descAt440+50)
		}

		// Growing panel far beyond full description width stops Description at its full auto-fit width.
		appkit.WindowResize(win, 2600, 640)
	})
	settleSchema(t)

	onMain(t, func() {
		descAt2600 := columnWidth(p, "description")
		if math.Abs(descAt2600-fullDesc) > 2 {
			t.Errorf("description at 2600 = %.1f, want full auto-fit width %.1f", descAt2600, fullDesc)
		}

		if math.Abs(columnWidth(p, "name")-nameW) > 0.5 ||
			math.Abs(columnWidth(p, "type")-typeW) > 0.5 ||
			math.Abs(columnWidth(p, "attr")-attrW) > 0.5 {
			t.Errorf("non-description columns changed at 2600: got (%.1f, %.1f, %.1f), want (%.1f, %.1f, %.1f)",
				columnWidth(p, "name"), columnWidth(p, "type"), columnWidth(p, "attr"), nameW, typeW, attrW)
		}
	})
}

func TestSchemaHeaderDividerDoubleClick(t *testing.T) {
	longName := strings.Repeat("nested_field_segment_", 3) // ~400-500 px: > 260 cap, < 1200 explicit cap
	tbl := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "dblclick"},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: longName, Type: "TIMESTAMP", Mode: "REQUIRED", Description: "Short note"},
		}},
	}
	p := schemaPane(t, "dblclick", tbl)

	onMain(t, func() {
		raw := p.schema.ContentWidths()
		typeBefore := columnWidth(p, "type")
		descBefore := columnWidth(p, "description")

		// Narrow Type by hand, then double-click its right edge -> fits back to content.
		p.schema.SetColumnWidth("type", 40)
		p.schema.SetUserWidth("type", 40)
		objc.Msg(objc.Msg(objc.Msg(p.View, "window"), "contentView"), "layoutSubtreeIfNeeded")

		if !appkit.DoubleClickHeaderDivider(p.schema.View, "type") {
			t.Fatal("DoubleClickHeaderDivider(type) returned false")
		}

		if got := columnWidth(p, "type"); math.Abs(got-typeBefore) > 1 {
			t.Errorf("type after divider double-click = %.1f, want %.1f", got, typeBefore)
		}

		if _, ok := p.schema.UserWidth("type"); ok {
			t.Error("type stayed user-sized after snapping within default cap")
		}

		// Double-click capped Field name's right edge -> expands to full content width.
		nameCapped := columnWidth(p, "name")
		if !appkit.DoubleClickHeaderDivider(p.schema.View, "name") {
			t.Fatal("DoubleClickHeaderDivider(name) returned false")
		}

		if got := columnWidth(p, "name"); math.Abs(got-raw["name"]) > 2 || got <= nameCapped+20 {
			t.Errorf("name after divider double-click = %.1f, want full %.1f (> capped %.1f)", got, raw["name"], nameCapped)
		}

		if got := columnWidth(p, "description"); math.Abs(got-descBefore) > 0.5 {
			t.Errorf("description changed from %.1f to %.1f when double-clicking name divider", descBefore, got)
		}
	})
}

func TestSchemaColumnOrder(t *testing.T) {
	p := schemaPane(t, "order", &bigquery.Table{Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
		{Name: "id", Type: "INTEGER", Mode: "REQUIRED", Description: "Row id"},
	}}})

	onMain(t, func() {
		p.schema.SetColumnOrder([]string{"description", "bogus", "type"})

		if got := fmt.Sprint(p.schema.ColumnOrder()); got != "[description type name attr]" {
			t.Errorf("after SetColumnOrder: %s", got)
		}

		// Widths do not depend on the order.
		assertNamesOnOneLine(t, p, "reordered")

		p.schema.SetColumnOrder(schemaColumnIDs)

		if got := fmt.Sprint(p.schema.ColumnOrder()); got != fmt.Sprint(schemaColumnIDs) {
			t.Errorf("back to default: %s", got)
		}
	})
}

// A Field name column the user sized keeps its width when the schema
// refits (expanding a record, resizing the pane); Reset Layout's reset
// fits it again.
func TestSchemaKeepsHandSizedColumn(t *testing.T) {
	tbl := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "hand"},
		Schema: &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{
			{Name: "id", Type: "INTEGER", Description: "Row id"},
			{Name: "payload", Type: "RECORD", Description: "Nested values", Fields: []*bigquery.TableFieldSchema{
				{Name: longChild, Type: "STRING"},
			}},
		}},
	}
	p := schemaPane(t, "hand", tbl)

	const hand = 150.0

	var fitted float64

	onMain(t, func() {
		fitted = columnWidth(p, "name")
		p.schema.SetColumnWidth("name", hand)
		p.schema.SetUserWidth("name", hand)

		row := findOutlineRowByKey(p.schema, "name", "payload")
		p.schema.Expand(objc.Uint64(objc.Msg(p.schema.View, "itemAtRow:", int64(row))), false)
	})
	settleSchema(t)

	onMain(t, func() {
		if w := columnWidth(p, "name"); math.Abs(w-hand) > 0.5 {
			t.Errorf("hand-sized Field name = %.0f after expanding, want %.0f", w, hand)
		}

		win := objc.Msg(p.View, "window")
		appkit.WindowResize(win, 520, 640)
	})
	settleSchema(t)

	onMain(t, func() {
		if w := columnWidth(p, "name"); math.Abs(w-hand) > 0.5 {
			t.Errorf("hand-sized Field name = %.0f after a pane resize, want %.0f", w, hand)
		}

		p.schema.ResetUserSizes()
		p.schemaFit.Fit(true)

		if w := columnWidth(p, "name"); math.Abs(w-hand) <= 0.5 || w <= fitted {
			t.Errorf("Field name = %.0f after reset, want refitted to the expanded rows (> %.0f collapsed)", w, fitted)
		}
	})
}

// A hand-sized schema column belongs to that table: the next table fits it.
func TestSchemaHandSizeDoesNotCarryOver(t *testing.T) {
	short := &bigquery.Table{
		TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "first"},
		Schema:         &bigquery.TableSchema{Fields: []*bigquery.TableFieldSchema{{Name: "id", Type: "INTEGER", Description: "Row id"}}},
	}
	p := schemaPane(t, "first", short)

	onMain(t, func() {
		p.schema.SetColumnWidth("name", 150)
		p.schema.SetUserWidth("name", 150)

		info := app.ObjectInfo{Kind: app.KindTable, Project: "p", Dataset: "d", Name: "second"}
		second := &bigquery.Table{
			TableReference: &bigquery.TableReference{ProjectId: "p", DatasetId: "d", TableId: "second"},
			Schema:         short.Schema,
		}
		p.ShowTable(info, second)

		if _, ok := p.schema.UserWidth("name"); ok {
			t.Error("the first table's hand-sized Field name carried over to the second")
		}

		// Control: the same table again keeps it.
		p.schema.SetUserWidth("name", 150)
		p.ShowTable(info, second)

		if _, ok := p.schema.UserWidth("name"); !ok {
			t.Error("re-showing the same table dropped its hand-sized Field name")
		}
	})
}
