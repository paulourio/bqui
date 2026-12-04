package editor

import (
	"context"
	"encoding/json"
	"fmt"
)

// PageCount counts one kind of page-side message: N messages, Chars of
// JSON posted, or Ms spent handling them.
type PageCount struct {
	N     int64   `json:"n"`
	Chars int64   `json:"chars,omitempty"`
	Ms    float64 `json:"ms,omitempty"`
}

// PageLag is what the page's timer-drift probe saw while profiling was on.
type PageLag struct {
	Samples int64   `json:"samples"`
	MaxMs   float64 `json:"maxMs"`
	Over50  int64   `json:"over50"`
	Over100 int64   `json:"over100"`
}

// PageDiag is what the page measured of publishDiagnostics frames while
// profiling was on: N frames of Chars JSON characters, a JSON.parse of
// each (a stand-in for WebKit parsing the frame before recv runs), and,
// for MarkersN of them, the time from arrival to Monaco's marker change
// for that document.
type PageDiag struct {
	N            int64   `json:"n"`
	Chars        int64   `json:"chars"`
	ParseMs      float64 `json:"parseMs"`
	ParseMaxMs   float64 `json:"parseMaxMs"`
	MarkersN     int64   `json:"markersN"`
	MarkersMs    float64 `json:"markersMs"`
	MarkersMaxMs float64 `json:"markersMaxMs"`
}

// PageStats is the page's own count of bridge traffic (bqui-editor.js).
// Keys are "lsp:<method>", "lsp:response" or "app:<method>". Times come
// from performance.now() and are indicative only.
type PageStats struct {
	RecvCalls     int64                `json:"recvCalls"`
	RecvEnvelopes int64                `json:"recvEnvelopes"`
	RecvMs        float64              `json:"recvMs"`
	RecvMaxMs     float64              `json:"recvMaxMs"`
	RecvByKey     map[string]PageCount `json:"recvByKey"`
	Posts         int64                `json:"posts"`
	PostChars     int64                `json:"postChars"`
	PostsByKind   map[string]PageCount `json:"postsByKind"`
	GutterUpdates int64                `json:"gutterUpdates"`
	GutterMs      float64              `json:"gutterMs"`
	Decorations   int64                `json:"decorations"`
	Changes       int64                `json:"changes"`
	ChangeFull    int64                `json:"changeFull"`  // change reports with the whole text
	ChangeDelta   int64                `json:"changeDelta"` // change reports with edits only
	Sums          int64                `json:"sums"`        // delta checksums computed
	SumMs         float64              `json:"sumMs"`       // time spent on them
	Lag           PageLag              `json:"lag"`
	Diag          PageDiag             `json:"diag"`
}

// Sub returns the change from prev to s. RecvMaxMs, Lag and the Diag
// maxima keep s's values: they are maxima, and the lag probe restarts
// with profiling.
func (s PageStats) Sub(prev PageStats) PageStats {
	d := s
	d.RecvCalls -= prev.RecvCalls
	d.RecvEnvelopes -= prev.RecvEnvelopes
	d.RecvMs -= prev.RecvMs
	d.Posts -= prev.Posts
	d.PostChars -= prev.PostChars
	d.GutterUpdates -= prev.GutterUpdates
	d.GutterMs -= prev.GutterMs
	d.Decorations -= prev.Decorations
	d.Changes -= prev.Changes
	d.ChangeFull -= prev.ChangeFull
	d.ChangeDelta -= prev.ChangeDelta
	d.Sums -= prev.Sums
	d.SumMs -= prev.SumMs
	d.Diag.N -= prev.Diag.N
	d.Diag.Chars -= prev.Diag.Chars
	d.Diag.ParseMs -= prev.Diag.ParseMs
	d.Diag.MarkersN -= prev.Diag.MarkersN
	d.Diag.MarkersMs -= prev.Diag.MarkersMs
	d.RecvByKey = subCounts(s.RecvByKey, prev.RecvByKey)
	d.PostsByKind = subCounts(s.PostsByKind, prev.PostsByKind)

	return d
}

func subCounts(cur, prev map[string]PageCount) map[string]PageCount {
	out := make(map[string]PageCount, len(cur))

	for k, v := range cur {
		p := prev[k]
		if v.N != p.N {
			out[k] = PageCount{N: v.N - p.N, Chars: v.Chars - p.Chars, Ms: v.Ms - p.Ms}
		}
	}

	return out
}

// PageStats asks the page for its counters. The request is queued behind
// every message sent before it, so the reply covers them.
func (b *Bridge) PageStats(ctx context.Context) (PageStats, error) {
	if b.closed.Load() {
		return PageStats{}, ErrClosed
	}

	id := b.nextID.Add(1)
	ch := make(chan json.RawMessage, 1)

	b.pendMu.Lock()
	if b.closed.Load() {
		b.pendMu.Unlock()

		return PageStats{}, ErrClosed
	}

	if b.statsWait == nil {
		b.statsWait = map[int64]chan json.RawMessage{}
	}

	b.statsWait[id] = ch
	b.pendMu.Unlock()

	defer func() {
		b.pendMu.Lock()
		delete(b.statsWait, id)
		b.pendMu.Unlock()
	}()

	if err := b.SendApp("stats", map[string]int64{"id": id}); err != nil {
		return PageStats{}, err
	}

	select {
	case raw, ok := <-ch:
		if !ok {
			return PageStats{}, ErrClosed
		}

		var s PageStats
		if err := json.Unmarshal(raw, &s); err != nil {
			return PageStats{}, fmt.Errorf("editor: page stats: %w", err)
		}

		return s, nil
	case <-ctx.Done():
		return PageStats{}, ctx.Err()
	}
}

// SetPageProfiling starts or stops the page's lag probe (PageStats.Lag);
// starting it resets the probe.
func (b *Bridge) SetPageProfiling(on bool) error {
	return b.SendApp("profile", map[string]bool{"on": on})
}

// pageStatsReply hands the page's "stats" reply to the waiting caller.
func (b *Bridge) pageStatsReply(params json.RawMessage) {
	var r struct {
		ID    int64           `json:"id"`
		Stats json.RawMessage `json:"stats"`
	}

	if json.Unmarshal(params, &r) != nil {
		return
	}

	b.pendMu.Lock()
	if ch := b.statsWait[r.ID]; ch != nil {
		delete(b.statsWait, r.ID)

		select {
		case ch <- r.Stats:
		default:
		}
	}
	b.pendMu.Unlock()
}
