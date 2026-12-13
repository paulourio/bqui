package numfmt

import "testing"

// TestParseLocaleSigns: a "-" that the positive pattern holds as text
// is no sign, so negatives still get one; a CLDR negative pattern with
// U+2212 gets no second minus; two apostrophes are one. A negative pattern
// with a sign of its own is kept (control).
func TestParseLocaleSigns(t *testing.T) {
	format := func(dec, group, pos, neg, sym string, n Value) string {
		t.Helper()

		l, err := ParseLocale(dec, group, pos, neg)
		if err != nil {
			t.Fatal(err)
		}

		s, _ := Currency(sym).FormatIn(l, n)

		return s
	}

	for _, c := range []struct {
		name, dec, group, pos, neg, sym string
		n                               Value
		want                            string
	}{
		{"text dash, no negative", ".", ",", "'US-'¤#,##0.00", "", "$", Int(-5), "-US-$5.00"},
		{"text dash, same negative", ".", ",", "'US-'¤#,##0.00", "'US-'¤#,##0.00", "$", Int(-5), "-US-$5.00"},
		{"text dash, positive", ".", ",", "'US-'¤#,##0.00", "", "$", Int(5), "US-$5.00"},
		{"U+2212", ",", " ", "#,##0.00 ¤", "−#,##0.00 ¤", "kr", Float(-1234.5), "−1 234,50 kr"},
		{"escaped apostrophe", ".", ",", "'Int''l '¤#,##0.00", "", "$", Int(5), "Int'l $5.00"},
		{"apostrophe unquoted", ".", ",", "¤#,##0.00'' ", "", "$", Int(5), "$5.00' "},
		{"control: own sign", ".", ",", "¤#,##0.00", "(¤#,##0.00)", "$", Int(-5), "($5.00)"},
		{"control: plain", ".", ",", "¤#,##0.00", "", "$", Int(-5), "-$5.00"},
	} {
		if got := format(c.dec, c.group, c.pos, c.neg, c.sym, c.n); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
