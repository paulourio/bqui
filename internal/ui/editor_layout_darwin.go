package ui

import (
	"encoding/json"
	"log/slog"
	"time"

	"github.com/paulourio/bqlang/formatter"

	"github.com/paulourio/bqui/internal/editor"
)

// maxLayoutsInFlight bounds the line layouts computing at once. Each one
// reads at most formatter.MaxLineLayoutBytes (about 6 ms at the bound);
// past it the page gets a "busy" answer and keeps the line as Monaco put
// it, as it does for any line bqlang has no opinion about.
const maxLayoutsInFlight = 4

// LayoutStats counts the page's alignment requests (smoke checks): asked,
// answered with a column, answered with a move, and refused before
// LineLayout ran (mirror out of step, busy).
type LayoutStats struct {
	Asked, Answered, Moved, Refused int
}

// onLineLayout answers the page's "lineLayout" request (bqui-align.js).
// The window is copied here, on the main thread that owns the mirror; the
// layout runs on a worker goroutine.
func (p *EditorPane) onLineLayout(params json.RawMessage) {
	var q editor.LayoutRequest
	if json.Unmarshal(params, &q) != nil {
		return
	}

	refuse := func(why string) {
		p.mu.Lock()
		p.layoutStats.Refused++
		p.mu.Unlock()
		p.logger().Debug("editor: no line layout", slog.String("why", why), slog.Int("line", q.Line))
		_ = p.Bridge.SendApp("lineLayout", editor.LayoutReply{ID: q.ID, Doc: q.Doc, Version: q.Version, Line: q.Line, Why: why})
	}

	p.mu.Lock()
	p.layoutStats.Asked++
	p.mu.Unlock()

	w, why := p.mirror.LayoutWindow(q.Doc, q.Epoch, q.Version, q.Offset)
	if why != "" {
		refuse(why)

		return
	}

	w.TabSize = q.TabSize

	select {
	case p.layoutSlots <- struct{}{}:
	default:
		refuse("busy")

		return
	}

	go func() {
		defer func() { <-p.layoutSlots }()

		var opts *formatter.PrintOptions
		if p.opts.LayoutOptions != nil {
			opts = p.opts.LayoutOptions()
		}

		// editor.Layout overlays any in-file `-- bqlang: format.*` directives
		// from w.Source on top of opts on this worker goroutine.
		r := editor.Layout(w, q.Mode, opts)
		r.ID, r.Doc, r.Version, r.Line = q.ID, q.Doc, q.Version, q.Line

		p.mu.Lock()
		if r.OK {
			p.layoutStats.Answered++
		}

		if r.Move {
			p.layoutStats.Moved++
		}
		p.mu.Unlock()

		_ = p.Bridge.SendApp("lineLayout", r)
	}()
}

// LayoutStats returns the alignment request counts (smoke checks).
func (p *EditorPane) LayoutStats() LayoutStats {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.layoutStats
}

func (p *EditorPane) logger() *slog.Logger {
	if p.opts.Logger != nil {
		return p.opts.Logger
	}

	return slog.Default()
}

// AlignStep is one step of ProbeAlign: Type is typed as typing does, or
// Key is "backspace", "tab" or "undo".
type AlignStep struct {
	Type *string `json:"type,omitempty"`
	Key  string  `json:"key,omitempty"`
}

// ProbeAlign runs steps in the page, waiting for Go's layout answers
// after each, and reports the text after each step and the page's
// counters (smoke checks). Call from a worker goroutine.
func (p *EditorPane) ProbeAlign(steps []AlignStep, timeout time.Duration) (json.RawMessage, error) {
	return p.probe("alignProbe", map[string]any{"steps": steps}, p.alignProbe, timeout)
}
