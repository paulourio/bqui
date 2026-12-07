package app

import "testing"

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
