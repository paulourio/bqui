//go:build darwin

package ui

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
)

// inspectorOnePass makes the inspector measure its rows once per shown
// object instead of once per step (Outline.BatchRowHeights). It is off by
// default while it is being tried: BQUI_INSPECTOR_ONE_PASS=1 turns it on.
var inspectorOnePass = os.Getenv("BQUI_INSPECTOR_ONE_PASS") == "1"

// slowShow is how long showing an object may take on the main thread,
// until the next turn of the main loop, before it is logged.
const slowShow = 250 * time.Millisecond

// showTimer records the steps of showing one object.
type showTimer struct {
	t0, last time.Time
	steps    []slog.Attr
	passes0  int // the Details outline's row-height passes before
}

func (p *InspectorPane) startShowTimer() *showTimer {
	now := time.Now()

	return &showTimer{t0: now, last: now, passes0: p.details.HeightPasses()}
}

// mark records the time since the previous mark as step name.
func (t *showTimer) mark(name string) {
	now := time.Now()
	t.steps = append(t.steps, slog.Duration(name, now.Sub(t.last).Round(time.Millisecond)))
	t.last = now
}

// withRowHeightBatch runs fn with the inspector's row heights measured
// once at the end when inspectorOnePass is on.
func (p *InspectorPane) withRowHeightBatch(fn func()) {
	if !inspectorOnePass {
		fn()

		return
	}

	p.details.BatchRowHeights(func() { p.schema.BatchRowHeights(fn) })
}

// reportSlowShow logs showing info when it took slowShow or more,
// counting the main-thread work after apply until the next turn of the
// main loop (AppKit's layout and drawing of the new rows). The record
// holds the steps' times and the shape of what was shown, never its text.
func (p *InspectorPane) reportSlowShow(info app.ObjectInfo, sections []app.Section, t *showTimer) {
	applied := time.Now()
	passes := p.details.HeightPasses() - t.passes0
	width := appkit.ViewBounds(p.details.Scroll).Size.Width

	p.s.main(func() {
		total := time.Since(t.t0)
		if total < slowShow {
			return
		}

		attrs := append([]slog.Attr{
			slog.String("kind", info.Kind.String()),
			slog.Duration("total", total.Round(time.Millisecond)),
			slog.Duration("after_apply", time.Since(applied).Round(time.Millisecond)),
			slog.Int("height_passes", passes),
			slog.Bool("one_pass", inspectorOnePass),
			slog.Float64("width", width),
		}, t.steps...)
		attrs = append(attrs, detailsShape(sections)...)

		slog.Default().LogAttrs(context.Background(), slog.LevelWarn, "inspector show was slow", attrs...)
	})
}

// detailsShape describes sections for a log: their rows and the SQL rows'
// size, lines, longest line and highlight spans (the largest SQL row's).
func detailsShape(sections []app.Section) []slog.Attr {
	rows, sqlRows := 0, 0

	var big app.Detail

	for _, s := range sections {
		rows += len(s.Rows)

		for _, r := range s.Rows {
			if len(r.SQL) == 0 {
				continue
			}

			sqlRows++

			if len(r.Value) > len(big.Value) {
				big = r
			}
		}
	}

	longest := 0
	for line := range strings.Lines(big.Value) {
		longest = max(longest, len(line))
	}

	return []slog.Attr{
		slog.Int("detail_rows", rows),
		slog.Int("sql_rows", sqlRows),
		slog.Int("sql_bytes", len(big.Value)),
		slog.Int("sql_lines", strings.Count(big.Value, "\n")+1),
		slog.Int("sql_longest_line", longest),
		slog.Int("sql_spans", len(big.SQL)),
	}
}
