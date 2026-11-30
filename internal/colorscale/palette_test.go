package colorscale

import (
	"math"
	"testing"
)

// srgbLinear is an sRGB component in linear light.
func srgbLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}

	return math.Pow((v+0.055)/1.055, 2.4)
}

// lab is c in CIELAB (D65).
func lab(c RGB) [3]float64 {
	return labLinear([3]float64{srgbLinear(c.R), srgbLinear(c.G), srgbLinear(c.B)})
}

// labLinear is a linear-light RGB colour in CIELAB (D65).
func labLinear(v [3]float64) [3]float64 {
	r, g, b := v[0], v[1], v[2]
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

var themes = map[Theme]RGB{Light: hexRGB(0xFFFFFF), Dark: hexRGB(0x1E1E1E)} // plot backgrounds

// TestCategorical keeps every series colour of every palette at 3:1
// against the plot background.
func TestCategorical(t *testing.T) {
	t.Parallel()

	// Control: the check rejects Tableau's yellow on white.
	if c := contrast(hexRGB(0xEDC948), themes[Light]); c >= 3 {
		t.Fatalf("control: Tableau yellow on white = %.2f, want < 3", c)
	}

	for _, p := range Palettes() {
		for th, back := range themes {
			for i, c := range Categorical(p, th) {
				if r := contrast(c, back); r < 3 {
					t.Errorf("%s theme %d colour %d %v: contrast %.2f < 3", p.Name(), th, i, c, r)
				}
			}
		}
	}

	if Categorical(Tableau10, Theme(7)) != Categorical(Tableau10, Light) {
		t.Error("an unknown theme does not read as Light")
	}

	if Categorical(Palette(9), Dark) != Categorical(Tableau10, Dark) {
		t.Error("an unknown palette does not read as Tableau10")
	}

	// The sources' colours, where they already reach 3:1, are unchanged.
	if got := Categorical(Tableau10, Dark)[7]; got != hexRGB(0xFF9DA7) {
		t.Errorf("Tableau pink on Dark = %v, want #FF9DA7", got)
	}
}

func TestPaletteNames(t *testing.T) {
	t.Parallel()

	titles := map[Palette]string{
		Tableau10: "Tableau 10",
		OkabeIto:  "Okabe–Ito (colour-blind safe)",
		TolMuted:  "Tol Muted (colour-blind safe)",
	}
	// Stored names: never change them.
	names := map[Palette]string{Tableau10: "tableau10", OkabeIto: "okabe-ito", TolMuted: "tol-muted"}

	if len(Palettes()) != len(titles) || Palettes()[0] != Tableau10 {
		t.Fatalf("Palettes() = %v", Palettes())
	}

	for _, p := range Palettes() {
		if p.Title() != titles[p] || p.Name() != names[p] {
			t.Errorf("palette %d: %q, %q", p, p.Title(), p.Name())
		}

		if got, ok := ParsePalette(p.Name()); !ok || got != p {
			t.Errorf("ParsePalette(%q) = %v, %v", p.Name(), got, ok)
		}
	}

	for _, s := range []string{"", "Tableau10", "viridis"} {
		if got, ok := ParsePalette(s); ok || got != Tableau10 {
			t.Errorf("ParsePalette(%q) = %v, %v; want Tableau10, false", s, got, ok)
		}
	}

	if Palette(9).Name() != "tableau10" {
		t.Errorf("unknown palette name %q", Palette(9).Name())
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

// Machado, Oliveira and Fernandes (2009) dichromacy matrices, severity
// 1, applied to linear-light RGB.
var (
	deuteranopia = [3][3]float64{
		{0.367322, 0.860646, -0.227968},
		{0.280085, 0.672501, 0.047413},
		{-0.011820, 0.042940, 0.968881},
	}
	protanopia = [3][3]float64{
		{0.152286, 1.052583, -0.204868},
		{0.114503, 0.786281, 0.099216},
		{-0.003882, -0.048116, 1.051998},
	}
)

// simulate is c in CIELAB as a viewer with the dichromacy m sees it.
func simulate(c RGB, m [3][3]float64) [3]float64 {
	v := [3]float64{srgbLinear(c.R), srgbLinear(c.G), srgbLinear(c.B)}

	var w [3]float64
	for i := range w {
		w[i] = min(max(m[i][0]*v[0]+m[i][1]*v[1]+m[i][2]*v[2], 0), 1)
	}

	return labLinear(w)
}

// minDistance is the smallest ΔE00 between colours of cs as seen
// through see, with the pair.
func minDistance(cs []RGB, see func(RGB) [3]float64) (d float64, i, j int) {
	d = math.Inf(1)

	for a := range cs {
		for b := range a {
			if e := ciede2000(see(cs[a]), see(cs[b])); e < d {
				d, i, j = e, b, a
			}
		}
	}

	return d, i, j
}

// canonicalFloor is the smallest ΔE00 allowed between a palette's source
// colours. Tableau 10 is the default by the user's choice although its
// light red and pink sit at 11.4 once pink is darkened to 3:1 (18.1 on
// Dark); the colour-blind safe palettes keep minDeltaE.
var canonicalFloor = map[Palette]float64{Tableau10: 11, OkabeIto: minDeltaE, TolMuted: minDeltaE}

// TestCategoricalDistinct keeps a palette's source colours at least
// canonicalFloor apart (CIEDE2000), and each extra at least minDeltaE
// from every other colour of its palette.
func TestCategoricalDistinct(t *testing.T) {
	t.Parallel()

	// Control: the floor rejects the former light pink #FF5365 next to
	// Tableau red.
	if d := ciede2000(lab(hexRGB(0xE15759)), lab(hexRGB(0xFF5365))); d >= canonicalFloor[Tableau10] {
		t.Fatalf("control: red/pink ΔE00 %.1f ≥ %v", d, canonicalFloor[Tableau10])
	}

	for _, p := range Palettes() {
		n := canonicalCount[p]
		for _, th := range []Theme{Light, Dark} {
			cs := Categorical(p, th)

			if d, i, j := minDistance(cs[:n], lab); d < canonicalFloor[p] {
				t.Errorf("%s theme %d colours %d and %d: ΔE00 %.1f < %v", p.Name(), th, i, j, d, canonicalFloor[p])
			}

			for x := n; x < len(cs); x++ {
				for y := range cs {
					if d := ciede2000(lab(cs[x]), lab(cs[y])); y != x && d < minDeltaE {
						t.Errorf("%s theme %d extra %d and colour %d: ΔE00 %.1f < %d", p.Name(), th, x, y, d, minDeltaE)
					}
				}
			}
		}
	}
}

// cvdFloor is the smallest ΔE00 allowed between the source colours of a
// colour-blind safe palette under simulated deuteranopia and protanopia,
// per theme, measured and rounded down. Light is lower: darkening
// yellow, orange and sky blue to 3:1 on white brings their lightness
// together, which is what dichromats rely on.
var cvdFloor = map[Palette][2]float64{
	OkabeIto: {Light: 5, Dark: 11},
	TolMuted: {Light: 4, Dark: 11},
}

func TestCategoricalColourBlind(t *testing.T) {
	t.Parallel()

	sims := map[string][3][3]float64{"deuteranopia": deuteranopia, "protanopia": protanopia}

	// Control: Tableau 10 red and green look alike to a deuteranope.
	tab := Categorical(Tableau10, Dark)
	if d := ciede2000(simulate(tab[2], deuteranopia), simulate(tab[4], deuteranopia)); d >= 5 {
		t.Fatalf("control: Tableau red/green under deuteranopia ΔE00 %.1f, want < 5", d)
	}

	for p, floors := range cvdFloor {
		for _, th := range []Theme{Light, Dark} {
			cs := Categorical(p, th)
			for name, m := range sims {
				see := func(c RGB) [3]float64 { return simulate(c, m) }
				if d, i, j := minDistance(cs[:canonicalCount[p]], see); d < floors[th] {
					t.Errorf("%s theme %d %s: colours %d and %d ΔE00 %.1f < %v", p.Name(), th, name, i, j, d, floors[th])
				}
			}
		}
	}
}
