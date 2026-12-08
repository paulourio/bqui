package numfmt

import (
	"errors"
	"strings"
	"testing"
)

var (
	ptBR = Locale{Decimal: ",", Group: ".", Primary: 3}
	deCH = Locale{Decimal: ".", Group: "’", Primary: 3}
	frFR = Locale{Decimal: ",", Group: " ", Primary: 3}
	hiIN = Locale{Decimal: ".", Group: ",", Primary: 3, Secondary: 2}
)

func mustFormatIn(t *testing.T, s Spec, loc Locale, n Value) string {
	t.Helper()

	out, err := s.FormatIn(loc, n)
	if err != nil {
		t.Fatalf("FormatIn(%+v): %v", loc, err)
	}

	return out
}

func TestFormatInLocales(t *testing.T) {
	t.Parallel()

	dec := func(s string) Value { return mustDecimal(t, s) }
	cases := []struct {
		loc  Locale
		spec Spec
		in   Value
		want string
	}{
		{ptBR, Number(), dec("1234567.89"), "1.234.567,89"},
		{ptBR, Number().WithDecimals(2), Int(-1234), "-1.234,00"},
		{ptBR, Number().WithGrouping(false), dec("1234.5"), "1234,5"},
		{ptBR, Percent(), Float(0.125), "12,5%"},
		{ptBR, Bytes(IEC), Int(1572864), "1,50 MiB"},
		{ptBR, SI(), Int(1234567), "1,23M"},
		{ptBR, Currency("R$").WithShort(true), Int(1234567), "R$1,2M"},
		{ptBR, Currency("R$").WithShort(true), Int(1234560000000000), "R$1.234,6T"},
		{ptBR, Number(), Float(1.5e-7), "1,5e-07"},
		{ptBR, Number(), dec("1e41"), "1e+41"},
		{ptBR, Duration(Seconds, Units), dec("4.25"), "4,25s"},
		{ptBR, Duration(Millis, Clock), Int(3723500), "1:02:03,5"},
		{ptBR, Duration(Hours, Units).WithDecimals(1), Int(0), "0,0s"},
		{ptBR, Duration(Days, Units), Int(1234), "1.234d"},
		{deCH, Number(), Int(1234567), "1’234’567"},
		{frFR, Number(), dec("-1234567.5"), "-1 234 567,5"},
		{hiIN, Number(), dec("12345678.9"), "1,23,45,678.9"},
		{hiIN, Number(), Int(123), "123"},
		{hiIN, Number(), Int(1234), "1,234"},
		{hiIN, Number(), Int(12345), "12,345"},
		{hiIN, Number(), Int(123456), "1,23,456"},
		{Locale{Decimal: ".", Group: ",", Primary: 4}, Number(), Int(123456789), "1,2345,6789"},
		{Locale{Decimal: ",", Group: "", Primary: 3}, Number(), Int(1234567), "1234567"},
	}

	for _, c := range cases {
		if got := mustFormatIn(t, c.spec, c.loc, c.in); got != c.want {
			t.Errorf("%+v %v %+v: got %q, want %q", c.loc, c.spec, c.in, got, c.want)
		}
	}
}

// TestFormatInKeepsSpecEqual checks that rendering in a locale does not
// leak into the spec a caller holds.
func TestFormatInKeepsSpecEqual(t *testing.T) {
	t.Parallel()

	s := Number().WithDecimals(2)
	mustFormatIn(t, s, ptBR, Int(1))

	if s != Number().WithDecimals(2) {
		t.Fatal("FormatIn changed the spec")
	}

	if got := mustFormat(t, s, Int(1234)); got != "1,234.00" {
		t.Fatalf("Format after FormatIn = %q", got)
	}
}

func TestLocaleValidate(t *testing.T) {
	t.Parallel()

	sep8, sep9 := strings.Repeat("'", MaxSeparatorBytes), strings.Repeat("'", MaxSeparatorBytes+1)

	good := []Locale{
		EnUS, ptBR, deCH, frFR, hiIN,
		{Decimal: ".", Group: sep8, Primary: 3},
		{Decimal: sep8, Group: ",", Primary: 9, Secondary: 9},
	}
	for _, l := range good {
		if err := l.Validate(); err != nil {
			t.Errorf("%+v: %v", l, err)
		}
	}

	bad := []Locale{
		{},
		{Decimal: ".", Group: sep9, Primary: 3},
		{Decimal: sep9, Group: ",", Primary: 3},
		{Decimal: ".", Group: ".", Primary: 3},
		{Decimal: ".", Group: ",", Primary: 0},
		{Decimal: ".", Group: ",", Primary: 10},
		{Decimal: ".", Group: ",", Primary: 3, Secondary: 10},
		{Decimal: ".", Group: ",", Primary: 3, Secondary: -1},
		{Decimal: "1", Group: ",", Primary: 3},
		{Decimal: ".", Group: "-", Primary: 3},
		{Decimal: ".", Group: "\x00", Primary: 3},
		{Decimal: ".", Group: "\xff", Primary: 3},
	}
	for _, l := range bad {
		if err := l.Validate(); !errors.Is(err, ErrSpec) {
			t.Errorf("%+v: got %v, want ErrSpec", l, err)
		}

		if _, err := Number().FormatIn(l, Int(1)); !errors.Is(err, ErrSpec) {
			t.Errorf("FormatIn(%+v): got %v, want ErrSpec", l, err)
		}
	}
}

// TestFormatChecked: a checked locale formats as FormatIn does; the zero
// CheckedLocale is EnUS; Check refuses what Validate refuses.
func TestFormatChecked(t *testing.T) {
	t.Parallel()

	c, err := ptBR.Check()
	if err != nil {
		t.Fatal(err)
	}

	n := mustDecimal(t, "-1234567.891")
	for _, s := range []Spec{Number(), Percent(), Bytes(IEC), Number().WithDecimals(2)} {
		want := mustFormatIn(t, s, ptBR, n)
		if got, err := s.FormatChecked(c, n); err != nil || got != want {
			t.Errorf("%v: %q, %v; FormatIn %q", s, got, err, want)
		}

		if got, _ := s.FormatChecked(CheckedLocale{}, n); got != mustFormat(t, s, n) {
			t.Errorf("%v: zero CheckedLocale gave %q", s, got)
		}
	}

	if _, err := (Locale{}).Check(); !errors.Is(err, ErrSpec) {
		t.Errorf("Check of the zero Locale: %v", err)
	}
}

// TestFormatInOutputBound shows that long separators can reach
// MaxOutputBytes, which is an error rather than a longer string.
func TestFormatInOutputBound(t *testing.T) {
	t.Parallel()

	wide := Locale{Decimal: ".", Group: strings.Repeat("'", MaxSeparatorBytes), Primary: 1}
	n := mustDecimal(t, strings.Repeat("9", MaxIntegerDigits))

	if _, err := Number().FormatIn(wide, n); !errors.Is(err, ErrTooLong) {
		t.Fatalf("got %v, want ErrTooLong", err)
	}

	if _, err := Number().FormatIn(wide, Int(99999)); err != nil {
		t.Fatalf("control: %v", err)
	}
}
