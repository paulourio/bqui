package chart

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/results"
)

func TestColumnAxis(t *testing.T) {
	t.Parallel()

	want := map[string]AxisKind{
		results.TypeInt64: NumberAxis, results.TypeFloat64: NumberAxis,
		results.TypeNumeric: NumberAxis, results.TypeBigNumeric: NumberAxis,
		results.TypeTimestamp: TimeAxisZoned,
		results.TypeDate:      TimeAxisCivil, results.TypeDatetime: TimeAxisCivil, results.TypeTime: TimeAxisCivil,
	}

	for typ, k := range want {
		if got, err := ColumnAxis(typ); err != nil || got != k {
			t.Errorf("%s: %v, %v; want %v", typ, got, err, k)
		}
	}

	for _, typ := range []string{
		results.TypeString, results.TypeBool, results.TypeBytes, results.TypeGeography,
		results.TypeJSON, results.TypeStruct, results.TypeRange, results.TypeInterval,
	} {
		if _, err := ColumnAxis(typ); !errors.Is(err, ErrNotPlottable) || !strings.Contains(err.Error(), typ) {
			t.Errorf("%s: %v, want ErrNotPlottable naming it", typ, err)
		}
	}
}

func TestColumnValue(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 11, 29, 15, 4, 5, 123456000, time.UTC)
	cases := []struct {
		typ  string
		v    any
		want float64
	}{
		{results.TypeInt64, int64(42), 42},
		{results.TypeInt64, int64(1<<53 + 1), 1 << 53},
		{results.TypeFloat64, 2.5, 2.5},
		{results.TypeNumeric, "-12.5", -12.5},
		{results.TypeBigNumeric, "1e-38", 1e-38},
		{results.TypeTimestamp, ts, float64(ts.UnixMicro())},
		{results.TypeDate, "2026-11-29", float64(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC).UnixMicro())},
		{results.TypeDatetime, "2026-11-29T15:04:05.123456", float64(ts.UnixMicro())},
		{results.TypeDatetime, "2026-11-29 15:04:05.123456", float64(ts.UnixMicro())},
		{results.TypeDatetime, "2026-11-29T15:04:05", float64(ts.Truncate(time.Second).UnixMicro())},
		{results.TypeTime, "15:04:05.5", (15*3600 + 4*60 + 5.5) * 1e6},
		{results.TypeTime, "00:00:00", 0},
	}

	for _, c := range cases {
		if got := ColumnValue(c.typ, c.v); got != c.want {
			t.Errorf("%s %v: %v, want %v", c.typ, c.v, got, c.want)
		}
	}

	gaps := []struct {
		typ string
		v   any
	}{
		{results.TypeInt64, nil},
		{results.TypeInt64, "12"},
		{results.TypeNumeric, int64(12)},
		{results.TypeNumeric, "1" + strings.Repeat("0", 100)},
		{results.TypeNumeric, "abc"},
		{results.TypeNumeric, "1e400"},
		{results.TypeDate, "2026-13-01"},
		{results.TypeDatetime, "2026-11-29T15:04:05.123456" + strings.Repeat("0", 7)},
		{results.TypeString, "12"},
		{results.TypeTimestamp, "2026-11-29"},
		{results.TypeFloat64, []any{}},
	}

	for _, g := range gaps {
		if got := ColumnValue(g.typ, g.v); !math.IsNaN(got) {
			t.Errorf("%s %v: %v, want NaN", g.typ, g.v, got)
		}
	}
}
