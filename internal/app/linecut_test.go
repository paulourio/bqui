package app

import "testing"

func TestLineCutNote(t *testing.T) {
	for _, c := range []struct {
		more int64
		want string
	}{
		{1, "… 1 more character"},
		{2, "… 2 more characters"},
		{5944, "… 5,944 more characters"},
		{67_108_864, "… 67,108,864 more characters"},
	} {
		if got := LineCutNote(c.more); got != c.want {
			t.Errorf("LineCutNote(%d) = %q, want %q", c.more, got, c.want)
		}
	}
}
