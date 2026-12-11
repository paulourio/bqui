package lineageview

import (
	"strings"

	"github.com/paulourio/bqui/internal/lineage"
)

// Names says how much of a table's path its node shows. Temp tables,
// statements and CTEs always show their own names.
type Names uint8

// The name details, in menu order.
const (
	NameOnly    Names = iota // "orders"
	NameDataset              // "sales.orders"
	NameFull                 // "acme.sales.orders", the project filled in
	numNames
)

// DefaultNames is the detail of a window with none saved.
const DefaultNames = NameOnly

// Name detail keys, as UIState.LineageNames saves them.
const (
	NamesKeyName    = "name"
	NamesKeyDataset = "dataset"
	NamesKeyFull    = "full"
)

// NamesKey is nm's saved key.
func NamesKey(nm Names) string {
	switch nm {
	case NameDataset:
		return NamesKeyDataset
	case NameFull:
		return NamesKeyFull
	case NameOnly, numNames:
	}

	return NamesKeyName
}

// ParseNames reads a saved key; anything else, "" included, is
// DefaultNames.
func ParseNames(s string) Names {
	switch s {
	case NamesKeyName:
		return NameOnly
	case NamesKeyDataset:
		return NameDataset
	case NamesKeyFull:
		return NameFull
	}

	return DefaultNames
}

// tableNames gives each table node of g its shown name per detail, and
// each box whose label ends with the table it writes its label with
// that table shown the same way ("CREATE TABLE daily"); "" for the
// other nodes. A two-part name gets project in front for NameFull. A
// shortened name that two different tables share grows by one path
// part at a time until the tables differ, so "a.sales.orders" and
// "b.raw.orders" show as "sales.orders" and "raw.orders" in NameOnly.
func tableNames(g *lineage.Graph, project string) [numNames][]string {
	var out [numNames][]string

	full := make([]string, len(g.Nodes)) // a table's full name, or the table a box's label ends with
	prefix := make(map[int]string)       // box → its label's words, with the space
	has := false

	for i := range g.Nodes {
		n := &g.Nodes[i]
		if int(n.Name) >= len(g.Strings) {
			continue
		}

		name := g.Strings[n.Name]

		switch {
		case n.Kind == lineage.KindTable:
		case n.Kind == lineage.KindBox && n.Flags&lineage.FlagTargetLabel != 0:
			var ok bool
			prefix[i], name, ok = boxTargetParts(g, i, name)
			if !ok {
				continue
			}
		default:
			continue
		}

		if project != "" && strings.Count(name, ".") == 1 {
			name = project + "." + name
		}

		full[i], has = name, true
	}

	if !has {
		return out
	}

	out[NameOnly] = shortNames(full, 1)
	out[NameDataset] = shortNames(full, 2)
	out[NameFull] = full

	for i, p := range prefix {
		for nm := range numNames {
			out[nm][i] = p + out[nm][i]
		}
	}

	return out
}

// shortNames keeps the last parts of each full name ("" stays ""),
// adding parts to the names that would otherwise show two different
// tables the same way.
func shortNames(full []string, parts int) []string {
	keep := make([]int, len(full))
	out := make([]string, len(full))

	for i, f := range full {
		if f != "" {
			keep[i] = parts
			out[i] = lastParts(f, parts)
		}
	}

	// Each round adds a part to every clashing name; a name grows to its
	// full length at most, where it no longer clashes, so the loop ends.
	for {
		clash := clashes(full, out)
		grew := false

		for i, f := range full {
			if f != "" && clash[out[i]] && out[i] != f {
				keep[i]++
				out[i] = lastParts(f, keep[i])
				grew = true
			}
		}

		if !grew {
			return out
		}
	}
}

// clashes are the shown names that stand for two different full names.
func clashes(full, shown []string) map[string]bool {
	first := make(map[string]string, len(full)) // shown name → first full name
	out := make(map[string]bool)

	for i, f := range full {
		if f == "" {
			continue
		}

		if g, ok := first[shown[i]]; !ok {
			first[shown[i]] = f
		} else if g != f {
			out[shown[i]] = true
		}
	}

	return out
}

// lastParts is the last n dot-separated parts of name, or all of it.
func lastParts(name string, n int) string {
	end := len(name)

	for ; n > 0; n-- {
		i := strings.LastIndexByte(name[:end], '.')
		if i < 0 {
			return name
		}

		end = i
	}

	return name[end+1:]
}

func boxTargetParts(g *lineage.Graph, box int, name string) (prefix, target string, ok bool) {
	if t, found := targetTableName(g, box); found {
		if pfx, suf := strings.CutSuffix(name, t); suf && strings.HasSuffix(pfx, " ") {
			return pfx, t, true
		}
	}

	cut := strings.LastIndexByte(name, ' ')
	if cut < 0 {
		return "", "", false
	}

	return name[:cut+1], name[cut+1:], true
}

func targetTableName(g *lineage.Graph, box int) (string, bool) {
	if name, ok := writtenTargetEdge(g, box); ok {
		return name, true
	}

	for j := range g.Nodes {
		if int(g.Nodes[j].Parent) == box && g.Nodes[j].Kind == lineage.KindFinal {
			if name, ok := writtenTargetEdge(g, j); ok {
				return name, true
			}
		}
	}

	return "", false
}

func writtenTargetEdge(g *lineage.Graph, node int) (string, bool) {
	for _, dst := range g.Edges(node) {
		if dst < 0 || int(dst) >= len(g.Nodes) {
			continue
		}

		dn := &g.Nodes[dst]
		if dn.Kind == lineage.KindTable && dn.Flags&lineage.FlagWritten != 0 && int(dn.Name) < len(g.Strings) {
			return g.Strings[dn.Name], true
		}
	}

	return "", false
}
