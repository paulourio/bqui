package numfmt

import (
	"math"
	"strings"
	"testing"
)

func TestFormatBytes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		{Bytes(IEC), Int(0), "0 B"},
		{Bytes(IEC), Int(512), "512 B"},
		{Bytes(IEC), Int(1023), "1,023 B"},
		{Bytes(IEC), Int(1024), "1.00 KiB"},
		{Bytes(IEC), Int(1536), "1.50 KiB"},
		{Bytes(IEC), Int(-1536), "-1.50 KiB"},
		{Bytes(IEC), Float(1023.999 * 1024), "1.00 MiB"},
		{Bytes(IEC), Int(1048063), "1,023.50 KiB"},
		{Bytes(IEC), Int(1048576), "1.00 MiB"},
		{Bytes(IEC), Int(math.MaxInt64), "8.00 EiB"},
		{Bytes(IEC), mustDecimal(t, "1e30"), "827,180.61 YiB"},
		{Bytes(IEC), mustDecimal(t, "1e400"), "8.27e+375 YiB"},
		{Bytes(IEC).WithDecimals(1), Int(512), "512.0 B"},
		{Bytes(IEC).WithDecimals(0), Int(1536), "2 KiB"},
		{Bytes(SIBytes), Int(1500), "1.50 kB"},
		{Bytes(SIBytes), Int(999), "999 B"},
		{Bytes(SIBytes), Int(999999), "1.00 MB"},
		{Bytes(SIBytes), Float(2.5e15), "2.50 PB"},
		{Bytes(IEC), Float(math.NaN()), "NaN"},
		{Bytes(IEC).WithTrimmedZeros(true), Int(1572864), "1.5 MiB"},
		{Bytes(IEC).WithTrimmedZeros(true), Int(1048576), "1 MiB"},
		{Bytes(IEC).WithTrimmedZeros(true), Int(1048063), "1,023.5 KiB"},
		{Bytes(IEC).WithTrimmedZeros(true), Int(1234567), "1.18 MiB"},
		{Bytes(IEC).WithTrimmedZeros(true), Float(1023.999 * 1024), "1 MiB"},
		{Bytes(IEC).WithTrimmedZeros(true), Int(512), "512 B"},
		{Bytes(IEC).WithTrimmedZeros(true).WithDecimals(2), Int(1572864), "1.50 MiB"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestFormatSI(t *testing.T) {
	t.Parallel()

	cases := []struct {
		spec Spec
		in   Value
		want string
	}{
		{SI(), Int(0), "0"},
		{SI(), Int(1), "1"},
		{SI(), Int(999), "999"},
		{SI(), Int(1500), "1.5k"},
		{SI(), Int(123456), "123k"},
		{SI(), Int(-123456), "-123k"},
		{SI(), Float(999.95), "1k"},
		{SI(), Int(999950), "1M"},
		{SI(), Float(0.00025), "250µ"},
		{SI(), Float(0.001), "1m"},
		{SI(), Float(1.5e-9), "1.5n"},
		{SI(), Float(1e30), "1Q"},
		{SI(), Float(999e30), "999Q"},
		{SI(), Float(1e33), "1e+33"},
		{SI(), Float(1.2345e-31), "1.23e-31"},
		{SI(), Float(1e-30), "1q"},
		{SI().WithDecimals(2), Int(1500), "1.50k"},
		{SI().WithDecimals(1), Float(1e33), "1.0e+33"},
		{SI().WithDecimals(2), Int(0), "0.00"},
	}

	for _, c := range cases {
		if got := mustFormat(t, c.spec, c.in); got != c.want {
			t.Errorf("%+v %+v: got %q, want %q", c.spec, c.in, got, c.want)
		}
	}
}

func TestForTicks(t *testing.T) {
	t.Parallel()

	labels := func(s Spec, vs ...float64) string {
		out := make([]string, len(vs))
		for i, v := range vs {
			out[i] = mustFormat(t, s, Float(v))
		}

		return strings.Join(out, ", ")
	}

	mib := float64(1 << 20)
	cases := []struct {
		spec Spec
		step float64
		vs   []float64
		want string
	}{
		{Bytes(IEC), 200 * mib, []float64{0, 200 * mib, 400 * mib}, "0 MiB, 200 MiB, 400 MiB"},
		{Bytes(IEC), 0.5 * mib, []float64{0, 0.5 * mib, mib}, "0.0 MiB, 0.5 MiB, 1.0 MiB"},
		{SI(), 500, []float64{0, 500, 1000, 1500}, "0.0k, 0.5k, 1.0k, 1.5k"},
		{SI(), 0.0002, []float64{0.0002, 0.0004}, "200µ, 400µ"},
		{Number(), 0.25, []float64{0, 0.25, 0.5}, "0.00, 0.25, 0.50"},
		{Number(), 200000, []float64{0, 200000}, "0, 200,000"},
		{Percent(), 0.05, []float64{0, 0.05, 0.1}, "0%, 5%, 10%"},
		{Currency("$"), 0.5, []float64{0, 0.5}, "$0.00, $0.50"},
		{Currency("$"), 5, []float64{0, 5}, "$0, $5"},
		{Number(), 1e-10, []float64{0, 1e-10, 2e-10}, "0, 1e-10, 2e-10"},
		{Number(), 1e40, []float64{1e41, 1.1e41}, "1e+41, 1.1e+41"},
		{Number(), 1e307, []float64{1.6e308, 1.7e308}, "1.6e+308, 1.7e+308"},
		{Percent(), 1e-10, []float64{1e-10, 2e-10}, "1e-08%, 2e-08%"},
		{SI(), 1e33, []float64{1e34, 1.1e34}, "1e+34, 1.1e+34"},
		{Bytes(IEC), 0x1p80, []float64{0, 0x1p80, 0x1p81}, "0 YiB, 1 YiB, 2 YiB"},
	}

	for _, c := range cases {
		top := c.vs[len(c.vs)-1]
		if got := labels(c.spec.ForTicks(c.step, top), c.vs...); got != c.want {
			t.Errorf("%+v step %v: got %q, want %q", c.spec, c.step, got, c.want)
		}
	}

	if d, _ := Number().ForTicks(math.NaN(), math.Inf(1)).Decimals(); d != 0 {
		t.Errorf("non-finite step: %d decimals, want 0", d)
	}
}

func TestForTicksExtremeCompactDuration(t *testing.T) {
	t.Parallel()

	// maxAbs * ns overflows float64 past ~2.08e294 for Days; ForTicks must
	// pin to ladderDays instead of falling back to ladderNanos.
	for _, maxAbs := range []float64{1e20, 1e295, 1e307, math.MaxFloat64} {
		s := Duration(Days, Compact).ForTicks(maxAbs/10, maxAbs)
		if !s.pinned || s.pin != ladderDays {
			t.Errorf("maxAbs=%g: pinned=%v pin=%d, want pinned=true pin=%d (ladderDays)", maxAbs, s.pinned, s.pin, ladderDays)
		}
	}

	// Control: small duration still pins to sub-day unit.
	small := Duration(Seconds, Compact).ForTicks(0.5, 2)
	if !small.pinned || small.pin == ladderDays {
		t.Errorf("2s duration: pinned=%v pin=%d, want sub-day unit", small.pinned, small.pin)
	}
}
