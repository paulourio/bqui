package app

import (
	"strings"
	"testing"
)

func joinSpans(spans []SQLSpan) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}

	return b.String()
}

// kindOf returns the kind of the span containing the first occurrence of
// needle (which must not straddle spans).
func kindOf(t *testing.T, spans []SQLSpan, needle string) SQLKind {
	t.Helper()

	for _, s := range spans {
		if strings.Contains(s.Text, needle) {
			return s.Kind
		}
	}

	t.Fatalf("%q not in one span: %+v", needle, spans)

	return SQLPlain
}

func TestHighlightSQLKinds(t *testing.T) {
	sql := "select COUNT(x), `select` AS c, 'it''s', \"a\\\"b\", '''tri'ple''', r'\\d+', B\"by\", rb'\\x', " +
		"1.5e-3, 0x1F, .5, @param, @@error.message -- note\nFROM t # hash\n/* block\ncomment */ WHERE y IN (1)"
	spans := HighlightSQL(sql)

	if got := joinSpans(spans); got != sql {
		t.Fatalf("spans join to %q, want the input", got)
	}

	for needle, want := range map[string]SQLKind{
		"select":               SQLKeyword,
		"COUNT":                SQLFunction,
		"`select`":             SQLPlain,
		"AS":                   SQLKeyword,
		"'''tri'ple'''":        SQLString,
		`"a\"b"`:               SQLString,
		`r'\d+'`:               SQLString,
		`B"by"`:                SQLString,
		`rb'\x'`:               SQLString,
		"1.5e-3":               SQLNumber,
		"0x1F":                 SQLNumber,
		".5":                   SQLNumber,
		"@param":               SQLPlain,
		"@@error.message":      SQLPlain,
		"-- note":              SQLComment,
		"# hash":               SQLComment,
		"/* block\ncomment */": SQLComment,
		"WHERE":                SQLKeyword,
	} {
		if got := kindOf(t, spans, needle); got != want {
			t.Errorf("%q: kind %d, want %d", needle, got, want)
		}
	}

	// Adjacent runs of one kind are merged.
	for i := 1; i < len(spans); i++ {
		if spans[i].Kind == spans[i-1].Kind {
			t.Errorf("spans %d and %d share kind %d", i-1, i, spans[i].Kind)
		}
	}
}

func TestHighlightSQLUnterminated(t *testing.T) {
	for _, sql := range []string{"SELECT 'open", "SELECT /* open", "SELECT \"\"\"open\"", "SELECT `open"} {
		spans := HighlightSQL(sql)
		if joinSpans(spans) != sql || len(spans) < 2 || spans[0].Kind != SQLKeyword {
			t.Errorf("%q: %+v", sql, spans)
		}
	}
}

func TestHighlightSQLBound(t *testing.T) {
	// Over the cap: the extra bytes are one plain span of their own.
	over := strings.Repeat("SELECT 1;\n", MaxHighlightBytes/10+1)[:MaxHighlightBytes] + strings.Repeat("x", 100)

	spans := HighlightSQL(over)
	if joinSpans(spans) != over {
		t.Fatal("spans do not join to the input")
	}

	if last := spans[len(spans)-1]; last.Kind != SQLPlain || last.Text != strings.Repeat("x", 100) {
		t.Errorf("last span %q (kind %d), want the 100 bytes past the cap", last.Text[:min(20, len(last.Text))], last.Kind)
	}

	// Control at the cap: everything is tokenized, the tail too.
	at := strings.Repeat("SELECT 1;\n", MaxHighlightBytes/10+1)[:MaxHighlightBytes-6] + "SELECT"

	spans = HighlightSQL(at)
	if last := spans[len(spans)-1]; joinSpans(spans) != at || last.Kind != SQLKeyword {
		t.Errorf("at the cap: last span %q kind %d, want the keyword", last.Text, last.Kind)
	}

	// A multi-byte rune straddling the cap is not split.
	rune3 := strings.Repeat(" ", MaxHighlightBytes-1) + "€" // € is 3 bytes

	spans = HighlightSQL(rune3)
	if last := spans[len(spans)-1]; joinSpans(spans) != rune3 || last.Text != "€" {
		t.Errorf("straddling rune: last span %q", last.Text)
	}
}

// TestHighlightSQLLongPlainRun merges a run of one-byte plain tokens into
// one span (a slice of the input, not a copy per token).
func TestHighlightSQLLongPlainRun(t *testing.T) {
	sql := strings.Repeat("(", MaxHighlightBytes)

	spans := HighlightSQL(sql)
	if len(spans) != 1 || spans[0].Kind != SQLPlain || spans[0].Text != sql {
		t.Errorf("%d spans, want one plain span", len(spans))
	}
}
