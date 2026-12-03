package ui

import (
	"math"

	"github.com/paulourio/bqui/internal/colorscale"
)

// The execution graph fills each stage's node by its share of the
// busiest stage's slot time, up to graphHeatMax of the way to the
// theme's hot colour, and keeps every text on it at graphTextContrast
// or more (WCAG AA for small text).
const (
	graphHeatMax      = 0.7
	graphTextContrast = colorscale.MaxTextContrast
)

// graphPalette is the execution graph's colours, resolved for one
// appearance: the idle node fill, the theme's hot colour and the title
// and detail text colours, each with its alpha.
type graphPalette struct {
	Base, Hot, Label, Secondary colorscale.RGB
	HotA, LabelA, SecondaryA    float64
}

// nodeInks are the opaque colours of one node: its fill and the texts
// drawn on it.
type nodeInks struct{ Fill, Title, Detail, Flag colorscale.RGB }

// node is the inks of a stage with the given share (slot time over the
// busiest stage's, clamped to [0, 1]; NaN reads as 0). The flag wants
// the hot colour, the title the label colour and the detail the
// secondary label colour; each is moved toward black or white only as
// far as it takes to reach graphTextContrast on the fill (the detail:
// no further than its contrast on an idle node, which macOS sets).
func (p graphPalette) node(share float64) nodeInks {
	if !(share > 0) {
		share = 0
	}

	fill := colorscale.Mix(p.Base, colorscale.Over(p.Hot, p.HotA, p.Base), graphHeatMax*min(share, 1))
	idle := colorscale.Contrast(p.Secondary, p.SecondaryA, p.Base)

	return nodeInks{
		Fill:   fill,
		Title:  colorscale.Readable(p.Label, p.LabelA, fill, graphTextContrast),
		Detail: colorscale.Readable(p.Secondary, p.SecondaryA, fill, min(graphTextContrast, idle)),
		Flag:   colorscale.Readable(p.Hot, 1, fill, graphTextContrast),
	}
}

// defaultGraphHot is the hot colour when the theme gives none (#f27326).
var defaultGraphHot = colorscale.RGB{R: 0.95, G: 0.45, B: 0.15}

// fallbackGraphPalette approximates macOS's controlBackgroundColor,
// labelColor and secondaryLabelColor for one appearance, with the
// default hot colour; used for a colour that does not resolve.
func fallbackGraphPalette(dark bool) graphPalette {
	if dark {
		white := colorscale.RGB{R: 1, G: 1, B: 1}

		return graphPalette{
			Base: colorscale.RGB{R: 0x1E / 255.0, G: 0x1E / 255.0, B: 0x1E / 255.0}, Hot: defaultGraphHot,
			Label: white, Secondary: white, HotA: 1, LabelA: 0.85, SecondaryA: 0.55,
		}
	}

	return graphPalette{
		Base: colorscale.RGB{R: 1, G: 1, B: 1}, Hot: defaultGraphHot,
		HotA: 1, LabelA: 0.85, SecondaryA: 0.5,
	}
}

// slotShare is a stage's share of the busiest stage's slot time.
func slotShare(slotMs int64, maxSlot float64) float64 {
	if maxSlot <= 0 || math.IsNaN(maxSlot) {
		return 0
	}

	return float64(slotMs) / maxSlot
}
