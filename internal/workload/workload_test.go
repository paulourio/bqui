package workload

import (
	"strings"
	"testing"
)

func TestTypical(t *testing.T) {
	sql, line, char := Typical()

	// fmt reports unused or missing verbs inline as %!; shapes without the
	// cursor mark must not trigger it.
	if _, bad, ok := strings.Cut(sql, "%!"); ok {
		t.Fatalf("format error in buffer: %%!%.40s", bad)
	}

	lines := strings.Split(sql, "\n")
	if got := lines[line][:char]; !strings.HasPrefix(strings.TrimSpace(got), "WHERE ") || len(lines[line]) != char {
		t.Errorf("cursor %d:%d is not at the end of a WHERE line: %q", line, char, lines[line])
	}

	if n := strings.Count(sql, ";"); n != 49 {
		t.Errorf("%d statements, want 49", n)
	}

	if n := strings.Count(Big(), "\n"); n != BigStatements {
		t.Errorf("Big has %d lines", n)
	}
}
