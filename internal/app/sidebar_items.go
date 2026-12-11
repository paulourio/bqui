package app

import (
	"path"
	"slices"
	"strconv"
	"strings"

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
	// SourceCurrentQuery is the open query's table groups: Destination,
	// Referenced and Temp Tables, with the tables under each.
	SourceCurrentQuery
)

// QueryKind is the kind of a saved-query tree item.
type QueryKind int

const (
	// QueryFolder is a folder of saved queries.
	QueryFolder QueryKind = iota
	// QuerySaved is one saved .sql query.
	QuerySaved
	// QueryDraft is a query opened from a job and not saved yet.
	QueryDraft
	// QueryDraftFolder is a folder that keeping the draft will create.
	QueryDraftFolder
	// QueryNote is a non-actionable truncation notice from store.Tree.
	QueryNote
)

// ItemKind is the kind of one item of the unified sidebar: its source tree and
// the kind within it. Only the field for the source is meaningful.
type ItemKind struct {
	Source SidebarSource
	Query  QueryKind
	Node   NodeKind
}

// ExplorerItems converts the explorer tree under id into sidebar items, with
// the children children lists: the model's Children for what it shows
// (starred-only hides the rest), or the tree's own for every loaded node,
// and each node's labels and times (Explorer.Info; nil gives none).
// Placeholders stay unmatched.
func ExplorerItems(tr *Tree, children func(uint64) []uint64, info func(uint64) (ObjectInfo, bool), id uint64) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]

	for _, c := range children(id) {
		n, _ := tr.Node(c)

		it := sidebar.Item[ItemKind]{
			Key:       "node:" + strconv.FormatUint(c, 10),
			Kind:      ItemKind{Source: SourceExplorer, Node: n.Kind},
			Title:     n.Title,
			Detail:    n.Detail,
			Table:     isTable(n.Kind),
			Unmatched: n.Kind == KindPlaceholder,
			Children:  ExplorerItems(tr, children, info, c),
		}
		if info != nil {
			if o, ok := info(c); ok {
				it.Labels, it.Created, it.Modified = o.Labels, o.Created, o.Modified
			}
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
// that is empty, folders come before queries, as the tree lists them. labels
// returns a query file's header labels (see QueryLabels); nil gives none.
func QueryItems(t store.Tree, labels func(path string) map[string]string) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]

	if t.RootTruncated {
		out = append(out, queryNoteItem(
			t.Root+"\x00note",
			"Only "+CountInt(int64(t.FolderLimit))+" folders of the library are read",
			"The root folder holds more than "+CountInt(int64(t.FolderLimit))+" entries; items past them are not listed. "+
				"Which ones are read follows the folder's order on disk, not their names.",
		))
	}

	out = append(out, queryLevel(labels, t.Dirs, t.Queries, t.Children)...)

	if t.SkippedDirs > 0 {
		title := CountInt(int64(t.SkippedDirs)) + " more folders are not listed"
		if t.SkippedDirs == 1 {
			title = "1 more folder is not listed"
		}

		out = append(out, queryNoteItem(
			t.Root+"\x00budget",
			title,
			"The Queries tree reads at most "+CountInt(int64(t.EntryBudget))+" entries across folders. "+
				"Use Show Folder in Finder to see the rest.",
		))
	}

	if t.HitDepthLimit {
		out = append(out, queryNoteItem(
			t.Root+"\x00depth",
			"Folders deeper than "+strconv.Itoa(t.MaxDepth)+" levels are not listed",
			"The Queries tree descends at most "+strconv.Itoa(t.MaxDepth)+" folder levels below the opened root folder.",
		))
	}

	return out
}

func queryNoteItem(key, title, detail string) sidebar.Item[ItemKind] {
	return sidebar.Item[ItemKind]{
		Key:       "note:" + key,
		Kind:      ItemKind{Source: SourceQueries, Query: QueryNote},
		Title:     title,
		Detail:    detail,
		Unmatched: true,
	}
}

func queryLevel(labels func(string) map[string]string, dirs []store.DirNode, queries []store.Query, children []store.TreeChild) []sidebar.Item[ItemKind] {
	var out []sidebar.Item[ItemKind]

	if len(children) == 0 {
		for _, d := range dirs {
			out = append(out, folderItem(labels, d))
		}

		for _, q := range queries {
			out = append(out, queryItem(labels, q))
		}

		return out
	}

	for _, c := range children {
		if c.IsDir {
			if c.Index >= 0 && c.Index < len(dirs) {
				out = append(out, folderItem(labels, dirs[c.Index]))
			}

			continue
		}

		if c.Index >= 0 && c.Index < len(queries) {
			out = append(out, queryItem(labels, queries[c.Index]))
		}
	}

	return out
}

