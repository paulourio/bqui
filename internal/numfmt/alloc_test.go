package numfmt

import "testing"

func TestFormatSingleAlloc(t *testing.T) {
	loc, err := EnUS.Check()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		spec Spec
		val  Value
	}{
		{"bytes_iec", Bytes(IEC), Int(1_572_864)},
		{"bytes_neg", Bytes(IEC).WithNegative(Parens), Int(-1_572_864)},
		{"dur_units", Duration(Millis, Units), Int(3_723_000)},
		{"dur_submin", Duration(Millis, Units), Int(4_250)},
		{"dur_clock", Duration(Millis, Clock), Int(3_723_450)},
		{"dur_compact", Duration(Millis, Compact), Int(3_723_000)},
		{"currency", Currency("$"), Float(-1234.56)},
		{"currency_iso", Currency("USD"), Float(1234.56)},
		{"short_currency", Currency("$").WithShort(true), Int(1_250_000)},
		{"percent", Percent(), Float(0.125)},
		{"si", SI(), Int(1_500_000)},
		{"number_neg", Number(), Int(-1234567)},
	}
	for _, tc := range cases {
		allocs := testing.AllocsPerRun(100, func() {
			s, err := tc.spec.FormatChecked(loc, tc.val)
			if err != nil || s == "" {
				t.Fatalf("%s: %q, %v", tc.name, s, err)
			}
		})
		if allocs != 1 {
			t.Errorf("%s: %.1f allocs/run, want 1", tc.name, allocs)
		}
	}
}
