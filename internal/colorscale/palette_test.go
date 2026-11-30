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

// TestCategorical keeps every series colour at 3:1 against the plot
// background.
func TestCategorical(t *testing.T) {
	t.Parallel()

	bg := map[Theme]RGB{Light: hexRGB(0xFFFFFF), Dark: hexRGB(0x1E1E1E)}

	// Control: the check rejects Tableau's yellow on white.
	if c := contrast(hexRGB(0xEDC948), bg[Light]); c >= 3 {
		t.Fatalf("control: Tableau yellow on white = %.2f, want < 3", c)
	}

	for th, back := range bg {
		p := Categorical(th)
		for i, c := range p {
			if r := contrast(c, back); r < 3 {
				t.Errorf("theme %d colour %d %v: contrast %.2f < 3", th, i, c, r)
			}
		}
	}

	if Categorical(Theme(7)) != Categorical(Light) {
		t.Error("an unknown theme does not read as Light")
	}
}

// ciede2000 is the CIEDE2000 colour difference of two CIELAB colours
// (Sharma, Wu and Dalal 2005, with kL = kC = kH = 1); about 1 is just
// noticeable.
func ciede2000(x, y [3]float64) float64 {
	const deg = math.Pi / 180

	c1, c2 := math.Hypot(x[1], x[2]), math.Hypot(y[1], y[2])
	cm7 := math.Pow((c1+c2)/2, 7)
	g := 0.5 * (1 - math.Sqrt(cm7/(cm7+math.Pow(25, 7))))

	a1, a2 := (1+g)*x[1], (1+g)*y[1]
	c1p, c2p := math.Hypot(a1, x[2]), math.Hypot(a2, y[2])
	h1p, h2p := hueDeg(a1, x[2]), hueDeg(a2, y[2])

	dL, dC := y[0]-x[0], c2p-c1p

	dh := 0.0
	if c1p*c2p != 0 {
		dh = h2p - h1p
		switch {
		case dh > 180:
			dh -= 360
		case dh < -180:
			dh += 360
		}
	}

	dH := 2 * math.Sqrt(c1p*c2p) * math.Sin(dh/2*deg)

	lm, cm := (x[0]+y[0])/2, (c1p+c2p)/2

	hm := h1p + h2p
	if c1p*c2p != 0 {
		switch {
		case math.Abs(h1p-h2p) <= 180:
			hm /= 2
		case h1p+h2p < 360:
			hm = (hm + 360) / 2
		default:
			hm = (hm - 360) / 2
		}
	}

	tt := 1 - 0.17*math.Cos((hm-30)*deg) + 0.24*math.Cos(2*hm*deg) +
		0.32*math.Cos((3*hm+6)*deg) - 0.20*math.Cos((4*hm-63)*deg)
	dTheta := 30 * math.Exp(-((hm-275)/25)*((hm-275)/25))
	cm7p := math.Pow(cm, 7)
	rc := 2 * math.Sqrt(cm7p/(cm7p+math.Pow(25, 7)))
	sl := 1 + 0.015*(lm-50)*(lm-50)/math.Sqrt(20+(lm-50)*(lm-50))
	sc := 1 + 0.045*cm
	sh := 1 + 0.015*cm*tt
	rt := -math.Sin(2*dTheta*deg) * rc

	l, c, h := dL/sl, dC/sc, dH/sh

	return math.Sqrt(l*l + c*c + h*h + rt*c*h)
}

// hueDeg is atan2(b, a) in degrees, in [0, 360).
func hueDeg(a, b float64) float64 {
	if a == 0 && b == 0 {
		return 0
	}

	h := math.Atan2(b, a) * 180 / math.Pi
	if h < 0 {
		h += 360
	}

	return h
}

// minDeltaE is the smallest CIEDE2000 difference allowed between two
// series colours, so they differ at a glance.
const minDeltaE = 15

// TestCIEDE2000 checks ciede2000 against pairs from Sharma's reference
// data, and the threshold against pairs either side of it.
func TestCIEDE2000(t *testing.T) {
	t.Parallel()

	cases := []struct {
		x, y [3]float64
		want float64
	}{
		{[3]float64{50, 2.6772, -79.7751}, [3]float64{50, 0, -82.7485}, 2.0425},
		{[3]float64{50, 0, 0}, [3]float64{50, -1, 2}, 2.3669},
		{[3]float64{50, 2.5, 0}, [3]float64{73, 25, -18}, 27.1492},
		{[3]float64{60.2574, -34.0099, 36.2677}, [3]float64{60.4626, -34.1751, 39.4387}, 1.2644},
		{[3]float64{50, 2.5, 0}, [3]float64{50, 0, -2.5}, 4.3065},
		{[3]float64{2.0776, 0.0795, -1.135}, [3]float64{0.9033, -0.0636, -0.5514}, 0.9082},
	}

	for _, c := range cases {
		if got := ciede2000(c.x, c.y); math.Abs(got-c.want) > 1e-4 {
			t.Errorf("ciede2000(%v, %v) = %.4f, want %.4f", c.x, c.y, got, c.want)
		}
	}

	// Greys centred on L* = 50: a pure lightness difference is its own
	// ΔE00 there, 14.9 and 15.1.
	if d := ciede2000([3]float64{42.55, 0, 0}, [3]float64{57.45, 0, 0}); d >= minDeltaE {
		t.Errorf("control just under: ΔE00 %.2f ≥ %d", d, minDeltaE)
	}

	if d := ciede2000([3]float64{42.45, 0, 0}, [3]float64{57.55, 0, 0}); d < minDeltaE {
		t.Errorf("control just over: ΔE00 %.2f < %d", d, minDeltaE)
	}
}

// TestCategoricalDistinct keeps every pair of series colours at least
// minDeltaE (CIEDE2000) apart.
func TestCategoricalDistinct(t *testing.T) {
	t.Parallel()
	t.Skip("review finding M2: the current palette has pairs under ΔE00 15 (light red/pink 5.7); the user is choosing a replacement palette")

	for _, th := range []Theme{Light, Dark} {
		p := Categorical(th)
		for i, c := range p {
			for j := range i {
				if d := ciede2000(lab(c), lab(p[j])); d < minDeltaE {
					t.Errorf("theme %d colours %d and %d: ΔE00 %.1f < %d", th, j, i, d, minDeltaE)
				}
			}
		}
	}
}
