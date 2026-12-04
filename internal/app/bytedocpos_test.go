package app

import "testing"

func TestByteDocPos(t *testing.T) {
	sql := "SELECT 'é😀'\nFROM t" // é is 2 bytes and 1 UTF-16 unit; 😀 4 bytes, 2 units
	o := RunOrigin{Line: 3, Character: 4}

	cases := []struct{ off, line, char int }{
		{0, 3, 4}, // the start: the origin
		{len("SELECT '"), 3, 12},
		{len("SELECT 'é😀'"), 3, 4 + 8 + 1 + 2 + 1},
		{len(sql), 4, 6},      // after the newline, from column 0
		{len(sql) + 10, 4, 6}, // clamped
	}

	for _, c := range cases {
		if l, ch := ByteDocPos(sql, o, c.off); l != c.line || ch != c.char {
			t.Errorf("offset %d: %d:%d, want %d:%d", c.off, l, ch, c.line, c.char)
		}
	}

	// A lone '\r' ends a line, as in Monaco; CRLF counts once.
	for _, c := range []struct {
		sql        string
		line, char int
	}{
		{"SELECT x\rFROM t", 1, 6},
		{"SELECT x\r\nFROM t", 1, 6},
		{"a\r\rb", 2, 1},
	} {
		if l, ch := ByteDocPos(c.sql, RunOrigin{}, len(c.sql)); l != c.line || ch != c.char {
			t.Errorf("%q: end at %d:%d, want %d:%d", c.sql, l, ch, c.line, c.char)
		}
	}
}
