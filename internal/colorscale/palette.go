package colorscale

// categorical is the 12-colour palette per theme, as 0xRRGGBB: Tableau
// 10 plus violet and rose. On Light each colour is darkened (HLS
// lightness) until it reaches 3:1 against white; Dark keeps the Tableau
// values, which already reach 3:1 against #1E1E1E. Tests enforce the
// contrast and keep every pair apart.
var categorical = [...][12]uint32{
	Light: {
		0x4E79A7, 0xDF760E, 0xE15759, 0x539D97, 0x59A14F, 0xB18E11,
		0xB07AA1, 0xFF5365, 0x9C755F, 0x9D8F89, 0x8F6BD6, 0xD45087,
	},
	Dark: {
		0x4E79A7, 0xF28E2B, 0xE15759, 0x76B7B2, 0x59A14F, 0xEDC948,
		0xB07AA1, 0xFF9DA7, 0x9C755F, 0xBAB0AC, 0x8F6BD6, 0xD45087,
	},
}

// Categorical is the 12-colour palette of theme t for telling series
// apart, each colour ≥ 3:1 against the plot background (#FFFFFF light,
// #1E1E1E dark; WCAG 1.4.11).
func Categorical(t Theme) [12]RGB {
	if t != Dark {
		t = Light
	}

	var p [12]RGB
	for i, h := range categorical[t] {
		p[i] = hexRGB(h)
	}

	return p
}
