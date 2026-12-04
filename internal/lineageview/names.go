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

// tableNames gives each table node of g its shown name per detail; ""
// for the other nodes. A two-part name gets project in front for
// NameFull. A shortened name that two different tables share grows by
// one path part at a time until the tables differ, so "a.sales.orders"
// and "b.raw.orders" show as "sales.orders" and "raw.orders" in
// NameOnly.
func tableNames(g *lineage.Graph, project string) [numNames][]string {
	var out [numNames][]string

	full := make([]string, len(g.Nodes))
	has := false

	for i := range g.Nodes {
		if g.Nodes[i].Kind != lineage.KindTable || int(g.Nodes[i].Name) >= len(g.Strings) {
			continue
		}

		name := g.Strings[g.Nodes[i].Name]
		if project != "" && strings.Count(name, ".") == 1 {
			name = project + "." + name
		}

		full[i], has = name, true
	}

	if !has {
		return out
	}

	out[NameFull] = full
	out[NameOnly] = shortNames(full, 1)
	out[NameDataset] = shortNames(full, 2)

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
