package chartdata

import "testing"

func TestParseScaledZeroAllocAndEdges(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"0", 0, true},
		{"-0.0", 0, true},
		{"3", 3_000_000_000, true},
		{"-12.5", -12_500_000_000, true},
		{"+12.500000000", 12_500_000_000, true},
		{".25", 250_000_000, true},
		{"1.000000001", 1_000_000_001, true},
		{"9223372036.854775807", 9_223_372_036_854_775_807, true},
		{"9223372036.854775808", 0, false}, // int64 overflow
		{"1.0000000001", 0, false},         // > 9 fraction digits
		{"1e5", 0, false},                  // exponent rejected
		{"", 0, false},
		{".", 0, false},
	}

	for _, c := range cases {
		got, ok := parseScaled(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseScaled(%q) = (%d, %v), want (%d, %v)", c.in, got, ok, c.want, c.ok)
		}
	}

	if allocs := testing.AllocsPerRun(100, func() {
		_, _ = parseScaled("-123456.7890123")
	}); allocs != 0 {
		t.Errorf("parseScaled allocated %v times, want 0", allocs)
	}
}
