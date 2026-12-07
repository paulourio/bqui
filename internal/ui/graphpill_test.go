package ui

import (
	"testing"

	"github.com/paulourio/bqui/internal/colorscale"
)

// TestPillInks checks call pills on idle and hot nodes in both
// appearances: the text reaches WCAG AA on the pill, which differs from
// the node fill; without a theme function colour the label colour
// stands in.
func TestPillInks(t *testing.T) {
	t.Parallel()

	fn := colorscale.RGB{R: 0.86, G: 0.86, B: 0.67} // a light theme function colour

	for _, dark := range []bool{false, true} {
		for _, withFunc := range []bool{true, false} {
			p := fallbackGraphPalette(dark)
			if withFunc {
				p.Func, p.FuncA = fn, 1
			}

			for _, share := range []float64{0, 0.5, 1} {
				in := p.node(share)
				if c := colorscale.Contrast(in.Pill, 1, in.PillFill); c < graphTextContrast-1e-6 {
					t.Errorf("dark %v func %v share %v: pill contrast %.2f", dark, withFunc, share, c)
				}

				if in.PillFill == in.Fill {
					t.Errorf("dark %v share %v: pill fill equals the node fill", dark, share)
				}
			}
		}
	}
}
