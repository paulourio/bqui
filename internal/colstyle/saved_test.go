package colstyle

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/results"
)

func mustWith(t testing.TB, s Styles, col string, st Style) Styles {
	t.Helper()

	out, _, err := s.With(col, st)
	if err != nil {
		t.Fatalf("With(%q): %v", col, err)
	}

	return out
}

func TestEncodeGolden(t *testing.T) {
	t.Parallel()

	var s Styles
	s = mustWith(t, s, "total", Style{Format: Format{Kind: FormatCurrency}, Align: AlignRight, Background: Background{Kind: BackgroundPercentiles}})
	s = mustWith(t, s, "short_total", Style{Format: Format{Kind: FormatShortCurrency}})
	s = mustWith(t, s, "created_at", Style{Format: Format{Kind: FormatBRDate, Zone: ZoneSaoPaulo}})
	s = mustWith(t, s, "updated_at", Style{Format: Format{Zone: ZoneLocal}})
	s = mustWith(t, s, "customer.name", Style{Align: AlignCenter})

	b, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}

	const want = `{"v":1,"columns":[` +
		`{"name":"total","format":{"kind":"currency"},"align":"right","background":{"kind":"percentiles"}},` +
		`{"name":"short_total","format":{"kind":"shortcurrency"}},` +
		`{"name":"created_at","format":{"kind":"brdate","zone":"America/Sao_Paulo"}},` +
		`{"name":"updated_at","format":{"kind":"","zone":"local"}},` +
		`{"name":"customer.name","align":"center"}]}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}

	got, notes, err := Decode(b)
	if err != nil || len(notes) != 0 {
		t.Fatalf("Decode: %v %v", err, notes)
	}

	if !reflect.DeepEqual(got, s) {
		t.Fatalf("round trip: %+v, want %+v", got, s)
	}
}

func TestWith(t *testing.T) {
	t.Parallel()

	var s Styles
	s = mustWith(t, s, "a", Style{Align: AlignLeft})
	s = mustWith(t, s, "b", Style{Align: AlignRight})
	s2 := mustWith(t, s, "a", Style{Align: AlignCenter})

	if got := s.Get("a").Align; got != AlignLeft {
		t.Fatalf("With changed its receiver: %q", got)
	}

	if es := s2.Entries(); len(es) != 2 || es[0].Column != "b" || es[1].Column != "a" || es[1].Style.Align != AlignCenter {
		t.Fatalf("re-set column is not the newest: %+v", es)
	}

	s3 := mustWith(t, s2, "b", Style{})
	if s3.Len() != 1 || !s3.Get("b").IsZero() {
		t.Fatalf("zero style did not remove: %+v", s3.Entries())
	}

	long := strings.Repeat("x", MaxNameBytes+1)
	if out, _, err := s3.With(long, Style{Align: AlignLeft}); !errors.Is(err, ErrTooLarge) || out.Len() != 1 {
		t.Fatalf("long name: %v, %d entries", err, out.Len())
	}

	if _, _, err := s3.With(long[1:], Style{Align: AlignLeft}); err != nil {
		t.Fatalf("name of MaxNameBytes: %v", err)
	}
}

// TestNameUTF8: a column name that is not valid UTF-8 would come back
// from JSON as another name, so With and Encode refuse it; a valid name
// of MaxNameBytes multi-byte runes round-trips (control).
func TestNameUTF8(t *testing.T) {
	t.Parallel()

	bad := strings.Repeat("\xff", MaxNameBytes)
	base := mustWith(t, Styles{}, "a", Style{Align: AlignLeft})

	if out, _, err := base.With(bad, Style{Align: AlignLeft}); !errors.Is(err, ErrTooLarge) || out.Len() != 1 {
		t.Errorf("With(invalid UTF-8) = %v, %d entries; want ErrTooLarge and s unchanged", err, out.Len())
	}

	if _, err := Encode(Styles{entries: []Entry{{Column: bad, Style: Style{Align: AlignLeft}}}}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Encode(invalid UTF-8) = %v, want ErrTooLarge", err)
	}

	good := strings.Repeat("é", MaxNameBytes/2)
	s := mustWith(t, base, good, Style{Align: AlignRight})

	b, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}

	got, notes, err := Decode(b)
	if err != nil || len(notes) != 0 || got.Get(good).Align != AlignRight || got.Len() != 2 {
		t.Fatalf("round trip of a %d-byte name: %+v, %v, %v", len(good), got.Entries(), notes, err)
	}
}

func TestWithMaxColumns(t *testing.T) {
	t.Parallel()

	var s Styles

	st := Style{Align: AlignLeft}
	for i := range MaxColumns {
		var dropped []string

		s, dropped, _ = s.With(fmt.Sprint("c", i), st)
		if len(dropped) != 0 {
			t.Fatalf("column %d dropped %v", i, dropped)
		}
	}

	s, dropped, err := s.With("new", st)
	if err != nil || !reflect.DeepEqual(dropped, []string{"c0"}) {
		t.Fatalf("257th column: dropped %v, %v", dropped, err)
	}

	if s.Len() != MaxColumns || s.Get("c0") != (Style{}) || s.Get("new") != st {
		t.Fatalf("after drop: %d entries", s.Len())
	}
}

// TestDecodeRatio reads the retired Ratio formats' saved names ("ratio",
// "ratio2", "ratio4") as FormatRatio with Precision 3/2/4, and
// "ratiofull" as FormatRatio with Auto precision. An explicit precision
// in the saved JSON takes precedence over the retired kind's default.
func TestDecodeRatio(t *testing.T) {
	t.Parallel()

	in := `{"v":1,"columns":[{"name":"a","format":{"kind":"ratio"}},{"name":"b","format":{"kind":"ratio2"}},` +
		`{"name":"c","format":{"kind":"ratio4"}},{"name":"d","format":{"kind":"ratiofull"}},` +
		`{"name":"e","format":{"kind":"ratio","precision":1}}]}`

	s, notes, err := Decode([]byte(in))
	if err != nil || len(notes) != 0 {
		t.Fatalf("Decode: %v %v", err, notes)
	}

	want := map[string]Format{
		"a": {Kind: FormatRatio, Precision: Decimals(3)},
		"b": {Kind: FormatRatio, Precision: Decimals(2)},
		"c": {Kind: FormatRatio, Precision: Decimals(4)},
		"d": {Kind: FormatRatio, Precision: PrecisionAuto},
		"e": {Kind: FormatRatio, Precision: Decimals(1)},
	}
	for col, wf := range want {
		if got := s.Get(col).Format; got != wf {
			t.Errorf("%s: %+v, want %+v", col, got, wf)
		}

		if got := Title(s.Get(col).Format.Kind); got != "Ratio" {
			t.Errorf("%s title: %q, want Ratio", col, got)
		}
	}

	// Decoded legacy kinds render identically to before.
	enUS, _ := formatters(t)
	wantText := map[string]string{"a": "0.123", "b": "0.12", "c": "0.1235", "d": "0.123456", "e": "0.1"}
	for col, wt := range wantText {
		if got, ok := enUS.Text(s.Get(col).Format, results.TypeFloat64, 0.123456); !ok || got != wt {
			t.Errorf("%s text: (%q, %v), want (%q, true)", col, got, ok, wt)
		}
	}
}

// TestEncodeRatio saves Ratio with explicit decimals under a retired
// Ratio kind, which a bqui before the Precision menu shows with the same
// decimals ("ratiofull" with a precision there means at most that many),
// and reads each form back as the same Ratio.
func TestEncodeRatio(t *testing.T) {
	t.Parallel()

	want := map[Precision]string{
		PrecisionAuto: `{"kind":"ratiofull"}`,
		Decimals(0):   `{"kind":"ratio2","precision":0}`,
		Decimals(1):   `{"kind":"ratio","precision":1}`,
		Decimals(2):   `{"kind":"ratio","precision":2}`,
		Decimals(3):   `{"kind":"ratio","precision":3}`,
		Decimals(4):   `{"kind":"ratio","precision":4}`,
		Decimals(5):   `{"kind":"ratio","precision":5}`,
		Decimals(6):   `{"kind":"ratio","precision":6}`,
	}
	if len(want) != len(Precisions) {
		t.Fatalf("%d cases for %d precisions", len(want), len(Precisions))
	}

	for _, prec := range Precisions {
		s := mustWith(t, Styles{}, "r", Style{Format: Format{Kind: FormatRatio, Precision: prec}})

		b, err := Encode(s)
		if err != nil {
			t.Fatal(err)
		}

		if w := `{"v":1,"columns":[{"name":"r","format":` + want[prec] + `}]}`; string(b) != w {
			t.Errorf("Ratio precision %v: got  %s\nwant %s", prec, b, w)
		}

		got, notes, err := Decode(b)
		if err != nil || len(notes) != 0 || !reflect.DeepEqual(got, s) {
			t.Errorf("Ratio precision %v round trip: %+v, %v %v", prec, got.Get("r").Format, notes, err)
		}
	}

	// Control: other kinds keep their own kind next to a precision.
	b, err := Encode(mustWith(t, Styles{}, "n", Style{Format: Format{Kind: FormatNumber, Precision: Decimals(3)}}))
	if err != nil || !strings.Contains(string(b), `"format":{"kind":"number","precision":3}`) {
		t.Errorf("Number precision 3: %s, %v", b, err)
	}
}

func TestDecodeTolerant(t *testing.T) {
	t.Parallel()

	in := `{"v":2,"future":{"x":1},"columns":[` +
		`{"name":"a","format":{"kind":"sparkline","decimals":3},"align":"center"},` +
		`{"name":"b","format":{"kind":"bytes","units":"si"},"align":"diagonal"},` +
		`{"name":"c","background":{"kind":"rainbow"}},` +
		`{"name":"d","format":{"kind":"yesno"},"background":{"kind":"minavgmax","reverse":true}},` +
		`{"name":"d","align":"left"},` +
		`{"name":"e","format":{"kind":"month","zone":"Mars/Olympus_Mons"}}]}`

	s, notes, err := Decode([]byte(in))
	if err != nil {
		t.Fatal(err)
	}

	want := []Entry{
		{"a", Style{Align: AlignCenter}},
		{"b", Style{Format: Format{Kind: FormatBytes}}},
		{"d", Style{Align: AlignLeft}}, // the last of the duplicates wins
		{"e", Style{Format: Format{Kind: FormatMonth}}},
	}
	if !reflect.DeepEqual(s.Entries(), want) {
		t.Fatalf("got %+v\nwant %+v", s.Entries(), want)
	}

	for _, frag := range []string{`unknown format "sparkline"`, `unknown alignment "diagonal"`, `unknown background "rainbow"`, `"d" appears twice`, `unknown time zone "Mars/Olympus_Mons"`} {
		if !strings.Contains(strings.Join(notes, "\n"), frag) {
			t.Errorf("notes %q lack %q", notes, frag)
		}
	}
}

// TestDecodeLocalTime reads the retired Local Time format as the raw
// text in the Mac's zone, which is what it showed.
func TestDecodeLocalTime(t *testing.T) {
	t.Parallel()

	s, notes, err := Decode([]byte(`{"v":1,"columns":[{"name":"at","format":{"kind":"localtime"},"align":"left"}]}`))
	if err != nil || len(notes) != 0 {
		t.Fatalf("Decode: %v %v", err, notes)
	}

	want := Style{Format: Format{Zone: ZoneLocal}, Align: AlignLeft}
	if got := s.Get("at"); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	b, err := Encode(s)
	if err != nil || string(b) != `{"v":1,"columns":[{"name":"at","format":{"kind":"","zone":"local"},"align":"left"}]}` {
		t.Fatalf("saved again as %s, %v", b, err)
	}
}

func TestDecodeErrors(t *testing.T) {
	t.Parallel()

	for _, in := range []string{``, `[]`, `{"columns":[]}`, `{"v":0}`, `{"v":1,"columns":{}}`} {
		if _, _, err := Decode([]byte(in)); err == nil {
			t.Errorf("%q decoded", in)
		}
	}
}

func TestDecodeMaxBytes(t *testing.T) {
	t.Parallel()

	head := `{"v":1,"columns":[{"name":"a","align":"left"}]`
	ok := []byte(head + strings.Repeat(" ", MaxBytes-len(head)-1) + `}`)
	if len(ok) != MaxBytes {
		t.Fatalf("control is %d bytes", len(ok))
	}

	if s, _, err := Decode(ok); err != nil || s.Len() != 1 {
		t.Fatalf("record of MaxBytes: %v", err)
	}

	over := []byte(head + strings.Repeat(" ", MaxBytes-len(head)) + `}`)
	if _, _, err := Decode(over); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("record of MaxBytes+1: %v", err)
	}
}

func TestEncodeMaxBytes(t *testing.T) {
	t.Parallel()

	// Grow names past MaxBytes: With drops the oldest columns so the record
	// always fits, and keeps the newest.
	var s Styles

	st := Style{Align: AlignLeft}
	name := strings.Repeat("n", 100)
	firstDrop := -1

	for i := range 200 {
		col := fmt.Sprintf("%s%03d", name, i)

		next, dropped, err := s.With(col, st)
		if err != nil {
			t.Fatal(err)
		}

		if len(dropped) > 0 && firstDrop < 0 {
			firstDrop = i

			// Control: without the drop the record would have been over.
			all := Styles{entries: append(slices.Clone(s.entries), Entry{Column: col, Style: st})}
			if _, encErr := Encode(all); !errors.Is(encErr, ErrTooLarge) {
				t.Fatalf("drop at column %d though the record fits: %v", i, encErr)
			}
		}

		b, err := Encode(next)
		if err != nil || len(b) > MaxBytes || next.Get(col) != st {
			t.Fatalf("column %d: %d bytes, %v", i, len(b), err)
		}

		s = next
	}

	if firstDrop < 0 || s.Get(fmt.Sprintf("%s%03d", name, 0)) != (Style{}) {
		t.Fatalf("no column was dropped (first drop %d)", firstDrop)
	}
}

func TestDecodeMaxColumns(t *testing.T) {
	t.Parallel()

	build := func(n int) []byte {
		var b strings.Builder

		b.WriteString(`{"v":1,"columns":[`)

		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}

			fmt.Fprintf(&b, `{"name":"%d","align":"left"}`, i)
		}

		b.WriteString(`]}`)

		return []byte(b.String())
	}

	s, notes, err := Decode(build(MaxColumns))
	if err != nil || s.Len() != MaxColumns || len(notes) != 0 {
		t.Fatalf("MaxColumns: %d, %v, %v", s.Len(), notes, err)
	}

	s, notes, err = Decode(build(MaxColumns + 1))
	if err != nil || s.Len() != MaxColumns || len(notes) != 1 || s.Get("0") != (Style{}) {
		t.Fatalf("MaxColumns+1: %d, %v, %v", s.Len(), notes, err)
	}
}

func TestEnabled(t *testing.T) {
	t.Parallel()

	types := []string{
		results.TypeInt64, results.TypeFloat64, results.TypeNumeric, results.TypeBigNumeric,
		results.TypeBool, results.TypeString, results.TypeTimestamp, results.TypeDate,
		results.TypeDatetime, results.TypeTime,
	}
	want := map[FormatKind]string{
		FormatBytes:         "IFNB......",
		FormatCurrency:      "IFNB......",
		FormatShortCurrency: "IFNB......",
		FormatQuantity:      "IFNB......",
		FormatPercent:       "IFNB......",
		FormatSI:            "IFNB......",
		FormatNumber:        "IFNB......",
		FormatRatio:         ".FNB......",
		FormatYesNo:         "I...b.....",
		FormatDuration:      "IFNB......",
		FormatDate:          "......T.X.",
		FormatSeconds:       "......T.XC",
		FormatMonth:         "......TDX.",
		FormatMonthName:     "......TDX.",
		FormatISO:           "......T.XC",
		FormatMacStyle:      "......TDXC",
		FormatMacDate:       "......T.X.",
		FormatBrazilian:     "......TDX.",
		FormatBRDate:        "......T.X.",
		FormatBRExtended:    "......TDX.",
		FormatBRExtDate:     "......T.X.",
		FormatBRMonth:       "......TDX.",
		FormatRelative:      "......TD..",
		FormatDefault:       "IFNBbSTDXC",
	}
	marks := "IFNBbSTDXC"

	for k, w := range want {
		var got strings.Builder

		for i, typ := range types {
			if Enabled(k, typ) {
				got.WriteByte(marks[i])
			} else {
				got.WriteByte('.')
			}
		}

		if got.String() != w {
			t.Errorf("%q: got %s, want %s", k, got.String(), w)
		}
	}

	if Enabled("sparkline", results.TypeInt64) {
		t.Error("unknown kind enabled")
	}

	if len(kinds) != len(want)-1 {
		t.Errorf("the format table has %d entries, this test %d", len(kinds), len(want)-1)
	}

	for _, ki := range kinds {
		if Title(ki.kind) == "" {
			t.Errorf("%q has no title", ki.kind)
		}

		if _, ok := NumberSpec(ki.kind); ok == IsDate(ki.kind) && ki.kind != FormatYesNo {
			t.Errorf("%q: number spec %v, date %v", ki.kind, ok, IsDate(ki.kind))
		}
	}

	for _, k := range Kinds() {
		if IsDate(k) {
			t.Errorf("Kinds() lists the Date & Time format %q", k)
		}
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"v":1,"columns":[{"name":"total","format":{"kind":"currency"},"align":"right"}]}`))
	f.Add([]byte(`{"v":3,"columns":[{"name":"a","background":{"kind":"minavgmax"}},{"name":"a"}]}`))
	f.Add([]byte(`{"v":1,"columns":[{"name":"é\"","align":"left"}]}`))

	f.Fuzz(func(t *testing.T, b []byte) {
		s, _, err := Decode(b)
		if err != nil {
			return
		}

		if s.Len() > MaxColumns {
			t.Fatalf("%d columns", s.Len())
		}

		enc, err := Encode(s)
		if err != nil {
			// A decoded record can re-encode longer (escapes); only the
			// size bound may refuse it.
			if !errors.Is(err, ErrTooLarge) {
				t.Fatal(err)
			}

			return
		}

		again, notes, err := Decode(enc)
		if err != nil || len(notes) != 0 || !reflect.DeepEqual(again, s) {
			t.Fatalf("round trip: %v %v\n%+v\n%+v", err, notes, again.Entries(), s.Entries())
		}
	})
}
