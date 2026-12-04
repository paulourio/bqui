package ui

import "testing"

func TestStagesNote(t *testing.T) {
	for _, c := range []struct {
		shown, dropped int
		want           string
	}{
		{2000, 0, ""},
		{2000, 1, "Showing 2,000 of 2,001 stages"},
		{2000, 345, "Showing 2,000 of 2,345 stages"},
		{999, 1, "Showing 999 of 1,000 stages"},
	} {
		if got := stagesNote(c.shown, c.dropped); got != c.want {
			t.Errorf("stagesNote(%d, %d) = %q, want %q", c.shown, c.dropped, got, c.want)
		}
	}

	if groupedInt(-1234) != "-1,234" || groupedInt(1234567) != "1,234,567" {
		t.Errorf("groupedInt: %q, %q", groupedInt(-1234), groupedInt(1234567))
	}
}
