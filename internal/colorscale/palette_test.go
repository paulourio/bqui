package colorscale

import (
	"math"
	"testing"
)

// lab is c in CIELAB (D65).
func lab(c RGB) [3]float64 {
	lin := func(v float64) float64 {
		if v <= 0.04045 {
			return v / 12.92
		}

		return math.Pow((v+0.055)/1.055, 2.4)
	}

	r, g, b := lin(c.R), lin(c.G), lin(c.B)
	x := (0.4124*r + 0.3576*g + 0.1805*b) / 0.95047
	y := 0.2126*r + 0.7152*g + 0.0722*b
	z := (0.0193*r + 0.1192*g + 0.9505*b) / 1.08883

	f := func(t float64) float64 {
		if t > 216.0/24389 {
			return math.Cbrt(t)
		}

		return t*24389/27/116 + 16.0/116
	}

	return [3]float64{116*f(y) - 16, 500 * (f(x) - f(y)), 200 * (f(y) - f(z))}
}

// deltaE is the CIE76 colour difference; about 2.3 is just noticeable.
func deltaE(a, b RGB) float64 {
	la, lb := lab(a), lab(b)

	return math.Sqrt((la[0]-lb[0])*(la[0]-lb[0]) + (la[1]-lb[1])*(la[1]-lb[1]) + (la[2]-lb[2])*(la[2]-lb[2]))
}

const minDeltaE = 10 // series colours must differ at a glance

func TestCategorical(t *testing.T) {
	t.Parallel()

	bg := map[Theme]RGB{Light: hexRGB(0xFFFFFF), Dark: hexRGB(0x1E1E1E)}

	// Controls: the checks reject Tableau's yellow on white, and two
	// near-identical blues.
	if c := contrast(hexRGB(0xEDC948), bg[Light]); c >= 3 {
		t.Fatalf("control: Tableau yellow on white = %.2f, want < 3", c)
	}

	if d := deltaE(hexRGB(0x4E79A7), hexRGB(0x5179A0)); d >= minDeltaE {
		t.Fatalf("control: near blues ΔE = %.1f, want < %d", d, minDeltaE)
	}

	for th, back := range bg {
		p := Categorical(th)
		for i, c := range p {
			if r := contrast(c, back); r < 3 {
				t.Errorf("theme %d colour %d %v: contrast %.2f < 3", th, i, c, r)
			}

			for j := range i {
				if d := deltaE(c, p[j]); d < minDeltaE {
					t.Errorf("theme %d colours %d and %d: ΔE %.1f < %d", th, j, i, d, minDeltaE)
				}
			}
		}
	}

	if Categorical(Theme(7)) != Categorical(Light) {
		t.Error("an unknown theme does not read as Light")
	}
}
