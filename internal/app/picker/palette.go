package picker

// CueGroup is one of the seven colour families used for Telescope kind pills.
// Closely related kinds share a family so mixed search results separate at a
// glance instead of crowding neighbouring hues.
type CueGroup uint8

// Semantic kind colour groups.
const (
	GroupTable     CueGroup = iota // table, clone, shard group (blue)
	GroupView                      // view, materialized view (purple)
	GroupQuery                     // query (green)
	GroupJob                       // job (orange)
	GroupSnapshot                  // snapshot, table snapshot (rose)
	GroupSpecial                   // external, model, routine (teal)
	GroupContainer                 // dataset, project (neutral slate)
)

// CueGroupCount is the number of semantic kind colour groups.
const CueGroupCount = int(GroupContainer) + 1

// RGBA is an sRGB colour with channels in [0, 1].
type RGBA struct {
	R, G, B, A float64
}

// CueColors holds the text and translucent pill fill colours for one kind.
type CueColors struct {
	Text RGBA
	Pill RGBA
}

func rgb(r, g, b uint8) RGBA {
	return RGBA{R: float64(r) / 255, G: float64(g) / 255, B: float64(b) / 255, A: 1}
}

func rgba(r, g, b uint8, a float64) RGBA {
	return RGBA{R: float64(r) / 255, G: float64(g) / 255, B: float64(b) / 255, A: a}
}

// Group maps a result Cue to its semantic colour family.
func (c Cue) Group() CueGroup {
	switch c {
	case CueTable, CueShardGroup:
		return GroupTable
	case CueView:
		return GroupView
	case CueQuery:
		return GroupQuery
	case CueJob:
		return GroupJob
	case CueSnapshot:
		return GroupSnapshot
	case CueExternal, CueModel, CueRoutine:
		return GroupSpecial
	case CueDataset, CueProject:
		return GroupContainer
	}
	return GroupTable
}

// Light and dark palettes for the seven semantic groups. The six chromatic
// families span the hue wheel (blue, purple, green, orange, rose, teal) while
// structural containers (dataset, project) use neutral slate so leaf objects
// stand out. Each foreground meets WCAG AA (4.5:1) over its tinted pill on
// table rows and over unemphasized macOS row selection.
var (
	lightCuePalette = [CueGroupCount]CueColors{
		GroupTable:     {Text: rgb(0x11, 0x4B, 0xB0), Pill: rgba(0x1D, 0x64, 0xD8, 0.12)},
		GroupView:      {Text: rgb(0x68, 0x1B, 0xAB), Pill: rgba(0x7E, 0x22, 0xCE, 0.12)},
		GroupQuery:     {Text: rgb(0x0D, 0x5F, 0x2B), Pill: rgba(0x15, 0x80, 0x3D, 0.12)},
		GroupJob:       {Text: rgb(0x90, 0x3A, 0x00), Pill: rgba(0xC2, 0x59, 0x0A, 0.13)},
		GroupSnapshot:  {Text: rgb(0xA6, 0x0E, 0x3C), Pill: rgba(0xC8, 0x1E, 0x4F, 0.12)},
		GroupSpecial:   {Text: rgb(0x07, 0x5B, 0x5F), Pill: rgba(0x0D, 0x7A, 0x7E, 0.12)},
		GroupContainer: {Text: rgb(0x40, 0x48, 0x54), Pill: rgba(0x5B, 0x65, 0x73, 0.12)},
	}
	darkCuePalette = [CueGroupCount]CueColors{
		GroupTable:     {Text: rgb(0x9E, 0xCC, 0xFF), Pill: rgba(0x3B, 0x82, 0xF6, 0.22)},
		GroupView:      {Text: rgb(0xDF, 0xB5, 0xFF), Pill: rgba(0xA8, 0x55, 0xF7, 0.22)},
		GroupQuery:     {Text: rgb(0x6E, 0xF0, 0x91), Pill: rgba(0x22, 0xC5, 0x5E, 0.20)},
		GroupJob:       {Text: rgb(0xFF, 0xC3, 0x7A), Pill: rgba(0xF9, 0x73, 0x16, 0.22)},
		GroupSnapshot:  {Text: rgb(0xFF, 0xAE, 0xBE), Pill: rgba(0xF4, 0x3F, 0x5E, 0.22)},
		GroupSpecial:   {Text: rgb(0x56, 0xE8, 0xE0), Pill: rgba(0x14, 0xB8, 0xA6, 0.20)},
		GroupContainer: {Text: rgb(0xC9, 0xD1, 0xDC), Pill: rgba(0x94, 0xA3, 0xB8, 0.18)},
	}
)

// Colors returns the text and pill fill colours for c in light or dark mode.
func (c Cue) Colors(dark bool) CueColors {
	return c.Group().Colors(dark)
}

// Colors returns the text and pill fill colours for g in light or dark mode.
func (g CueGroup) Colors(dark bool) CueColors {
	if int(g) >= CueGroupCount {
		g = GroupTable
	}
	if dark {
		return darkCuePalette[g]
	}
	return lightCuePalette[g]
}
