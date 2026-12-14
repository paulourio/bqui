package ui

import (
	"testing"

	"github.com/paulourio/bqlang/bqconfig"
)

// utf16Column turns bqconfig's 1-based UTF-8 byte column into Monaco's
// 1-based UTF-16 column: é is 2 bytes and 1 unit, 😀 is 4 bytes and 2
// units, a column past the line lands after its last character, and an
// invalid byte counts as one unit.
func TestUTF16ColumnCountsCodeUnits(t *testing.T) {
	cases := []struct {
		name string
		line string
		col  int
		want int
	}{
		{"ascii", "abc = 1", 5, 5},
		{"ascii first", "abc", 1, 1},
		{"after é", "é = 1", 3, 2},
		{"after emoji", "😀x", 5, 3},
		{"after both", `x = "é😀";`, 13, 10},
		{"inside emoji", "😀x", 3, 3},
		{"past the end", "é", 40, 2},
		{"zero", "abc", 0, 1},
		{"invalid bytes", "\xff\xfex", 3, 3},
		{"empty line", "", 7, 1},
	}

	for _, c := range cases {
		if got := utf16Column([]byte(c.line), c.col); got != c.want {
			t.Errorf("%s: utf16Column(%q, %d) = %d, want %d", c.name, c.line, c.col, got, c.want)
		}
	}
}

// A problem bqconfig reports after accented and emoji characters keeps
// its line and gets the UTF-16 column, so the underline starts at the
// character the problem is about. An ASCII line keeps bqconfig's column
// (control).
func TestSettingsMarkersUseUTF16Columns(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{"# heading\nx = \"é😀\"; y = 1\n", 10},
		{"# heading\r\nx = \"abc\"; y = 1\r\n", 10},
	} {
		data := []byte(c.text)

		problems := bqconfig.CheckFile("/tmp/config.toml", data)
		if len(problems) == 0 || problems[0].Line != 2 {
			t.Fatalf("%q: bqconfig problems %+v, want one on line 2", c.text, problems)
		}

		m := markers(data, problems)
		if len(m) != len(problems) || m[0].Line != 2 || m[0].Column != c.want {
			t.Errorf("%q: markers %+v, want line 2 column %d", c.text, m, c.want)
		}
	}

	// A problem on a line the text does not have keeps its column.
	m := markers([]byte("a\n"), []bqconfig.Problem{{Line: 5, Column: 7}})
	if len(m) != 1 || m[0].Column != 7 {
		t.Errorf("problem past the last line: markers %+v, want column 7", m)
	}
}
