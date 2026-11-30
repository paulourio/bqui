package colorscale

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

// categorical holds each palette per theme as 0xRRGGBB: the source's
// colours in its order, then extras up to 12, each at least 15 CIEDE2000
// from every other colour of its palette. A colour below 3:1 against the
// plot background (WCAG 1.4.11) has only its luminance changed, keeping
// its chromaticity: scaled down in linear RGB on Light, scaled up (then
// mixed with white) on Dark, at times further than 3:1 needs to keep the
// palette's colours apart. Tests enforce the contrast, the CIEDE2000
// distances and, for the colour-blind safe palettes, the distances under
// simulated deuteranopia and protanopia.
var categorical = [...][2][12]uint32{
	// Tableau 10 (Tableau Software, 2016), as published in
	// d3-scale-chromatic's schemeTableau10 (ISC licence). Light darkens
	// orange, teal, yellow, pink and grey just to 3:1. Extras: violet and
	// dark teal.
	Tableau10: {
		Light: {
			0x4E79A7, 0xD77E25, 0xE15759, 0x659E99, 0x59A14F, 0xAC9132,
			0xB07AA1, 0xCD7D85, 0x9C755F, 0x9A928F, 0x7F20DF, 0x32675E,
		},
		Dark: {
			0x4E79A7, 0xF28E2B, 0xE15759, 0x76B7B2, 0x59A14F, 0xEDC948,
			0xB07AA1, 0xFF9DA7, 0x9C755F, 0xBAB0AC, 0x9025FB, 0x397369,
		},
	},
	// Okabe & Ito, "Color Universal Design: How to make figures and
	// presentations that are friendly to colorblind people" (2008):
	// black, orange, sky blue, bluish green, yellow, blue, vermillion,
	// reddish purple. Dark draws black as light grey #E0E0E0. Light
	// darkens orange, sky blue and yellow. Extras: violet, crimson,
	// grey, lavender.
	OkabeIto: {
		Light: {
			0x000000, 0x8C6000, 0x4A9CCA, 0x009E73, 0x8A8322, 0x0072B2,
			0xD55E00, 0xCC79A7, 0x7F20DF, 0x861326, 0x5A5A5A, 0x9688DD,
		},
		Dark: {
			0xE0E0E0, 0xE69F00, 0x56B4E9, 0x009E73, 0xF0E442, 0x0072B2,
			0xD55E00, 0xCC79A7, 0x9025FB, 0xCB223E, 0x696969, 0x9688DD,
		},
	},
	// Paul Tol, "Colour Schemes", SRON technical note SRON/EPS/TN/09-002
	// (2021), the muted qualitative scheme without its pale grey for bad
	// data: indigo, cyan, teal, green, olive, sand, rose, wine, purple.
	// Light darkens cyan, teal, olive and sand; Dark lightens indigo,
	// green and wine. Extras: rust, slate, green.
	TolMuted: {
		Light: {
			0x332288, 0x669BB5, 0x41A393, 0x117733, 0x66661F, 0xA19455,
			0xCC6677, 0x882255, 0xAA4499, 0xB34D19, 0x325E67, 0x47A815,
		},
		Dark: {
			0x6547FB, 0x88CCEE, 0x44AA99, 0x127A34, 0x999933, 0xDDCC77,
			0xCC6677, 0xDEB8C5, 0xAA4499, 0xB34D19, 0x3D717B, 0x60DF20,
		},
	},
}

// canonicalCount is how many leading colours of each palette come from
// its source; the rest are extras.
var canonicalCount = [...]int{Tableau10: 10, OkabeIto: 8, TolMuted: 9}

// Categorical is the 12 colours of palette p for theme t, each ≥ 3:1
// against the plot background (#FFFFFF light, #1E1E1E dark; WCAG 1.4.11).
func Categorical(p Palette, t Theme) [12]RGB {
	if t != Dark {
		t = Light
	}

	var out [12]RGB
	for i, h := range categorical[p.known()][t] {
		out[i] = hexRGB(h)
	}

	return out
}
