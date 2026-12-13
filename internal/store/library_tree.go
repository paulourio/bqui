package store

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/paulourio/bqui/internal/fsbound"
)

// TreeLimits bounds a recursive scan of a library root.
type TreeLimits struct {
	// MaxEntries caps the total directory entries read across the entire scan.
	// Zero or negative uses fsbound.DefaultLimits.MaxEntries (20,000).
	MaxEntries int
	// MaxDepth caps the folder nesting below Root (0 reads only Root's own
	// .sql files; < 0 uses fsbound.DefaultLimits.MaxDepth, 8).
	MaxDepth int
	// MaxFolderEntries caps the entries read from any single folder. Zero or
	// negative uses Library.FolderLimit() (MaxFolderEntries, 5,000).
	MaxFolderEntries int
	// ModTimes populates Query.Modified via DirEntry.Info / os.Stat.
	ModTimes bool
}

// DefaultTreeLimits are the bounds for the sidebar tree and recursive scans.
var DefaultTreeLimits = TreeLimits{
	MaxEntries: fsbound.DefaultLimits.MaxEntries,
	MaxDepth:   fsbound.DefaultLimits.MaxDepth,
	ModTimes:   true,
}

// TreeChild identifies one child in a folder's unified display order: either
// Dirs[Index] (when IsDir is true) or Queries[Index] (when IsDir is false).
type TreeChild struct {
	IsDir bool
	Index int
}

// DirNode is one non-empty directory in a pruned query tree (holding at least
// one .sql query directly or in a kept descendant).
type DirNode struct {
	RelDir    string      // slash-separated path relative to Library.Root (e.g. "a/b")
	Name      string      // single folder segment ("b")
	Path      string      // absolute path on disk
	Dirs      []DirNode   // kept child directories
	Queries   []Query     // direct .sql queries in this directory
	Children  []TreeChild // unified display order (custom order, else Dirs then Queries)
	Truncated bool        // this folder held more than Limit entries
	Limit     int
}

// Tree is one bounded, bottom-up pruned snapshot of a Library's folder tree.
type Tree struct {
	Root          string
	Dirs          []DirNode   // kept top-level directories
	Queries       []Query     // root-level .sql queries (Workbook == "")
	Children      []TreeChild // unified display order at Root
	RootTruncated bool        // Root held more than FolderLimit entries
	FolderLimit   int         // per-folder entry cap applied
	HitEntryLimit bool        // total entries reached EntryBudget
	EntryBudget   int         // total entry budget applied
	SkippedDirs   int         // folders left unread after reaching EntryBudget
	HitDepthLimit bool        // at least one subfolder deeper than MaxDepth was not entered
	MaxDepth      int         // depth cap applied
	Err           error       // first root/folder read error encountered, if any
}

// WalkQueries visits every query in t in display order (depth-first, following
// Children at each level). Returning false stops the walk early.
func (t Tree) WalkQueries(visit func(Query) bool) {
	walkChildrenQueries(t.Dirs, t.Queries, t.Children, visit)
}

func walkChildrenQueries(dirs []DirNode, queries []Query, children []TreeChild, visit func(Query) bool) bool {
	if len(children) == 0 {
		for _, d := range dirs {
			if !walkChildrenQueries(d.Dirs, d.Queries, d.Children, visit) {
				return false
			}
		}

		for _, q := range queries {
			if !visit(q) {
				return false
			}
		}

		return true
	}

	for _, c := range children {
		if c.IsDir {
			d := dirs[c.Index]
			if !walkChildrenQueries(d.Dirs, d.Queries, d.Children, visit) {
				return false
			}
		} else if !visit(queries[c.Index]) {
			return false
		}
	}

	return true
}

// ReadTree scans l.Root recursively within lim, pruning directories that hold
// no queries (files with l's query extensions) directly or in descendants, and applying custom sibling order
// and custom query titles from <anchor>/.bqlang/bqui/tree.json.
func (l *Library) ReadTree(ctx context.Context, lim TreeLimits) Tree {
	budget := lim.MaxEntries
	if budget <= 0 {
		budget = fsbound.DefaultLimits.MaxEntries
	}

	maxDepth := lim.MaxDepth
	if maxDepth < 0 {
		maxDepth = fsbound.DefaultLimits.MaxDepth
	}

	folderLim := lim.MaxFolderEntries
	if folderLim <= 0 {
		folderLim = l.FolderLimit()
	}

	meta, _ := l.AnchorStore().Meta()

	out := Tree{
		Root:        l.Root,
		FolderLimit: folderLim,
		EntryBudget: budget,
		MaxDepth:    maxDepth,
	}

	if ctx.Err() != nil {
		out.Err = ctx.Err()

		return out
	}

	s := treeScanner{
		lib:       l,
		exts:      l.queryExts(),
		ctx:       ctx,
		meta:      meta,
		folderLim: folderLim,
		maxDepth:  maxDepth,
		budget:    budget,
		modTimes:  lim.ModTimes,
		out:       &out,
	}

	entries, truncated, _, err := s.list(l.Root)
	if err != nil {
		out.Err = err

		return out
	}

	out.RootTruncated = truncated
	out.Dirs, out.Queries, out.Children = s.buildLevel(l.Root, "", 0, entries)

	return out
}

