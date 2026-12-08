package app

import (
	"math"

	"github.com/paulourio/bqui/internal/store"
)

// Statement pane widths, in points: the default, and the range a saved
// width is kept within (a damaged or hand-edited layout cannot hide the
// pane or the graph).
const (
	StatementWidth    = 360.0
	MinStatementWidth = 160.0
	MaxStatementWidth = 2000.0
)

// StatementPane returns the Exec Graph tab's statement pane width and
// whether it is folded, for the legacy global layout.
func (s *State) StatementPane() (width float64, folded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.layout.Statement
	if p == nil {
		return StatementWidth, false
	}

	return clampWidth(p.Width), p.Folded
}

// SetStatementPane records the statement pane's width and fold state in
// the legacy global layout and schedules a write.
func (s *State) SetStatementPane(width float64, folded bool) {
	p := store.StatementPane{Width: clampWidth(width), Folded: folded}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.layout.Statement != nil && *s.layout.Statement == p {
		return
	}

	s.layout.Statement = &p
	s.scheduleLocked()
}

// StatementPane returns this window's Exec Graph statement pane width and
// whether it is folded, falling back to the legacy global layout when the
// window has none saved yet.
func (w Window) StatementPane() (width float64, folded bool) {
	if w.s == nil {
		return StatementWidth, false
	}

	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	if wl, ok := w.s.layout.Window(w.id); ok && wl.Statement != nil {
		return clampWidth(wl.Statement.Width), wl.Statement.Folded
	}

	if p := w.s.layout.Statement; p != nil {
		return clampWidth(p.Width), p.Folded
	}

	return StatementWidth, false
}

// SetStatementPane records this window's statement pane width and fold
// state without affecting other windows, and schedules a write.
func (w Window) SetStatementPane(width float64, folded bool) {
	if w.s == nil {
		return
	}

	p := store.StatementPane{Width: clampWidth(width), Folded: folded}

	w.s.mu.Lock()
	defer w.s.mu.Unlock()

	e := w.s.windowLocked(w.id)
	if e.Statement != nil && *e.Statement == p {
		return
	}

	e.Statement = &p
	w.s.scheduleLocked()
}

func clampWidth(w float64) float64 {
	if math.IsNaN(w) || w <= 0 {
		return StatementWidth
	}

	return min(max(w, MinStatementWidth), MaxStatementWidth)
}
