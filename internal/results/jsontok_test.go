package results

import (
	"strings"
	"testing"
)

func TestJSONSpans(t *testing.T) {
	s := `{"id":"7","n":-1.5e3,"ok":true,"x":null,"s":"a\"b:","arr":[1, false]} …`

	var got []string

	for _, sp := range JSONSpans(s) {
		if sp.Kind != JSONPunct {
			got = append(got, string("PKSNL"[sp.Kind])+s[sp.Start:sp.End])
		}
	}

	want := []string{`K"id"`, `S"7"`, `K"n"`, `N-1.5e3`, `K"ok"`, `Ltrue`, `K"x"`, `Lnull`, `K"s"`, `S"a\"b:"`, `K"arr"`, `N1`, `Lfalse`}
	if len(got) != len(want) {
		t.Fatalf("spans = %q", got)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("span %d = %q, want %q", i, got[i], want[i])
		}
	}

	// Spans cover the text exactly, in order.
	end := 0
	for _, sp := range JSONSpans(s) {
		if sp.Start != end {
			t.Fatalf("gap at %d", end)
		}

		end = sp.End
	}

	if end != len(s) {
		t.Errorf("covered %d of %d", end, len(s))
	}

	if sp := JSONSpans(`{"trunc`); len(sp) != 2 || sp[1].Kind != JSONString {
		t.Errorf("truncated = %+v", sp)
	}
}

// CountJSONValues counts the spans JSONSpans colors, on valid, cut and
// invalid input.
func TestCountJSONValues(t *testing.T) {
	for _, s := range []string{
		"",
		`{"id":"7","n":-1.5e3,"ok":true,"x":null,"s":"a\"b:","arr":[1, false]} …`,
		`{"cut": "abc`,
		"[1, 2, 3,\n  4]",
		`}}{{ nope :: "x`,
	} {
		want := 0

		for _, sp := range JSONSpans(s) {
			if sp.Kind != JSONPunct {
				want++
			}
		}

		if got := CountJSONValues(s); got != want || s != "" && want == 0 && s[0] == '{' {
			t.Errorf("CountJSONValues(%q) = %d, want %d", s, got, want)
		}
	}
}

// TestJSONSpansPresizeLongString checks that a line that is mostly one long
// string gets a span slice sized by its punctuation, not by its length.
func TestJSONSpansPresizeLongString(t *testing.T) {
	line := `{"id":1,"payload":"` + strings.Repeat("abc ", 1024) + `"}`
	spans := JSONSpans(line)
	if len(spans) == 0 {
		t.Fatal("no spans")
	}

	if c := cap(spans); c > 64 {
		t.Fatalf("cap(JSONSpans(%d-byte line)) = %d, want <= 64", len(line), c)
	}
}
