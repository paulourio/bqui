package numfmt

import (
	"errors"
	"strings"
	"testing"
)

func TestParseSpec(t *testing.T) {
	t.Parallel()

	cases := []struct {
		text string
		want Spec
		str  string
	}{
		{"number", Number(), "number"},
		{"  number   decimals=2 nogroup ", Number().WithDecimals(2).WithGrouping(false), "number decimals=2 nogroup"},
		{"percent decimals=0", Percent().WithDecimals(0), "percent decimals=0"},
		{"bytes", Bytes(IEC), "bytes"},
		{"bytes iec decimals=1", Bytes(IEC).WithDecimals(1), "bytes decimals=1"},
		{"bytes si", Bytes(SIBytes), "bytes si"},
		{"bytes trim si", Bytes(SIBytes).WithTrimmedZeros(true), "bytes si trim"},
		{"si", SI(), "si"},
		{"duration", Duration(Millis, Units), "duration"},
		{"duration µs compact", Duration(Micros, Compact), "duration us compact"},
		{"duration clock min decimals=3", Duration(Minutes, Clock).WithDecimals(3), "duration min clock decimals=3"},
		{"currency $ parens", Currency("$").WithNegative(Parens), "currency $ parens"},
		{"currency R$ short", Currency("R$").WithShort(true), "currency R$ short"},
		{"currency USD short decimals=0 nogroup", Currency("USD").WithShort(true).WithDecimals(0).WithGrouping(false), "currency USD short decimals=0 nogroup"},
		{"currency USD decimals=0 nogroup", Currency("USD").WithDecimals(0).WithGrouping(false), "currency USD decimals=0 nogroup"},
		{"number decimals=38", Number().WithDecimals(38), "number decimals=38"},
		{"number maxdecimals=6 nogroup", Number().WithMaxDecimals(6).WithGrouping(false), "number maxdecimals=6 nogroup"},
		{"percent maxdecimals=3", Percent().WithMaxDecimals(3), "percent maxdecimals=3"},
	}

	for _, c := range cases {
		got, err := Parse(c.text)
		if err != nil {
			t.Errorf("Parse(%q): %v", c.text, err)
			continue
		}

		if got != c.want {
			t.Errorf("Parse(%q) = %+v, want %+v", c.text, got, c.want)
		}

		if s := got.String(); s != c.str {
			t.Errorf("String() of %q = %q, want %q", c.text, s, c.str)
		}
	}
}

func TestParseSpecErrors(t *testing.T) {
	t.Parallel()

	bad := map[string]string{
		"":                                   "empty",
		"money":                              `"money"`,
		"currency":                           "symbol",
		"currency a=b":                       "a=b",
		"number decimals=39":                 "decimals=39",
		"number decimals=-1":                 "decimals=-1",
		"number decimals=":                   "decimals=",
		"number decimals=0001":               "decimals=0001",
		"number nogroup nogroup":             "nogroup",
		"number decimals=1 decimals=2":       "decimals=2",
		"number maxdecimals=39":              "maxdecimals=39",
		"number maxdecimals=1 maxdecimals=2": "maxdecimals=2",
		"currency $ maxdecimals=2":           "maxdecimals=2",
		"number si":                          `"si"`,
		"number short":                       `"short"`,
		"currency $ short short":             `"short"`,
		"percent ms":                         `"ms"`,
		"duration ms s":                      `"s"`,
		"duration clock compact":             `"compact"`,
		"bytes iec si":                       `"si"`,
		"duration weeks":                     `"weeks"`,
	}

	for text, token := range bad {
		_, err := Parse(text)
		if !errors.Is(err, ErrSpec) || !strings.Contains(err.Error(), token) {
			t.Errorf("Parse(%q) = %v, want ErrSpec naming %s", text, err, token)
		}
	}
}

func TestParseSpecBound(t *testing.T) {
	t.Parallel()

	at := "number" + strings.Repeat(" ", MaxSpecBytes-len("number"))
	if _, err := Parse(at); err != nil {
		t.Errorf("text of MaxSpecBytes: %v", err)
	}

	if _, err := Parse(at + " "); !errors.Is(err, ErrTooLong) {
		t.Errorf("text over MaxSpecBytes: %v, want ErrTooLong", err)
	}
}

func FuzzParseSpec(f *testing.F) {
	for _, s := range []string{"number", "currency R$ parens decimals=2", "currency R$ short parens", "duration us clock", "bytes si nogroup", "si decimals=38", "percent decimals=7 parens"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, text string) {
		s, err := Parse(text)
		if err != nil {
			return
		}

		again, err := Parse(s.String())
		if err != nil || again != s {
			t.Fatalf("%q → %q → %+v, %v; want %+v", text, s.String(), again, err, s)
		}
	})
}
