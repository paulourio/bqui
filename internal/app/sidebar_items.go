package app

import (
	"strconv"

	"github.com/paulourio/bqui/internal/sidebar"
	"github.com/paulourio/bqui/internal/store"
)

// SidebarSource says which tree an item of the unified sidebar comes from.
type SidebarSource int

const (
	// SourceQueries is the saved-query tree of the window's library.
	SourceQueries SidebarSource = iota
	// SourceExplorer is the BigQuery catalog tree.
	SourceExplorer
)

// QueryKind is the kind of a saved-query tree item.
type QueryKind int

const (
	// QueryFolder is a folder of saved queries.
	QueryFolder QueryKind = iota
	// QuerySaved is one saved .sql query.
	QuerySaved
)

// ItemKind is the kind of one item of the unified sidebar: its source tree and
// the kind within it. Only the field for the source is meaningful.
type ItemKind struct {
	Source SidebarSource
	Query  QueryKind
	Node   NodeKind
}

// ExplorerItems converts the explorer tree under id into sidebar items. The
// explorer's loaded nodes are the source; placeholders stay unmatched.
func ExplorerItems(tr *Tree, id uint64) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]

	for _, c := range tr.Children(id) {
		n, _ := tr.Node(c)

		it := sidebar.Item[ItemKind]{
			Key:       "node:" + strconv.FormatUint(c, 10),
			Kind:      ItemKind{Source: SourceExplorer, Node: n.Kind},
			Title:     n.Title,
			Detail:    n.Detail,
			Table:     isTable(n.Kind),
			Unmatched: n.Kind == KindPlaceholder,
			Children:  ExplorerItems(tr, c),
		}

		switch n.Kind {
		case KindProject:
			it.Project = n.Title
		case KindDataset:
			it.Dataset = n.Title
		case KindRoot, KindSection, KindTable, KindView, KindMaterializedView,
			KindExternalTable, KindSnapshot, KindRoutine, KindModel,
			KindPlaceholder, KindShardGroup:
		}

		out = append(out, it)
	}

	return out
}

// QueryItems converts the saved-query tree into sidebar items, in the order
// the tree displays them. A folder's children follow its Children order; when
// that is empty, folders come before queries, as the tree lists them.
func QueryItems(t store.Tree) []sidebar.Item[ItemKind] {
	return queryLevel(t.Dirs, t.Queries, t.Children)
}

func queryLevel(dirs []store.DirNode, queries []store.Query, children []store.TreeChild) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]

	if len(children) == 0 {
		for _, d := range dirs {
			out = append(out, folderItem(d))
		}

		for _, q := range queries {
			out = append(out, queryItem(q))
		}

		return out
	}

	for _, c := range children {
		if c.IsDir {
			if c.Index >= 0 && c.Index < len(dirs) {
				out = append(out, folderItem(dirs[c.Index]))
			}

			continue
		}

		if c.Index >= 0 && c.Index < len(queries) {
			out = append(out, queryItem(queries[c.Index]))
		}
	}

	return out
}

func folderItem(d store.DirNode) sidebar.Item[ItemKind] {
	return sidebar.Item[ItemKind]{
		Key:      "dir:" + d.RelDir,
		Kind:     ItemKind{Source: SourceQueries, Query: QueryFolder},
		Title:    d.Name,
		Children: queryLevel(d.Dirs, d.Queries, d.Children),
	}
}

func queryItem(q store.Query) sidebar.Item[ItemKind] {
	return sidebar.Item[ItemKind]{
		Key:    "query:" + q.Path,
		Kind:   ItemKind{Source: SourceQueries, Query: QuerySaved},
		Title:  q.DisplayTitle(),
		Detail: q.Name,
	}
}
