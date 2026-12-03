package colstyle

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCleanTitle(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ column, in, want string }{
		{"revenue", "Revenue (USD)", "Revenue (USD)"},
		{"revenue", "  Revenue \n", "Revenue"},
		{"revenue", "a\tb\nc d", "a b c d"},
		{"revenue", "revenue", ""}, // the name itself: no title
		{"revenue", " revenue ", ""},
		{"revenue", "", ""},
		{"revenue", " \n\t", ""},
	} {
		got, err := CleanTitle(tc.column, tc.in)
		if err != nil || got != tc.want {
			t.Errorf("CleanTitle(%q, %q) = %q, %v; want %q", tc.column, tc.in, got, err, tc.want)
		}
	}
}

func TestCleanTitleMaxBytes(t *testing.T) {
	t.Parallel()

	ok := strings.Repeat("é", MaxTitleBytes/2) // two bytes each
	if got, err := CleanTitle("c", ok); err != nil || got != ok {
		t.Fatalf("title of MaxTitleBytes: %q, %v", got, err)
	}

	if _, err := CleanTitle("c", ok+"x"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("title of MaxTitleBytes+1: %v", err)
	}

	// The limit counts the cleaned title: trimmed spaces do not count.
	if _, err := CleanTitle("c", "  "+ok+"  "); err != nil {
		t.Fatalf("padded title of MaxTitleBytes: %v", err)
	}
}

func TestStylesTitle(t *testing.T) {
	t.Parallel()

	var s Styles
	if got := s.Title("day"); got != "day" {
		t.Fatalf("unstyled: %q", got)
	}

	s = mustWith(t, s, "day", Style{Title: "Day"})
	s = mustWith(t, s, "n", Style{Align: AlignLeft})

	if got := s.Title("day"); got != "Day" {
		t.Fatalf("renamed: %q", got)
	}

	if got := s.Title("n"); got != "n" {
		t.Fatalf("styled, not renamed: %q", got)
	}

	// Clearing the title alone keeps the rest of the style.
	s = mustWith(t, s, "n", Style{Title: "Count", Align: AlignLeft})
	s = mustWith(t, s, "n", Style{Align: AlignLeft})

	if got := s.Get("n"); got != (Style{Align: AlignLeft}) {
		t.Fatalf("after clearing the title: %+v", got)
	}
}

func TestWithTitleMaxBytes(t *testing.T) {
	t.Parallel()

	var s Styles

	s, _, err := s.With("c", Style{Title: strings.Repeat("x", MaxTitleBytes)})
	if err != nil || s.Len() != 1 {
		t.Fatalf("title of MaxTitleBytes: %v", err)
	}

	out, _, err := s.With("d", Style{Title: strings.Repeat("x", MaxTitleBytes+1)})
	if !errors.Is(err, ErrTooLarge) || !reflect.DeepEqual(out, s) {
		t.Fatalf("title of MaxTitleBytes+1: %v, %+v", err, out.Entries())
	}
}

func TestTitleRoundTrip(t *testing.T) {
	t.Parallel()

	var s Styles
	s = mustWith(t, s, "total", Style{Title: "Total <USD>", Format: Format{Kind: FormatCurrency}})
	s = mustWith(t, s, "day", Style{Title: "Day"})

	b, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}

	// json.Marshal escapes < and > as < and >.
	const want = `{"v":1,"columns":[` +
		`{"name":"total","title":"Total ` + "\\u003cUSD\\u003e" + `","format":{"kind":"currency"}},` +
		`{"name":"day","title":"Day"}]}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}

	got, notes, err := Decode(b)
	if err != nil || len(notes) != 0 || !reflect.DeepEqual(got, s) {
		t.Fatalf("round trip: %+v %v %v", got.Entries(), notes, err)
	}
}

// A saved title is cleaned as a typed one; a title over the limit drops
// that title only, and a title equal to the name is no title.
func TestDecodeTitles(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", MaxTitleBytes+1)
	in := `{"v":1,"columns":[` +
		`{"name":"a","title":"  A\nB "},` +
		`{"name":"b","title":"` + long + `","align":"left"},` +
		`{"name":"c","title":"` + long + `"},` +
		`{"name":"d","title":"d"}]}`

	s, notes, err := Decode([]byte(in))
	if err != nil {
		t.Fatal(err)
	}

	want := []Entry{
		{"a", Style{Title: "A B"}},
		{"b", Style{Align: AlignLeft}},
	}
	if !reflect.DeepEqual(s.Entries(), want) {
		t.Fatalf("got %+v\nwant %+v", s.Entries(), want)
	}

	if j := strings.Join(notes, "\n"); strings.Count(j, "title of 257 bytes exceeds 256") != 2 {
		t.Fatalf("notes %q", notes)
	}
}