// list reads one folder within the per-folder cap and what is left of the
// entry budget, and charges what it read to the budget. truncated reports
// that the folder holds more entries than were read; n is how many could
// be read. A cut made by the budget sets HitEntryLimit.
func (s *treeScanner) list(dir string) (entries []fs.DirEntry, truncated bool, n int, err error) {
	n = min(s.folderLim, max(s.budget-s.used, 0))

	entries, truncated, err = listDir(dir, n)
	if err != nil {
		return nil, false, n, err
	}

	s.used += len(entries)
	if truncated && n < s.folderLim {
		s.out.HitEntryLimit = true
	}

	return entries, truncated, n, nil
}

type treeScanner struct {
	lib       *Library
	exts      []string
	ctx       context.Context
	meta      TreeMeta
	folderLim int
	maxDepth  int
	budget    int
	used      int
	modTimes  bool
	out       *Tree
}

func (s *treeScanner) buildLevel(dirPath, relDir string, depth int, entries []fs.DirEntry) ([]DirNode, []Query, []TreeChild) {
	rawDirs, queries := s.partitionEntries(dirPath, relDir, entries)

	// Order candidate subdirectories before descending so an entry-budget cut
	// keeps the directories that appear earliest in the user's tree order.
	anchorRelDir := s.lib.anchorRelDir(dirPath)
	savedOrder := s.meta.OrderOf(anchorRelDir)
	rawDirs = orderDirNames(rawDirs, savedOrder)

	dirs := s.descendSubdirs(dirPath, relDir, depth, rawDirs)

	return orderSiblings(dirs, queries, savedOrder)
}

func (s *treeScanner) partitionEntries(dirPath, relDir string, entries []fs.DirEntry) (rawDirs []string, queries []Query) {
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if !fsbound.SkipDir(name) {
				rawDirs = append(rawDirs, name)
			}

			continue
		}

		stem, _, ok := cutQueryExt(name, s.exts)
		if !ok {
			continue
		}

		qPath := filepath.Join(dirPath, name)
		info, ok := regularQueryStat(e, s.modTimes)
		if !ok {
			continue
		}

		q := Query{
			Name:     stem,
			Title:    s.lib.titleFromMeta(s.meta, qPath, stem),
			Path:     qPath,
			Workbook: relDir,
		}
		if s.modTimes && info != nil {
			q.Modified = info.ModTime()
		}

		queries = append(queries, q)
	}

	return rawDirs, queries
}

func (s *treeScanner) descendSubdirs(dirPath, relDir string, depth int, rawDirs []string) []DirNode {
	var dirs []DirNode

	for i, dName := range rawDirs {
		if s.ctx.Err() != nil {
			s.out.Err = s.ctx.Err()

			break
		}

		if depth+1 > s.maxDepth {
			s.out.HitDepthLimit = true

			continue
		}

		if s.used >= s.budget {
			// An empty folder leaves nothing out; the first one that
			// holds an entry ends the scan.
			if _, full, _, err := s.list(filepath.Join(dirPath, dName)); err != nil || !full {
				continue
			}

			s.out.HitEntryLimit = true
			s.out.SkippedDirs += len(rawDirs) - i

			break
		}

		if node, ok := s.scanSubdir(dirPath, relDir, dName, depth+1); ok {
			dirs = append(dirs, node)
		}
	}

	return dirs
}

func (s *treeScanner) scanSubdir(dirPath, relDir, dName string, nextDepth int) (DirNode, bool) {
	subPath := filepath.Join(dirPath, dName)
	subRel := joinSlash(relDir, dName)

	subEntries, subTrunc, n, err := s.list(subPath)
	if err != nil {
		// An unreadable or vanished subfolder does not abort the rest of the tree.
		return DirNode{}, false
	}

	subDirs, subQueries, subChildren := s.buildLevel(subPath, subRel, nextDepth, subEntries)
	if len(subDirs) == 0 && len(subQueries) == 0 {
		return DirNode{}, false // bottom-up prune: hide directories without queries
	}

	return DirNode{
		RelDir:    subRel,
		Name:      dName,
		Path:      subPath,
		Dirs:      subDirs,
		Queries:   subQueries,
		Children:  subChildren,
		Truncated: subTrunc,
		Limit:     n,
	}, true
}

