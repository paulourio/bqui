package ui

import "testing"

// Cased and uncased lines take the same 2 pt; a cased line's fill is
// 1 pt inside its casing.
func TestLineWidths(t *testing.T) {
	casing, fill := lineWidths(true)
	if casing != 2 || fill != 1 {
		t.Fatalf("cased: casing %v, fill %v", casing, fill)
	}

	casing, fill = lineWidths(false)
	if casing != 0 || fill != 2 {
		t.Fatalf("uncased: casing %v, fill %v", casing, fill)
	}
}
