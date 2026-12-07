package ui

import (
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
	// Func is the editor theme's function colour (function call pills).
	Func  colorscale.RGB
	FuncA float64
}

// nodeInks are the opaque colours of one node: its fill and the texts
// drawn on it, and its function pills' fill and text.
type nodeInks struct{ Fill, Title, Detail, Flag, PillFill, Pill colorscale.RGB }

// graphPillTint is how far a pill's fill moves from the node fill toward
// the title colour: a darker pill on a light node, a lighter one on a
// dark or hot node.
const graphPillTint = 0.14

// node is the inks of a stage with the given share (slot time over the
// busiest stage's, clamped to [0, 1]; NaN reads as 0). The flag wants
// the hot colour, the title the label colour and the detail the
// secondary label colour; each is moved toward black or white only as
// far as it takes to reach graphTextContrast on the fill (the detail:
// no further than its contrast on an idle node, which macOS sets).
func (p graphPalette) node(share float64) nodeInks {
	fill := p.fill(share)
	idle := colorscale.Contrast(p.Secondary, p.SecondaryA, p.Base)
	title := colorscale.Readable(p.Label, p.LabelA, fill, graphTextContrast)
	pill := colorscale.Mix(fill, title, graphPillTint)

	fn, fnA := p.Func, p.FuncA
	if fnA <= 0 {
		fn, fnA = p.Label, p.LabelA
	}

	return nodeInks{
		Fill:     fill,
		Title:    title,
		Detail:   colorscale.Readable(p.Secondary, p.SecondaryA, fill, min(graphTextContrast, idle)),
		Flag:     colorscale.Readable(p.Hot, 1, fill, graphTextContrast),
		PillFill: pill,
		Pill:     colorscale.Readable(fn, fnA, pill, graphTextContrast),
	}
}

// fill is the node fill alone for share (as node clamps it), without the
// text colours' contrast search: what the minimap draws.
func (p graphPalette) fill(share float64) colorscale.RGB {
	if !(share > 0) {
		share = 0
	}

	return colorscale.Mix(p.Base, colorscale.Over(p.Hot, p.HotA, p.Base), graphHeatMax*min(share, 1))
}

// graphInks keeps each stage's inks for one palette, so redrawing and
// scrolling do not run the contrast search again. A different palette
// (appearance or theme change) empties it; the owner resets it when the
// plan changes, so it holds at most one entry per stage of the plan.
type graphInks struct {
	pal    graphPalette
	byID   map[int64]nodeInks
	misses int // inks computed (tests)
}

// node is stage id's inks under p, computed with share on a miss.
func (c *graphInks) node(p graphPalette, id int64, share float64) nodeInks {
	if c.byID == nil || c.pal != p {
		c.pal, c.byID = p, make(map[int64]nodeInks)
	}

	if in, ok := c.byID[id]; ok {
		return in
	}

	in := p.node(share)
	c.byID[id] = in
	c.misses++

	return in
}

// reset forgets every stage's inks (a new plan).
func (c *graphInks) reset() { c.byID = nil }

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