// regularQueryStat checks that entry is a regular file. Symbolic links
// are skipped, like fsbound.Walk does for folders: bqui writes the
// library's queries on its own, and a link may point anywhere. FIFOs,
// sockets and devices are skipped too. When wantInfo is false no stat
// syscall is issued.
func regularQueryStat(entry fs.DirEntry, wantInfo bool) (fs.FileInfo, bool) {
	if !entry.Type().IsRegular() {
		return nil, false
	}

	if !wantInfo {
		return nil, true
	}

	info, err := entry.Info()
	if err != nil {
		return nil, true // keep listed even if mtime stat races
	}

	return info, true
}

func orderDirNames(names, savedOrder []string) []string {
	slices.SortFunc(names, compareNames)
	if len(savedOrder) == 0 || len(names) <= 1 {
		return names
	}

	byName := make(map[string]bool, len(names))
	for _, n := range names {
		byName[n] = true
	}

	out := make([]string, 0, len(names))
	placed := make(map[string]bool, len(names))

	for _, n := range savedOrder {
		if byName[n] && !placed[n] {
			placed[n] = true
			out = append(out, n)
		}
	}

	for _, n := range names {
		if !placed[n] {
			out = append(out, n)
		}
	}

	return out
}

// orderSiblings orders kept directories and queries for one folder: entries
// named in savedOrder appear first in that exact (possibly interleaved) order;
// any remaining entries appear afterwards with directories first (by
// compareNames(Name)), then queries (by compareNames(DisplayTitle())).
// The returned dirs and queries slices themselves are sorted in their relative
// display order so Queries[0..8] matches ⌘1–⌘9.
func orderSiblings(dirs []DirNode, queries []Query, savedOrder []string) ([]DirNode, []Query, []TreeChild) {
	slices.SortFunc(dirs, func(a, b DirNode) int { return compareNames(a.Name, b.Name) })
	slices.SortFunc(queries, func(a, b Query) int {
		if c := compareNames(a.DisplayTitle(), b.DisplayTitle()); c != 0 {
			return c
		}

		return compareNames(a.Name, b.Name)
	})

	if len(savedOrder) == 0 {
		return dirs, queries, defaultTreeChildren(len(dirs), len(queries))
	}

	return mergeSavedSiblings(dirs, queries, savedOrder)
}

func defaultTreeChildren(numDirs, numQueries int) []TreeChild {
	children := make([]TreeChild, 0, numDirs+numQueries)
	for i := range numDirs {
		children = append(children, TreeChild{IsDir: true, Index: i})
	}

	for i := range numQueries {
		children = append(children, TreeChild{IsDir: false, Index: i})
	}

	return children
}

func mergeSavedSiblings(dirs []DirNode, queries []Query, savedOrder []string) ([]DirNode, []Query, []TreeChild) {
	dirByName := make(map[string]int, len(dirs))
	for i, d := range dirs {
		dirByName[d.Name] = i
	}

	queryByFile := make(map[string]int, len(queries))
	for i, q := range queries {
		queryByFile[filepath.Base(q.Path)] = i
	}

	usedDir := make([]bool, len(dirs))
	usedQuery := make([]bool, len(queries))

	outDirs := make([]DirNode, 0, len(dirs))
	outQueries := make([]Query, 0, len(queries))
	children := make([]TreeChild, 0, len(dirs)+len(queries))

	addDir := func(di int) {
		usedDir[di] = true
		children = append(children, TreeChild{IsDir: true, Index: len(outDirs)})
		outDirs = append(outDirs, dirs[di])
	}
	addQuery := func(qi int) {
		usedQuery[qi] = true
		children = append(children, TreeChild{IsDir: false, Index: len(outQueries)})
		outQueries = append(outQueries, queries[qi])
	}

	for _, entry := range savedOrder {
		if di, ok := dirByName[entry]; ok && !usedDir[di] {
			addDir(di)
		} else if qi, ok := queryByFile[entry]; ok && !usedQuery[qi] {
			addQuery(qi)
		}
	}

	for i := range dirs {
		if !usedDir[i] {
			addDir(i)
		}
	}

	for i := range queries {
		if !usedQuery[i] {
			addQuery(i)
		}
	}

	return outDirs, outQueries, children
}
