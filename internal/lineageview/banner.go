package lineageview

import (
	"strconv"

	"github.com/paulourio/bqui/internal/dag"
	"github.com/paulourio/bqui/internal/lineage"
)

// BannerKind orders the banners: earlier kinds matter more.
type BannerKind uint8

// Banner kinds, in priority order.
const (
	BannerStale    BannerKind = iota // the graph is grey: the SQL does not parse
	BannerCut                        // a build bound stopped the graph
	BannerFolded                     // boxes kept collapsed at the layout cap
	BannerDropped                    // the layout cut elements
	BannerDynamic                    // dynamic statements draw no reads or writes
	BannerUnparsed                   // statements skipped, the graph not grey
)

// MaxBanners is how many banners the canvas shows; the rest wait.
const MaxBanners = 2

// Banner is one line over the graph. A banner with a Pos moves the
// editor there when clicked.
type Banner struct {
	Kind BannerKind
	Text string
	Pos  *lineage.Pos
}

// Banners lists the banners for what is shown, most important first.
func Banners(sh Shown) []Banner {
	sc := sh.Scene
	if sc == nil {
		return nil
	}

	var out []Banner

	n := &sc.G.Notes

	if sh.Stale {
		text := "SQL does not parse"
		if sh.Line > 0 {
			text += " (line " + strconv.Itoa(int(sh.Line)) + ")"
		}

		out = append(out, Banner{Kind: BannerStale, Text: text + ": showing the version from " + sh.Since.Format("15:04:05")})
	}

	if n.Cut != lineage.CutNone {
		pos := n.CutAt
		out = append(out, Banner{
			Kind: BannerCut, Pos: &pos,
			Text: "Lineage stops at statement " + Grouped(int(n.CutStmt)) + ": " + n.Cut.String(),
		})
	}

	if sc.Folded > 0 {
		out = append(out, Banner{
			Kind: BannerFolded,
			Text: count(sc.Folded, "box stays", "boxes stay") + " collapsed: the " + Grouped(dag.MaxNodes) + "-node layout limit",
		})
	}

	if d := sc.D.Dropped(); d.Any() {
		text := d.String()
		if d.Nodes > 0 {
			text = "Showing " + Grouped(sc.Len()) + " of " + Grouped(sc.Len()+d.Nodes) + " nodes: " + text
		}

		out = append(out, Banner{Kind: BannerDropped, Text: text})
	}

	if n.Dynamic > 0 {
		pos := n.FirstDynamic
		out = append(out, Banner{Kind: BannerDynamic, Pos: &pos, Text: "Partial lineage: " + count(n.Dynamic, "dynamic statement", "dynamic statements")})
	}

	if n.Unparsed > 0 && !sh.Stale {
		pos := n.FirstUnparsed
		out = append(out, Banner{Kind: BannerUnparsed, Pos: &pos, Text: count(n.Unparsed, "statement does", "statements do") + " not parse"})
	}

	return out
}

// Note is the text shown in place of the graph, "" when there is a graph
// to draw.
func Note(sh Shown) string {
	switch {
	case sh.Scene == nil:
		return "Building lineage…"
	case sh.Scene.Len() > 0:
		return ""
	case sh.Scene.G.Notes.Unparsed > 0:
		return "The SQL does not parse yet."
	default:
		return "No tables: the SQL reads and writes none."
	}
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}

	return Grouped(n) + " " + many
}

// Grouped formats n with thousands separators: 2000 → "2,000", -1234 →
// "-1,234". The Lineage banners and the Execution graph's note share it.
func Grouped(n int) string {
	s := strconv.Itoa(n)

	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}
