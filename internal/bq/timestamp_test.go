package bq

import (
	"testing"
	"time"
)

// TestParseTimestampExact: the legacy decimal-seconds form is read
// exactly, so the last microsecond of 9999 stays in 9999 and the first
// microsecond after year 1 is kept; digits past the sixth round half
// away from zero, and integer text stays microseconds (control).
func TestParseTimestampExact(t *testing.T) {
	for _, c := range []struct {
		in   string
		want time.Time
	}{
		{"253402300799.999999", time.Date(9999, 12, 31, 23, 59, 59, 999_999_000, time.UTC)},
		{"-62135596799.999999", time.Date(1, 1, 1, 0, 0, 0, 1_000, time.UTC)},
		{"1.4057654400E9", time.Unix(1405765440, 0).UTC()},
		{"1405765440.1234565", time.UnixMicro(1405765440123457).UTC()},
		{"-1.5e-6", time.UnixMicro(-2).UTC()},
		{"+0.0000004", time.UnixMicro(0).UTC()},
		{".5", time.UnixMicro(500000).UTC()},
		{"1.", time.Unix(1, 0).UTC()},
		{"0E-64", time.UnixMicro(0).UTC()},
		{"1700000000", time.UnixMicro(1700000000).UTC()}, // control: microseconds
	} {
		got, err := parseTimestamp(c.in)
		if err != nil || !got.Equal(c.want) {
			t.Errorf("parseTimestamp(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}

	for _, in := range []string{"", ".", "1e", "NaN", "Infinity", "1e400", "1.2.3", "--1.5", "1.5e9x", "9223372036854.775808", "99999999999999.9"} {
		if got, err := parseTimestamp(in); err == nil {
			t.Errorf("parseTimestamp(%q) = %v, want an error", in, got)
		}
	}

	// The largest value int64 microseconds hold still parses.
	if got, err := parseTimestamp("9223372036854.775807"); err != nil || got.UnixMicro() != 9223372036854775807 {
		t.Errorf("max = %v, %v", got, err)
	}
}