func folderItem(labels func(string) map[string]string, d store.DirNode) sidebar.Item[ItemKind] {
	children := queryLevel(labels, d.Dirs, d.Queries, d.Children)
	if d.Truncated {
		noteKey := d.Path
		if noteKey == "" {
			noteKey = d.RelDir
		}

		children = append(children, queryNoteItem(
			noteKey+"\x00note",
			"Only "+CountInt(int64(d.Limit))+" files of this folder are read",
			"The folder holds more than "+CountInt(int64(d.Limit))+" files; queries past them are not listed, "+
				"and ⌘1–⌘9 count only the listed ones. Which ones are read follows the folder's order on disk, not their names. "+
				"Move queries into subfolders to list them all.",
		))
	}

	return sidebar.Item[ItemKind]{
		Key:      "dir:" + d.RelDir,
		Kind:     ItemKind{Source: SourceQueries, Query: QueryFolder},
		Title:    d.Name,
		Workbook: d.RelDir,
		Children: children,
	}
}

func queryItem(labels func(string) map[string]string, q store.Query) sidebar.Item[ItemKind] {
	it := sidebar.Item[ItemKind]{
		Key:      "query:" + q.Path,
		Kind:     ItemKind{Source: SourceQueries, Query: QuerySaved},
		Title:    q.DisplayTitle(),
		Detail:   q.Name,
		Workbook: path.Join(q.Workbook, q.Name), // w: reads workbook and name, as Telescope does
		Modified: q.Modified,
	}
	if labels != nil {
		it.Labels = labels(q.Path)
	}

	return it
}

// CurrentQueryKey is the key of the Current Query group for role i (0
// Destination, 1 Referenced, 2 Temp Tables); the Queries pane owns the group.
func CurrentQueryKey(role int) string { return "tablegroup:" + strconv.Itoa(role) }

// CurrentQueryItems converts the open query's three table groups into sidebar
// items. Each group's title carries its count; its tables are its children,
// as the Queries pane lists them. A group and its status rows never match a
// term themselves.
func CurrentQueryItems(groups [3]TableTreeNode) []sidebar.Item[ItemKind] {
	out := make([]sidebar.Item[ItemKind], 0, len(groups))

	for role, g := range groups {
		it := tableItem(g)
		it.Key = CurrentQueryKey(role)
		it.Unmatched = true
		out = append(out, it)
	}

	return out
}

func tableItem(n TableTreeNode) sidebar.Item[ItemKind] {
	it := sidebar.Item[ItemKind]{
		Key:       "table:" + n.Key,
		Kind:      ItemKind{Source: SourceCurrentQuery, Node: n.Kind},
		Title:     n.Title,
		Detail:    n.Detail,
		Table:     isTable(n.Kind),
		Unmatched: n.Kind == KindPlaceholder || n.Secondary,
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

	for _, c := range n.Children {
		it.Children = append(it.Children, tableItem(c))
	}

	return it
}

// WithDraft adds the open draft to the saved-query items, under its folder rel
// (slash-separated; "" is the library root). Folders the draft will create
// when kept are added too, as draft folders.
func WithDraft(items []sidebar.Item[ItemKind], rel, name, path string) []sidebar.Item[ItemKind] {
	draft := sidebar.Item[ItemKind]{
		Key:   "query:" + path,
		Kind:  ItemKind{Source: SourceQueries, Query: QueryDraft},
		Title: name, Detail: name,
	}

	if rel == "" {
		return append(slices.Clone(items), draft)
	}

	return insertDraft(items, strings.Split(rel, "/"), "", draft)
}

func insertDraft(items []sidebar.Item[ItemKind], parts []string, prefix string, draft sidebar.Item[ItemKind]) []sidebar.Item[ItemKind] {
	rel := parts[0]
	if prefix != "" {
		rel = prefix + "/" + parts[0]
	}

	out := slices.Clone(items)

	for i := range out {
		if out[i].Key != "dir:"+rel {
			continue
		}

		if len(parts) == 1 {
			out[i].Children = append(slices.Clone(out[i].Children), draft)
		} else {
			out[i].Children = insertDraft(out[i].Children, parts[1:], rel, draft)
		}

		return out
	}

	folder := sidebar.Item[ItemKind]{
		Key:   "dir:" + rel,
		Kind:  ItemKind{Source: SourceQueries, Query: QueryDraftFolder},
		Title: parts[0],
	}

	if len(parts) == 1 {
		folder.Children = []sidebar.Item[ItemKind]{draft}
	} else {
		folder.Children = insertDraft(nil, parts[1:], rel, draft)
	}

	return append(out, folder)
}
