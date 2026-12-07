package app

import "github.com/paulourio/bqui/internal/store"

// Statement pane widths, in points: the default, and the range a saved
// width is kept within (a damaged or hand-edited layout cannot hide the
// pane or the graph).
const (
	StatementWidth    = 360.0
	MinStatementWidth = 160.0
	MaxStatementWidth = 2000.0
)

// StatementPane returns the Exec Graph tab's statement pane width and
// whether it is folded, shared by every window.
func (s *State) StatementPane() (width float64, folded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.layout.Statement
	if p == nil {
		return StatementWidth, false
	}

	return clampWidth(p.Width), p.Folded
}

// SetStatementPane records the statement pane's width and fold state and
// schedules a write.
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

func clampWidth(w float64) float64 {
	if w <= 0 {
		return StatementWidth
	}

	return min(max(w, MinStatementWidth), MaxStatementWidth)
}
