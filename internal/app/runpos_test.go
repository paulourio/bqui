package app

import "testing"

func TestDocPos(t *testing.T) {
	cases := []struct {
		name      string
		sql       string
		o         RunOrigin
		p         SQLPos
		line, col int
		ok        bool
	}{
		{"ascii", "SELECT 1;\nSELEC x", RunOrigin{}, SQLPos{2, 1}, 2, 1, true},
		{"ascii mid", "SELECT 1;\n  SELEC x", RunOrigin{}, SQLPos{2, 3}, 2, 3, true},
		{"tab", "\tSELEC", RunOrigin{}, SQLPos{1, 9}, 1, 2, true},
		{"inside tab", "\tSELEC", RunOrigin{}, SQLPos{1, 4}, 1, 1, true},
		{"two tabs", "a\t\tb", RunOrigin{}, SQLPos{1, 17}, 1, 4, true},
		{"accent", "SELECT 'é', SELEC", RunOrigin{}, SQLPos{1, 13}, 1, 13, true},
		{"emoji", "SELECT '😀', SELEC", RunOrigin{}, SQLPos{1, 13}, 1, 14, true},
		{"crlf", "SELECT 1;\r\nSELEC", RunOrigin{}, SQLPos{2, 1}, 2, 1, true},
		{"crlf end", "SELECT 1;\r\nSELEC", RunOrigin{}, SQLPos{1, 10}, 1, 10, true},
		{"crlf past end", "SELECT 1;\r\nSELEC", RunOrigin{}, SQLPos{1, 11}, 0, 0, false},
		{"origin line 1", "SELEC x", RunOrigin{Line: 4, Character: 6}, SQLPos{1, 1}, 5, 7, true},
		{"origin later line", "SELECT 1\n  SELEC", RunOrigin{Line: 4, Character: 6}, SQLPos{2, 3}, 6, 3, true},
		{"end of line", "SELEC", RunOrigin{}, SQLPos{1, 6}, 1, 6, true},
		{"past line", "SELEC", RunOrigin{}, SQLPos{1, 7}, 0, 0, false},
		{"past sql", "SELEC", RunOrigin{}, SQLPos{2, 1}, 0, 0, false},
		{"zero", "SELEC", RunOrigin{}, SQLPos{}, 0, 0, false},
	}

	for _, c := range cases {
		line, col, ok := DocPos(c.sql, c.o, c.p)
		if line != c.line || col != c.col || ok != c.ok {
			t.Errorf("%s: DocPos = %d, %d, %v; want %d, %d, %v", c.name, line, col, ok, c.line, c.col, c.ok)
		}
	}
}

// googleSQLPos (the fake's position of a byte offset) and DocPos agree.
func TestGoogleSQLPosRoundTrip(t *testing.T) {
	sql := "SELECT 1;\n\t'é😀'\tSELEC x\r\n  y"

	for off, r := range sql {
		if r == '\n' || r == '\r' {
			continue
		}

		p := googleSQLPos(sql, off)

		line, col, ok := DocPos(sql, RunOrigin{}, p)
		if !ok {
			t.Fatalf("offset %d: DocPos(%+v) not ok", off, p)
		}

		got, ok := OffsetAt(sql, line-1, col-1)
		if !ok || got != off {
			t.Errorf("offset %d (%q): pos %+v -> %d:%d -> offset %d, %v", off, r, p, line, col, got, ok)
		}
	}
}

func TestTrimRun(t *testing.T) {
	cases := []struct {
		sql  string
		o    RunOrigin
		want string
		wo   RunOrigin
	}{
		{"\n\n  SELECT 1\n", RunOrigin{5, 4}, "SELECT 1", RunOrigin{7, 2}},
		{"SELECT 1  ", RunOrigin{5, 4}, "SELECT 1", RunOrigin{5, 4}},
		{"  \t SELECT 1", RunOrigin{0, 3}, "SELECT 1", RunOrigin{0, 7}},
		{" \n \n ", RunOrigin{1, 1}, "", RunOrigin{3, 1}},
	}

	for _, c := range cases {
		got, o := TrimRun(c.sql, c.o)
		if got != c.want || o != c.wo {
			t.Errorf("TrimRun(%q, %+v) = %q, %+v", c.sql, c.o, got, o)
		}
	}
}

func TestOffsetAt(t *testing.T) {
	text := "ab\né😀x\nlast"

	cases := []struct {
		line, char, off int
		ok              bool
	}{
		{0, 0, 0, true},
		{0, 2, 2, true}, // end of line
		{0, 3, 0, false},
		{1, 1, 5, true},  // after é (2 bytes)
		{1, 2, 0, false}, // inside the surrogate pair
		{1, 3, 9, true},  // after 😀 (4 bytes, 2 units)
		{1, 4, 10, true},
		{2, 4, 15, true},
		{3, 0, 0, false},
		{-1, 0, 0, false},
	}

	for _, c := range cases {
		off, ok := OffsetAt(text, c.line, c.char)
		if off != c.off || ok != c.ok {
			t.Errorf("OffsetAt(%d, %d) = %d, %v; want %d, %v", c.line, c.char, off, ok, c.off, c.ok)
		}
	}
}
