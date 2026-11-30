package colorscale

import "math"

// Palette is a 12-colour categorical palette for telling series apart.
type Palette uint8

// Palettes. The zero value is the default; any unknown value reads as
// Tableau10.
const (
	Tableau10 Palette = iota // Tableau 10, the default
	OkabeIto                 // Okabe–Ito, colour-blind safe
	TolMuted                 // Paul Tol's muted scheme, colour-blind safe
)

// paletteInfo names a palette for menus and for storage.
var paletteInfo = [...]struct{ title, name string }{
	Tableau10: {"Tableau 10", "tableau10"},
	OkabeIto:  {"Okabe–Ito (colour-blind safe)", "okabe-ito"},
	TolMuted:  {"Tol Muted (colour-blind safe)", "tol-muted"},
}

// Palettes lists every palette in menu order.
func Palettes() []Palette { return []Palette{Tableau10, OkabeIto, TolMuted} }

func (p Palette) known() Palette {
	if int(p) >= len(paletteInfo) {
		return Tableau10
	}

	return p
}

// Title is the menu text, e.g. "Okabe–Ito (colour-blind safe)".
func (p Palette) Title() string { return paletteInfo[p.known()].title }

// Name is the stable identifier to store the choice under, e.g.
// "okabe-ito"; ParsePalette reads it back.
func (p Palette) Name() string { return paletteInfo[p.known()].name }

// ParsePalette is the palette stored as name; ok is false for an unknown
// name, with Tableau10 returned.
func ParsePalette(name string) (p Palette, ok bool) {
	for i, in := range paletteInfo {
		if in.name == name {
			return Palette(i), true
		}
	}

	return Tableau10, false
}

// fills holds each palette per theme as 0xRRGGBB: the source's published
// colours in its order, unchanged on both themes, then extras up to 12.
// The extras reach 3:1 against both plot backgrounds and sit at least 15
// CIEDE2000 from every other colour of their palette. A published colour
// below 3:1 keeps its fill and gets an edge (see Series), so the palette
// keeps the lightness differences colour-blind viewers rely on.
var fills = [...][2][12]uint32{
	// Tableau 10, Tableau Software's default categorical palette since
	// Tableau 10 (2016), with its published hex values. Extras: violet,
	// dark teal.
	Tableau10: {
		Light: {
			0x4E79A7, 0xF28E2B, 0xE15759, 0x76B7B2, 0x59A14F, 0xEDC948,
			0xB07AA1, 0xFF9DA7, 0x9C755F, 0xBAB0AC, 0xA125F4, 0x06796E,
		},
		Dark: {
			0x4E79A7, 0xF28E2B, 0xE15759, 0x76B7B2, 0x59A14F, 0xEDC948,
			0xB07AA1, 0xFF9DA7, 0x9C755F, 0xBAB0AC, 0xA125F4, 0x06796E,
		},
	},
	// Okabe & Ito, "Color Universal Design: How to make figures and
	// presentations that are friendly to colorblind people" (2008):
	// black, orange, sky blue, bluish green, yellow, blue, vermillion,
	// reddish purple. The one change: Dark draws black as light grey
	// #E0E0E0, since black on #1E1E1E is invisible even with an edge.
	// Extras: olive, violet, crimson, lavender.
	OkabeIto: {
		Light: {
			0x000000, 0xE69F00, 0x56B4E9, 0x009E73, 0xF0E442, 0x0072B2,
			0xD55E00, 0xCC79A7, 0x736C2B, 0x9434F4, 0xCD1D41, 0x888DBF,
		},
		Dark: {
			0xE0E0E0, 0xE69F00, 0x56B4E9, 0x009E73, 0xF0E442, 0x0072B2,
			0xD55E00, 0xCC79A7, 0x736C2B, 0x9434F4, 0xCD1D41, 0x888DBF,
		},
	},
	// Paul Tol, "Colour Schemes", SRON technical note SRON/EPS/TN/09-002
	// (2021), the muted qualitative scheme without its pale grey for bad
	// data: indigo, cyan, teal, green, olive, sand, rose, wine, purple.
	// Extras: orange, blue, lavender.
	TolMuted: {
		Light: {
			0x332288, 0x88CCEE, 0x44AA99, 0x117733, 0x999933, 0xDDCC77,
			0xCC6677, 0x882255, 0xAA4499, 0xDF750C, 0x167198, 0x8E85E0,
		},
		Dark: {
			0x332288, 0x88CCEE, 0x44AA99, 0x117733, 0x999933, 0xDDCC77,
			0xCC6677, 0x882255, 0xAA4499, 0xDF750C, 0x167198, 0x8E85E0,
		},
	},
}

