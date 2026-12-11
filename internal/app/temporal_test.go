package app

import (
	"strconv"
	"testing"
)

func TestDecodePlanLiteral(t *testing.T) {
	const dt = 142480525536264192 // 2024-12-10T08:30:00

	for _, tc := range []struct {
		typ  Temporal
		lit  string
		want string
		ok   bool
	}{
		{TemporalDate, "0", "1970-01-01", true},
		{TemporalDate, "20123", "2025-02-04", true},
		{TemporalDate, "20067", "2024-12-10", true},
		{TemporalDate, "-1", "1969-12-31", true},
		{TemporalDate, "-3654", "1959-12-31", true},
		{TemporalDate, "-719162", "0001-01-01", true},
		{TemporalDate, "2932896", "9999-12-31", true},
		{TemporalDate, "-719163", "", false},
		{TemporalDate, "2932897", "", false},
		{TemporalDate, "20123.5", "", false},
		{TemporalDate, "", "", false},
		{TemporalDate, "abc", "", false},
		{TemporalDate, "+5", "", false},
		{TemporalDate, "99999999999999999999", "", false},

		{TemporalTimestamp, "1577836800.000000000", "2020-01-01 00:00:00 UTC", true},
		{TemporalTimestamp, "1577836800.250000000", "2020-01-01 00:00:00.250000 UTC", true},
		{TemporalTimestamp, "-1.500000000", "1969-12-31 23:59:58.500000 UTC", true},
		{TemporalTimestamp, "1733788800000000", "2024-12-10 00:00:00 UTC", true},
		{TemporalTimestamp, "0", "1970-01-01 00:00:00 UTC", true},
		{TemporalTimestamp, "-62135596800000000", "0001-01-01 00:00:00 UTC", true},
		{TemporalTimestamp, "253402300799999999", "9999-12-31 23:59:59.999999 UTC", true},
		{TemporalTimestamp, "-62135596800000001", "", false},
		{TemporalTimestamp, "253402300800000000", "", false},
		{TemporalTimestamp, "253402300799.999999000", "9999-12-31 23:59:59.999999 UTC", true},
		{TemporalTimestamp, "253402300800.000000000", "", false},
		{TemporalTimestamp, "-62135596801.000000000", "", false},
		{TemporalTimestamp, "-62135596800.500000000", "", false},
		{TemporalTimestamp, "1.0000000001", "", false},
		{TemporalTimestamp, "1.", "", false},
		{TemporalTimestamp, ".5", "", false},

		{TemporalDatetime, strconv.Itoa(dt), "2024-12-10T08:30:00", true},
		{TemporalDatetime, "74904229642240", "0001-01-01T00:00:00", true},
		{TemporalDatetime, "703674213004689983", "9999-12-31T23:59:59.999999", true},
		{TemporalDatetime, "142439257477218304", "", false}, // Feb 30
		{TemporalDatetime, "0", "", false},                  // year 0
		{TemporalDatetime, "-5", "", false},
		{TemporalDatetime, strconv.Itoa(1<<60 | dt), "", false},
		{TemporalDatetime, "1.5", "", false},

		{TemporalTime, "36373504288", "08:30:00.5", true},
		{TemporalTime, "0", "00:00:00", true},
		{TemporalTime, "102806536767", "23:59:59.999999", true},
		{TemporalTime, "103079215104", "", false}, // hour 24
		{TemporalTime, "55566139392", "", false},  // minute 60
		{TemporalTime, strconv.Itoa(1 << 37), "", false},

		{NotTemporal, "20123", "", false},
	} {
		got, ok := DecodePlanLiteral(tc.typ, tc.lit)
		if got != tc.want || ok != tc.ok {
			t.Errorf("DecodePlanLiteral(%s, %q) = %q, %v; want %q, %v", tc.typ, tc.lit, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTemporalOf(t *testing.T) {
	for in, want := range map[string]Temporal{
		"DATE": TemporalDate, "date": TemporalDate, "TIMESTAMP": TemporalTimestamp,
		"DATETIME": TemporalDatetime, "TIME": TemporalTime,
		"INT64": NotTemporal, "ARRAY<DATE>": NotTemporal, "": NotTemporal,
	} {
		if got := TemporalOf(in); got != want {
			t.Errorf("TemporalOf(%q) = %v; want %v", in, got, want)
		}
	}
}

func TestLiteralTip(t *testing.T) {
	for _, tc := range []struct {
		typ       Temporal
		lit, want string
	}{
		{TemporalDate, "20123", "DATE 2025-02-04"},
		{TemporalTimestamp, "1733788800000000", "TIMESTAMP 2024-12-10 00:00:00 UTC"},
		{TemporalDatetime, "142480525536264192", "DATETIME 2024-12-10T08:30:00"},
		{TemporalTime, "36373504288", "TIME 08:30:00.5"},
	} {
		if got, ok := LiteralTip(tc.typ, tc.lit); !ok || got != tc.want {
			t.Errorf("LiteralTip(%s, %q) = %q, %v; want %q", tc.typ, tc.lit, got, ok, tc.want)
		}
	}

	if got, ok := LiteralTip(TemporalDate, "x"); ok {
		t.Errorf("LiteralTip(DATE, x) = %q, true; want false", got)
	}
}
