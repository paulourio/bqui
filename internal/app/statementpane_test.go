package app

import (
	"math"
	"testing"
)

// TestStateStatementPane checks the default, a relaunch, and that saved
// widths stay within bounds (a control just inside each).
func TestStateStatementPane(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	if w, f := s.StatementPane(); w != StatementWidth || f {
		t.Fatalf("default: %v %v", w, f)
	}

	s.SetStatementPane(420, true)

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	if w, f := mustOpenState(t, db, false).StatementPane(); w != 420 || !f {
		t.Fatalf("after a relaunch: %v %v", w, f)
	}

	for _, c := range []struct{ in, want float64 }{
		{MinStatementWidth - 1, MinStatementWidth},
		{MinStatementWidth, MinStatementWidth},
		{MaxStatementWidth + 1, MaxStatementWidth},
		{MaxStatementWidth, MaxStatementWidth},
		{0, StatementWidth},
	} {
		s.SetStatementPane(c.in, false)

		if w, _ := s.StatementPane(); w != c.want {
			t.Errorf("width %v reads %v, want %v", c.in, w, c.want)
		}
	}
}

// TestWindowStatementPane checks per-window persistence, isolation between
// windows, clamping, and fallback to a legacy global Statement.
func TestWindowStatementPane(t *testing.T) {
	db := openStateDB(t)

	s := mustOpenState(t, db, false)
	w1 := s.Window("main")
	w2 := s.Window("w2")

	if w, f := w1.StatementPane(); w != StatementWidth || f {
		t.Fatalf("w1 default: %v %v", w, f)
	}

	if w, f := w2.StatementPane(); w != StatementWidth || f {
		t.Fatalf("w2 default: %v %v", w, f)
	}

	w1.SetStatementPane(420, true)
	w2.SetStatementPane(250, false)

	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	s2 := mustOpenState(t, db, false)
	if w, f := s2.Window("main").StatementPane(); w != 420 || !f {
		t.Fatalf("w1 after relaunch: %v %v, want 420 true", w, f)
	}

	if w, f := s2.Window("w2").StatementPane(); w != 250 || f {
		t.Fatalf("w2 after relaunch: %v %v, want 250 false", w, f)
	}

	// Mutating w1 leaves w2 untouched.
	s2.Window("main").SetStatementPane(MinStatementWidth-20, false)
	if w, f := s2.Window("main").StatementPane(); w != MinStatementWidth || f {
		t.Errorf("clamped w1 = %v %v, want %v false", w, f, MinStatementWidth)
	}

	if w, f := s2.Window("w2").StatementPane(); w != 250 || f {
		t.Errorf("w2 changed after w1 edit: %v %v", w, f)
	}

	// Legacy global Statement acts as fallback only when a window has no
	// per-window statement pane state yet.
	dbLegacy := openStateDB(t)
	leg := mustOpenState(t, dbLegacy, false)
	leg.SetStatementPane(510, true)
	if err := leg.Flush(); err != nil {
		t.Fatal(err)
	}

	leg2 := mustOpenState(t, dbLegacy, false)
	if w, f := leg2.Window("main").StatementPane(); w != 510 || !f {
		t.Fatalf("legacy fallback: %v %v, want 510 true", w, f)
	}

	leg2.Window("main").SetStatementPane(310, false)
	if w, f := leg2.Window("main").StatementPane(); w != 310 || f {
		t.Errorf("w1 after override: %v %v", w, f)
	}

	if w, f := leg2.Window("w2").StatementPane(); w != 510 || !f {
		t.Errorf("w2 fallback after w1 override: %v %v, want 510 true", w, f)
	}

	// NaN and non-positive widths fall back to StatementWidth and encode cleanly.
	s2.Window("main").SetStatementPane(math.NaN(), true)
	if w, f := s2.Window("main").StatementPane(); w != StatementWidth || !f {
		t.Errorf("NaN width = (%v, %v), want (%v, true)", w, f, StatementWidth)
	}

	if err := s2.Flush(); err != nil {
		t.Fatalf("flush after NaN width: %v", err)
	}

	s3 := mustOpenState(t, db, false)
	if w, f := s3.Window("main").StatementPane(); w != StatementWidth || !f {
		t.Errorf("NaN width after relaunch = (%v, %v), want (%v, true)", w, f, StatementWidth)
	}

	// Zero-value Window degrades to defaults safely.
	if w, f := (Window{}).StatementPane(); w != StatementWidth || f {
		t.Errorf("zero window: %v %v", w, f)
	}
	(Window{}).SetStatementPane(400, true)
}
