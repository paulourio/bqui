package appkit

import (
	"strings"
	"testing"
)

func TestMonoWidth(t *testing.T) {
	m := MonoMetrics{Advance: 7.25, Ellipsis: 7.5, Other: 24}

	for _, c := range []struct {
		name  string
		text  string
		want  float64
		exact bool
	}{
		{"empty", "", 0, true},
		{"ascii", strings.Repeat("{\"a\":1} ", 100), 800 * 7.25, true},
		{"ellipsis", "ab… 5 more", 9*7.25 + 7.5, true},
		{"cjk", "日本語", 3 * 24, false},
		{"emoji", "a😀", 7.25 + 24, false},
		{"invalid byte", "a\xff", 7.25 + 24, false},
	} {
		w, exact := MonoWidth(c.text, m)
		if w != c.want || exact != c.exact {
			t.Errorf("%s: MonoWidth = %v, %v; want %v, %v", c.name, w, exact, c.want, c.exact)
		}
	}
}
