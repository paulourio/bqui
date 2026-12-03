package colorscale

import (
	"math"
	"testing"
)

// greyAt is the grey of relative luminance l.
func greyAt(l float64) RGB {
	v := 12.92 * l
	if l > 0.0031308 {
		v = 1.055*math.Pow(l, 1/2.4) - 0.055
	}

	return RGB{v, v, v}
}

// TestReadable checks that Readable reaches the minimum on every
// background, keeps a colour that already reaches it, and moves no
// further than it must.
func TestReadable(t *testing.T) {
	t.Parallel()

	fills := []RGB{
		greyAt(0), greyAt(0.05), greyAt(0.18), greyAt(0.5), greyAt(1),
		hexRGB(0xF27326), hexRGB(0x5A3020), hexRGB(0x2B2B2B),
	}
	fgs := []RGB{hexRGB(0x777777), hexRGB(0xF27326), hexRGB(0xB5200D), hexRGB(0x2F6FDB), black, white}

	for _, bg := range fills {
		for _, fg := range fgs {
			for _, alpha := range []float64{1, 0.85, 0.5} {
				for _, want := range []float64{3, 4.5, 7} {
					checkReadable(t, fg, alpha, bg, want)
				}
			}
		}
	}
}

func checkReadable(t *testing.T, fg RGB, alpha float64, bg RGB, want float64) {
	t.Helper()

	floor := min(want, MaxTextContrast)
	out, end, tm := readable(fg, alpha, bg, want)

	if got := Contrast(out, 1, bg); got < floor-1e-9 {
		t.Errorf("Readable(%v, %v, %v, %v) = %v: contrast %.4f", fg, alpha, bg, want, out, got)
	}

	if Readable(fg, alpha, bg, want) != out {
		t.Errorf("Readable and readable differ for %v on %v", fg, bg)
	}

	c := Over(fg, alpha, bg)
	if Contrast(c, 1, bg) >= floor {
		if out != c || tm != 0 {
			t.Errorf("Readable(%v, %v, %v, %v) = %v, want the composite %v", fg, alpha, bg, want, out, c)
		}

		return
	}

	if tm <= 0 || tm > 1 {
		t.Fatalf("Readable(%v on %v): mix fraction %v out of (0, 1]", fg, bg, tm)
	}

	// Moving the least: a smaller mix toward either end misses.
	lower := max(tm-0.01, 0)
	for _, e := range []RGB{black, white} {
		if Contrast(Mix(c, e, lower), 1, bg) >= floor && e == end {
			t.Errorf("Readable(%v on %v): mix %v toward %v also reaches %v", fg, bg, lower, e, floor)
		}
	}

	other := white
	if end == white {
		other = black
	}

	for s := 0.0; s <= lower; s += 0.01 {
		if Contrast(Mix(c, other, s), 1, bg) >= floor {
			t.Errorf("Readable(%v on %v): the other end %v reaches %v at %v < %v", fg, bg, other, floor, s, tm)

			break
		}
	}
}

// TestMixOver checks endpoints, clamping and NaN.
func TestMixOver(t *testing.T) {
	t.Parallel()

	a, b := hexRGB(0x102030), hexRGB(0xF0E0D0)

	cases := []struct {
		name string
		got  RGB
		want RGB
	}{
		{"mix 0", Mix(a, b, 0), a},
		{"mix 1", Mix(a, b, 1), b},
		{"mix half", Mix(black, white, 0.5), RGB{0.5, 0.5, 0.5}},
		{"mix below", Mix(a, b, -2), a},
		{"mix above", Mix(a, b, 3), b},
		{"mix NaN", Mix(a, b, math.NaN()), a},
		{"over opaque", Over(a, 1, b), a},
		{"over clear", Over(a, 0, b), b},
		{"over clamped", Over(a, 2, b), a},
		{"over negative", Over(a, -1, b), b},
		{"over NaN", Over(a, math.NaN(), b), a},
		{"over half", Over(white, 0.5, black), RGB{0.5, 0.5, 0.5}},
	}

	for _, c := range cases {
		if !near(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}