// canonicalCount is how many leading colours of each palette come from
// its source; the rest are extras.
var canonicalCount = [...]int{Tableau10: 10, OkabeIto: 8, TolMuted: 9}

// safeSeries is how many leading series keep a palette's colour-blind
// floor: the source colours. The extras are distinct for normal vision
// only.
var safeSeries = [...]int{Tableau10: 12, OkabeIto: 8, TolMuted: 9}

// SafeSeries is how many leading series of p stay apart for viewers with
// deuteranopia or protanopia: 8 for Okabe–Ito and 9 for Tol Muted (their
// published colours; the extras that follow can be confused with them),
// and all 12 for Tableau 10, which makes no colour-blind claim. A view
// drawing more series than this with a colour-blind safe palette should
// say so.
func (p Palette) SafeSeries() int { return safeSeries[p.known()] }

// plotBackground is the background series are drawn on, per theme.
var plotBackground = [...]RGB{Light: {1, 1, 1}, Dark: hexRGB(0x1E1E1E)}

// MinGraphicContrast is the WCAG 1.4.11 contrast a series mark needs
// against the plot background, through its fill or its edge.
const MinGraphicContrast = 3

// edgeTarget is the contrast an edge is made for, a little above
// MinGraphicContrast so rounding in the drawing path cannot drop it
// below.
const edgeTarget = 3.1

// SeriesColor is how one series is drawn. Fill is the palette's colour.
// HasEdge is set when Fill is below MinGraphicContrast against the plot
// background; Edge is then a darker (Light) or lighter (Dark) shade of
// the same hue that reaches it, for a 1 px border on bars and a casing
// under lines.
type SeriesColor struct {
	Fill, Edge RGB
	HasEdge    bool
}

// Series is the 12 colours of palette p for theme t, against the plot
// background #FFFFFF (Light) or #1E1E1E (Dark). Cheap: 12 colours with a
// bounded search each.
func Series(p Palette, t Theme) [12]SeriesColor {
	if t != Dark {
		t = Light
	}

	bg := plotBackground[t]

	var out [12]SeriesColor

	for i, h := range fills[p.known()][t] {
		c := SeriesColor{Fill: hexRGB(h)}
		if Contrast(c.Fill, 1, bg) < MinGraphicContrast {
			c.Edge, c.HasEdge = edge(c.Fill, t, bg), true
		}

		out[i] = c
	}

	return out
}

// edgeSteps bounds each bisection; 2^-40 is far below one 8-bit step.
const edgeSteps = 40

// edge is fill's shade that reaches edgeTarget against bg: on Light its
// linear-light RGB scaled down (same chromaticity); on Dark scaled up as
// far as the gamut allows, then mixed with white.
func edge(fill RGB, t Theme, bg RGB) RGB {
	v := [3]float64{linear(fill.R), linear(fill.G), linear(fill.B)}
	at := func(k, w float64) RGB {
		return RGB{encode(min(v[0]*k, 1)*(1-w) + w), encode(min(v[1]*k, 1)*(1-w) + w), encode(min(v[2]*k, 1)*(1-w) + w)}
	}
	ok := func(c RGB) bool { return Contrast(c, 1, bg) >= edgeTarget }

	if t != Dark { // the largest scale in [0, 1] that passes; 0 is black
		lo, hi := 0.0, 1.0
		for range edgeSteps {
			if k := (lo + hi) / 2; ok(at(k, 0)) {
				lo = k
			} else {
				hi = k
			}
		}

		return at(lo, 0)
	}

	kmax := 1 / max(v[0], v[1], v[2], 1e-12)
	if ok(at(kmax, 0)) { // the smallest scale in [1, kmax] that passes
		lo, hi := 1.0, kmax
		for range edgeSteps {
			if k := (lo + hi) / 2; ok(at(k, 0)) {
				hi = k
			} else {
				lo = k
			}
		}

		return at(hi, 0)
	}

	lo, hi := 0.0, 1.0 // the least white in [0, 1] that passes; 1 is white
	for range edgeSteps {
		if w := (lo + hi) / 2; ok(at(kmax, w)) {
			hi = w
		} else {
			lo = w
		}
	}

	return at(kmax, hi)
}

// encode is a linear-light component in sRGB, the inverse of linear.
func encode(v float64) float64 {
	v = min(max(v, 0), 1)
	if v <= 0.0031308 {
		return 12.92 * v
	}

	return 1.055*math.Pow(v, 1/2.4) - 0.055
}
