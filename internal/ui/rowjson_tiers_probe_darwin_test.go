//go:build darwin

package ui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/results"
)

// TestRowJSONTierProbe times the main-thread work of showing a row's
// JSON in the inspector's text view (SetSpans plus a layout pass), colored
// and plain, at sizes around the tier bounds (app.RowJSONColorBytes,
// app.RowJSONPlainBytes). It informs the bounds; it asserts nothing.
// Run with BQUI_ROWJSON_PROBE=1 on the target machine:
//
//	BQUI_ROWJSON_PROBE=1 ./ui.test -test.run RowJSONTierProbe -test.v
func TestRowJSONTierProbe(t *testing.T) {
	if os.Getenv("BQUI_ROWJSON_PROBE") == "" {
		t.Skip("set BQUI_ROWJSON_PROBE=1 to time the inspector's JSON tiers")
	}

	const trials = 5

	var p *InspectorPane

	onMain(t, func() {
		colors := map[results.JSONKind]objc.ID{
			results.JSONKey:     objc.Retain(appkit.RGB(0.2, 0.4, 0.8, 1)),
			results.JSONString:  objc.Retain(appkit.RGB(0.1, 0.6, 0.2, 1)),
			results.JSONNumber:  objc.Retain(appkit.RGB(0.7, 0.3, 0.1, 1)),
			results.JSONLiteral: objc.Retain(appkit.RGB(0.5, 0.2, 0.7, 1)),
		}

		p = newInspectorPane(nil, &app.FakeBackend{})
		p.rows.o.Colors = func() map[results.JSONKind]objc.ID { return colors }

		win := appkit.NewWindow("rowjson-probe", appkit.MakeRect(0, 0, 440, 800))
		appkit.AddFilling(objc.Msg(win, "contentView"), p.View, 0)
		appkit.WindowResize(win, 440, 800)
		objc.Msg(win, "orderFront:", objc.Nil)
		p.setState(stateRow)
		p.rows.setForm(formJSON)
	})

	for _, size := range []int{16 << 10, 64 << 10, 128 << 10, 256 << 10, 1 << 20, 4 << 20} {
		fields, row := probeRow(size)
		text := string(results.IndentRowJSON(fields, row, results.DefaultColumns))
		colored := app.RowJSON{Text: text, Spans: results.JSONSpans(text)}
		plain := app.RowJSON{Text: text, Note: "plain"}

		for _, c := range []struct {
			name string
			v    app.RowJSON
		}{{"colored", colored}, {"plain", plain}} {
			times := make([]time.Duration, 0, trials)

			for range trials + 1 { // the first run warms up
				onMain(t, func() {
					start := time.Now()
					p.rows.rj.text.SetSpans(p.rows.rowJSONSpans(c.v))
					objc.Msg(p.rows.rj.text.View, "layoutSubtreeIfNeeded")
					objc.Msg(p.rows.rj.text.View, "displayIfNeeded")
					times = append(times, time.Since(start))
				})
			}

			times = times[1:]
			slices.Sort(times)
			t.Logf("%-8s %7d KiB  %d lines  median %v  max %v",
				c.name, len(text)>>10, strings.Count(text, "\n")+1, times[len(times)/2], times[len(times)-1])
		}
	}
}

// probeRow is a row of nested records whose indented JSON is about n
// bytes: many short lines, like real nested results.
func probeRow(n int) ([]results.Field, []any) {
	fields := []results.Field{{Name: "items", Type: results.TypeStruct, Repeated: true, Fields: []results.Field{
		{Name: "sku", Type: results.TypeString},
		{Name: "qty", Type: results.TypeInt64},
		{Name: "note", Type: results.TypeString},
	}}}

	one := len(results.IndentRowJSON(fields, []any{[]any{[]any{"SKU-00000", int64(1), "a short note"}}}, results.DefaultColumns))

	items := make([]any, 0, n/one+1)
	for i := 0; len(items)*one < n; i++ {
		items = append(items, []any{fmt.Sprintf("SKU-%05d", i), int64(i), "a short note"})
	}

	return fields, []any{items}
}
