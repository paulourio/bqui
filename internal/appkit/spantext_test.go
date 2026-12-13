package appkit

import (
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/plan"
	"github.com/paulourio/bqui/internal/sqlmap"
)

const (
	bom  = "\xef\xbb\xbf" // U+FEFF
	repl = string(utf8.RuneError)
)

// A span keeps all its text: an invalid byte, a NUL and a byte order mark
// each show as one U+FFFD. The span used to be dropped whole for one bad
// byte (4097 bytes gone), cut at its NUL, and lose a leading U+FEFF.
func TestCleanSpanTextKeepsEveryUnit(t *testing.T) {
	big := strings.Repeat("A", 2048) + "\xff" + strings.Repeat("B", 2048)

	for _, tc := range []struct {
		name, in, want string
		units          uint64
	}{
		{"invalid byte in a 4097-byte span", big, strings.Repeat("A", 2048) + repl + strings.Repeat("B", 2048), 4097},
		{"leading byte order mark", bom + "literal_body", repl + "literal_body", 13},
		{"interior byte order mark", "a" + bom + "b", "a" + repl + "b", 3},
		{"NUL", "abc\x00def", "abc" + repl + "def", 7},
		{"cut sequence, one per byte", "x\xe2\x82y", "x" + repl + repl + "y", 4},
		{"surrogate pair counts two", "a😀", "a😀", 3},
		{"plain text, control", "SELECT 1", "SELECT 1", 8},
		{"empty, control", "", "", 0},
	} {
		got, n := cleanSpanText(tc.in)
		if got != tc.want || n != tc.units {
			t.Errorf("%s: cleanSpanText = %q, %d units; want %q, %d", tc.name, got, n, tc.want, tc.units)
		}

		if n != uint64(len(utf16.Encode([]rune(got)))) {
			t.Errorf("%s: %d units counted, the text has %d", tc.name, n, len(utf16.Encode([]rune(got))))
		}
	}
}

// Plain text comes back without a copy.
func TestCleanSpanTextPlainDoesNotAllocate(t *testing.T) {
	text := strings.Repeat("SELECT naïve ☃ FROM t; ", 20)

	if n := testing.AllocsPerRun(100, func() { _, _ = cleanSpanText(text) }); n != 0 {
		t.Errorf("cleanSpanText allocated %v times on valid text, want 0", n)
	}
}

// StatementPane shows highlighted SQL (app.HighlightSQL spans through
// cleanSpanText) and boxes sqlmap's UTF-16 ranges on it, so the boxes must
// land on the SQL they name whatever bytes the text holds. An invalid byte
// or a NUL used to shift every box after it (12 units past the text), and
// a U+FEFF that led a span to shift them by one.
func TestStatementPaneBoxesMatchSpanText(t *testing.T) {
	const shk = "bigquery-public-data.samples.shakespeare"

	readWord := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{
			Id:   0,
			Name: "S00: Read",
			Steps: []*bigquery.ExplainQueryStep{
				{Kind: "READ", Substeps: []string{"$1:word", "FROM " + shk}},
				{Kind: "WRITE", Substeps: []string{"$1", "TO __stage00_output"}},
			},
		}},
	}}})
	readFilter := plan.FromJob(&bigquery.Job{Statistics: &bigquery.JobStatistics{Query: &bigquery.JobStatistics2{
		QueryPlan: []*bigquery.ExplainQueryStage{{
			Id:   0,
			Name: "S00: Input",
			Steps: []*bigquery.ExplainQueryStep{
				{Kind: "READ", Substeps: []string{"$1:a, $2:flag", "FROM proj.ds.tbl"}},
				{Kind: "FILTER", Substeps: []string{"$2"}},
				{Kind: "WRITE", Substeps: []string{"$1", "TO __stage00_output"}},
			},
		}},
	}}})

	for _, tc := range []struct {
		name string
		sql  string
		plan *plan.Plan
	}{
		{"raw byte in a bytes literal", "SELECT b'raw\xffbytes', a FROM `proj.ds.tbl` WHERE flag", readFilter},
		{"byte order mark in a string", "SELECT /*c*/'" + bom + "' AS x, word FROM `" + shk + "`", readWord},
		{"Latin-1 byte in a comment", "-- latin1 \xe9 comment\nSELECT word FROM `" + shk + "`", readWord},
		{"raw byte alone in a bytes literal", "SELECT b'\xff', word FROM `" + shk + "`", readWord},
		{"NUL in a comment", "/* a\x00bcdef */ SELECT word FROM `" + shk + "`", readWord},
		{"plain, control", "SELECT word FROM `" + shk + "`", readWord},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := sqlmap.Build(t.Context(), tc.sql, tc.plan)
			if err != nil {
				t.Fatal(err)
			}

			boxes := m.Stage(0).Boxes
			if len(boxes) == 0 {
				t.Fatalf("no boxes (note %q)", m.Note)
			}

			var (
				b     strings.Builder
				units uint64
			)

			for _, sp := range app.HighlightSQL(tc.sql) {
				text, n := cleanSpanText(sp.Text)
				b.WriteString(text)
				units += n
			}

			shown := utf16.Encode([]rune(b.String()))
			if uint64(len(shown)) != units {
				t.Fatalf("spans count %d units, the text has %d", units, len(shown))
			}

			for _, bx := range boxes {
				want := tc.sql[bx.Start:bx.End]
				if int(bx.End16) > len(shown) || bx.Start16 > bx.End16 {
					t.Errorf("box %s %q at [%d,%d) is past the %d-unit text", bx.Kind, want, bx.Start16, bx.End16, len(shown))

					continue
				}

				if got := string(utf16.Decode(shown[bx.Start16:bx.End16])); got != want {
					t.Errorf("box %s at [%d,%d) shows %q, want %q", bx.Kind, bx.Start16, bx.End16, got, want)
				}
			}
		})
	}
}
