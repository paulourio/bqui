package colorscale

import (
	"math"
	"testing"
)

// lab is c in CIELAB (D65).
func lab(c RGB) [3]float64 {
	return labLinear([3]float64{linear(c.R), linear(c.G), linear(c.B)})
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

// fillsOf is the fills of a palette's series.
func fillsOf(p Palette, t Theme) []RGB {
	var out []RGB
	for _, c := range Series(p, t) {
		out = append(out, c.Fill)
	}

	return out
}

// published are the sources' colours, which the fills keep on both
// themes (Okabe–Ito black is #E0E0E0 on Dark).
var published = map[Palette][]uint32{
	Tableau10: {0x4E79A7, 0xF28E2B, 0xE15759, 0x76B7B2, 0x59A14F, 0xEDC948, 0xB07AA1, 0xFF9DA7, 0x9C755F, 0xBAB0AC},
	OkabeIto:  {0x000000, 0xE69F00, 0x56B4E9, 0x009E73, 0xF0E442, 0x0072B2, 0xD55E00, 0xCC79A7},
	TolMuted:  {0x332288, 0x88CCEE, 0x44AA99, 0x117733, 0x999933, 0xDDCC77, 0xCC6677, 0x882255, 0xAA4499},
}

// hue is the CIELCh hue angle of c in degrees.
func hue(c RGB) float64 {
	l := lab(c)

	return hueDeg(l[1], l[2])
}

// TestSeries: fills are the published colours; a fill below 3:1 against
// the plot background, and only such a fill, has an edge; the edge
// reaches 3:1 and is a darker (Light) or lighter (Dark) shade of the
// same hue.
func TestSeries(t *testing.T) {
	t.Parallel()

	// Control: the check rejects Tableau's yellow on white.
	if c := Contrast(hexRGB(0xEDC948), 1, themes[Light]); c >= MinGraphicContrast {
		t.Fatalf("control: Tableau yellow on white = %.2f, want < 3", c)
	}

	for _, p := range Palettes() {
		for th, back := range themes {
			for i, c := range Series(p, th) {
				checkSeriesColor(t, p, th, i, c, back)
			}
		}
	}

	if Series(Tableau10, Theme(7)) != Series(Tableau10, Light) {
		t.Error("an unknown theme does not read as Light")
	}

	if Series(Palette(9), Dark) != Series(Tableau10, Dark) {
		t.Error("an unknown palette does not read as Tableau10")
	}

	// Edges where the published colours need them, and nowhere else.
	wantEdges := map[Palette][2]int{Tableau10: {Light: 5, Dark: 0}, OkabeIto: {Light: 3, Dark: 0}, TolMuted: {Light: 3, Dark: 3}}
	for p, want := range wantEdges {
		for _, th := range []Theme{Light, Dark} {
			n := 0
			for _, c := range Series(p, th) {
				if c.HasEdge {
					n++
				}
			}

			if n != want[th] {
				t.Errorf("%s theme %d: %d edges, want %d", p.Name(), th, n, want[th])
			}
		}
	}
}

func checkSeriesColor(t *testing.T, p Palette, th Theme, i int, c SeriesColor, back RGB) {
	t.Helper()

	if i < len(published[p]) {
		want := published[p][i]
		if th == Dark && want == 0x000000 {
			want = 0xE0E0E0
		}

		if c.Fill != hexRGB(want) {
			t.Errorf("%s theme %d colour %d fill %v, want #%06X", p.Name(), th, i, c.Fill, want)
		}
	}

	fill := Contrast(c.Fill, 1, back)
	if !c.HasEdge {
		if fill < MinGraphicContrast {
			t.Errorf("%s theme %d colour %d: fill %.2f < 3 without an edge", p.Name(), th, i, fill)
		}

		return
	}

	if fill >= MinGraphicContrast {
		t.Errorf("%s theme %d colour %d: fill %.2f needs no edge", p.Name(), th, i, fill)
	}

	if e := Contrast(c.Edge, 1, back); e < MinGraphicContrast {
		t.Errorf("%s theme %d colour %d: edge %v contrast %.2f < 3", p.Name(), th, i, c.Edge, e)
	}

	lf, le := lab(c.Fill)[0], lab(c.Edge)[0]
	if (th == Light) != (le < lf) {
		t.Errorf("%s theme %d colour %d: edge L* %.1f vs fill %.1f, wrong direction", p.Name(), th, i, le, lf)
	}

	if d := math.Abs(math.Remainder(hue(c.Edge)-hue(c.Fill), 360)); d > 10 {
		t.Errorf("%s theme %d colour %d: edge hue off by %.1f°", p.Name(), th, i, d)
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
	v := [3]float64{linear(c.R), linear(c.G), linear(c.B)}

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

// TestSeriesDistinct keeps a palette's source colours at least
// minDeltaE apart (CIEDE2000), and each extra at least minDeltaE from
// every other colour of its palette, on the fills. The published
// colours pass unchanged: Tableau 10 at 18.1 (red/pink), Okabe–Ito at
// 21.7, Tol Muted at 15.0 (wine/purple, as published).
func TestSeriesDistinct(t *testing.T) {
	t.Parallel()

	// Control: the floor rejects the former darkened light pink #FF5365
	// next to Tableau red.
	if d := ciede2000(lab(hexRGB(0xE15759)), lab(hexRGB(0xFF5365))); d >= minDeltaE {
		t.Fatalf("control: red/pink ΔE00 %.1f ≥ %d", d, minDeltaE)
	}

	for _, p := range Palettes() {
		n := canonicalCount[p]
		for _, th := range []Theme{Light, Dark} {
			cs := fillsOf(p, th)

			if d, i, j := minDistance(cs[:n], lab); d < minDeltaE {
				t.Errorf("%s theme %d colours %d and %d: ΔE00 %.1f < %d", p.Name(), th, i, j, d, minDeltaE)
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

// cvdFloor is the smallest ΔE00 allowed between the source fills of a
// colour-blind safe palette under simulated deuteranopia and protanopia,
// on both themes: the published palettes' own minima (Okabe–Ito 11.61,
// orange/yellow under deuteranopia; Tol Muted 11.797, indigo/wine
// under protanopia), rounded down to 0.1.
var cvdFloor = map[Palette]float64{OkabeIto: 11.6, TolMuted: 11.7}

func TestSeriesColourBlind(t *testing.T) {
	t.Parallel()

	sims := map[string][3][3]float64{"deuteranopia": deuteranopia, "protanopia": protanopia}

	// Controls: Tableau 10 red and green look alike to a deuteranope;
	// Okabe–Ito yellow darkened to 3:1 on white (#A09829) falls far below
	// the floor next to vermillion.
	tab := fillsOf(Tableau10, Dark)
	if d := ciede2000(simulate(tab[2], deuteranopia), simulate(tab[4], deuteranopia)); d >= 5 {
		t.Fatalf("control: Tableau red/green under deuteranopia ΔE00 %.1f, want < 5", d)
	}

	if d := ciede2000(simulate(hexRGB(0xA09829), deuteranopia), simulate(hexRGB(0xD55E00), deuteranopia)); d >= cvdFloor[OkabeIto] {
		t.Fatalf("control: darkened yellow/vermillion ΔE00 %.1f, want < %v", d, cvdFloor[OkabeIto])
	}

	for p, floor := range cvdFloor {
		for _, th := range []Theme{Light, Dark} {
			cs := fillsOf(p, th)
			for name, m := range sims {
				see := func(c RGB) [3]float64 { return simulate(c, m) }
				if d, i, j := minDistance(cs[:p.SafeSeries()], see); d < floor {
					t.Errorf("%s theme %d %s: colours %d and %d ΔE00 %.2f < %v", p.Name(), th, name, i, j, d, floor)
				}
			}
		}
	}
}

// extrasCVD is the measured minimum ΔE00 over all 12 fills under
// deuteranopia or protanopia, where the extras join: Okabe–Ito olive
// #736C2B against crimson #CD1D41 (series 9 and 11) at 4.1 under
// deuteranopia, Tol Muted olive #999933 against orange #DF750C (series
// 5 and 10) at 4.9 under deuteranopia. Both are below cvdFloor, which
// is why SafeSeries stops before the extras.
var extrasCVD = map[Palette]float64{OkabeIto: 4.1, TolMuted: 4.9}

func TestSafeSeries(t *testing.T) {
	t.Parallel()

	want := map[Palette]int{Tableau10: 12, OkabeIto: 8, TolMuted: 9}
	for _, p := range Palettes() {
		if got := p.SafeSeries(); got != want[p] {
			t.Errorf("%s SafeSeries = %d, want %d", p.Name(), got, want[p])
		}
	}

	if Palette(9).SafeSeries() != 12 {
		t.Error("an unknown palette does not read as Tableau10")
	}

	// Over the whole palette, extras included, the floor no longer holds:
	// the minimum is the measured one.
	for p, measured := range extrasCVD {
		for _, th := range []Theme{Light, Dark} {
			cs := fillsOf(p, th)
			worst := math.Inf(1)

			for _, m := range [][3][3]float64{deuteranopia, protanopia} {
				d, _, _ := minDistance(cs, func(c RGB) [3]float64 { return simulate(c, m) })
				worst = min(worst, d)
			}

			if math.Abs(worst-measured) > 0.05 || worst >= cvdFloor[p] {
				t.Errorf("%s theme %d: all-12 minimum ΔE00 %.2f, want %.1f (below the floor %v)", p.Name(), th, worst, measured, cvdFloor[p])
			}
		}
	}
}
