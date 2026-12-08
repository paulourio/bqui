package picker

import (
	"math"
	"testing"
)

func TestCueGroups(t *testing.T) {
	cases := []struct {
		cue  Cue
		want CueGroup
	}{
		{CueTable, GroupTable},
		{CueShardGroup, GroupTable},
		{CueView, GroupView},
		{CueQuery, GroupQuery},
		{CueJob, GroupJob},
		{CueSnapshot, GroupSnapshot},
		{CueExternal, GroupSpecial},
		{CueModel, GroupSpecial},
		{CueRoutine, GroupSpecial},
		{CueDataset, GroupContainer},
		{CueProject, GroupContainer},
		{Cue(99), GroupTable},
	}
	for _, tc := range cases {
		if got := tc.cue.Group(); got != tc.want {
			t.Errorf("Cue(%d).Group() = %d, want %d", tc.cue, got, tc.want)
		}
	}
	if got := CueGroup(99).Colors(false); got != GroupTable.Colors(false) {
		t.Errorf("out-of-range group did not fall back to GroupTable: %+v", got)
	}
}

func TestCuePaletteContrast(t *testing.T) {
	type surface struct {
		name string
		bg   RGBA
	}
	modes := []struct {
		name     string
		dark     bool
		surfaces []surface
	}{
		{
			name: "light",
			dark: false,
			surfaces: []surface{
				{"row", rgb(0xFF, 0xFF, 0xFF)},
				{"alt-row", rgb(0xF5, 0xF5, 0xF7)},
				{"unemphasized-sel", rgb(0xDC, 0xDC, 0xDC)},
			},
		},
		{
			name: "dark",
			dark: true,
			surfaces: []surface{
				{"row", rgb(0x1E, 0x1E, 0x1E)},
				{"alt-row", rgb(0x26, 0x26, 0x28)},
				{"unemphasized-sel", rgb(0x46, 0x46, 0x46)},
			},
		},
	}

	const minContrast = 4.5
	for _, m := range modes {
		for g := range CueGroup(CueGroupCount) {
			cs := g.Colors(m.dark)
			if cs.Text.A != 1 {
				t.Errorf("%s group %d: text alpha = %v, want 1", m.name, g, cs.Text.A)
			}
			if cs.Pill.A <= 0 || cs.Pill.A >= 0.4 {
				t.Errorf("%s group %d: pill alpha = %v, want subtle tint in (0, 0.4)", m.name, g, cs.Pill.A)
			}
			for _, s := range m.surfaces {
				bg := compositeOver(cs.Pill, s.bg)
				if cr := contrastRatio(cs.Text, bg); cr < minContrast {
					t.Errorf("%s group %d on %s: contrast = %.2f, want >= %.1f", m.name, g, s.name, cr, minContrast)
				}
			}
		}
	}
}

func TestCuePaletteSeparation(t *testing.T) {
	const (
		minHueGap       = 34.0
		maxContainerSat = 0.25
		minChromaticSat = 0.50
	)
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		// Structural containers stay neutral slate so leaf objects stand out.
		_, sat := hueAndSat(GroupContainer.Colors(dark).Text)
		if sat > maxContainerSat {
			t.Errorf("%s container saturation = %.2f, want <= %.2f", mode, sat, maxContainerSat)
		}

		// The six chromatic groups stay saturated and well separated in hue.
		chromatic := []CueGroup{GroupTable, GroupView, GroupQuery, GroupJob, GroupSnapshot, GroupSpecial}
		hues := make([]float64, len(chromatic))
		for i, g := range chromatic {
			h, s := hueAndSat(g.Colors(dark).Text)
			if s < minChromaticSat {
				t.Errorf("%s group %d saturation = %.2f, want >= %.2f", mode, g, s, minChromaticSat)
			}
			hues[i] = h
		}
		for i := range chromatic {
			for j := i + 1; j < len(chromatic); j++ {
				gap := hueDistance(hues[i], hues[j])
				if gap < minHueGap {
					t.Errorf("%s groups %d and %d hue gap = %.1f deg (%.1f vs %.1f), want >= %.1f deg",
						mode, chromatic[i], chromatic[j], gap, hues[i], hues[j], minHueGap)
				}
			}
		}
	}
}

func compositeOver(fg, bg RGBA) RGBA {
	a := fg.A
	return RGBA{
		R: fg.R*a + bg.R*(1-a),
		G: fg.G*a + bg.G*(1-a),
		B: fg.B*a + bg.B*(1-a),
		A: 1,
	}
}

func relativeLuminance(c RGBA) float64 {
	lin := func(v float64) float64 {
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func contrastRatio(a, b RGBA) float64 {
	l1, l2 := relativeLuminance(a), relativeLuminance(b)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func hueAndSat(c RGBA) (hue, sat float64) {
	hi := max(c.R, c.G, c.B)
	lo := min(c.R, c.G, c.B)
	d := hi - lo
	l := (hi + lo) / 2
	if d == 0 {
		return 0, 0
	}
	sat = d / (1 - math.Abs(2*l-1))
	switch hi {
	case c.R:
		hue = math.Mod((c.G-c.B)/d, 6) * 60
	case c.G:
		hue = ((c.B-c.R)/d + 2) * 60
	default:
		hue = ((c.R-c.G)/d + 4) * 60
	}
	if hue < 0 {
		hue += 360
	}
	return hue, sat
}

func hueDistance(a, b float64) float64 {
	d := math.Abs(a - b)
	if d > 180 {
		return 360 - d
	}
	return d
}
