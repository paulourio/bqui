package settings

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

// WorkbookFolders lists the folders of library lib whose settings the
// Workbook tab can edit, with their labels: the repository that encloses
// the library (its .git anchor), the library's folder tree (pruned as the
// sidebar prunes it), its top-level folders, and the folders from the
// library down to the open query doc (none for ""). Each folder appears
// once, the library root never. The list stops at max folders, and
// truncated says when it, or the top-level listing, was cut there.
func WorkbookFolders(lib *store.Library, doc string, maxFolders int) (paths, names []string, truncated bool) {
	seen := map[string]bool{}
	cleanRoot := filepath.Clean(lib.Root)

	add := func(dir, label string) {
		clean := filepath.Clean(dir)
		if clean == cleanRoot || seen[clean] {
			return
		}

		if len(paths) >= maxFolders {
			truncated = true

			return
		}

		seen[clean] = true
		paths = append(paths, clean)
		names = append(names, label)
	}

	if anchor := lib.Anchor(); anchor != "" && store.CanonicalPath(anchor) != store.CanonicalPath(lib.Root) {
		add(anchor, "Repo: "+filepath.Base(anchor))
	}

	tree := lib.ReadTree(context.Background(), store.TreeLimits{
		MaxEntries:       store.DefaultTreeLimits.MaxEntries,
		MaxDepth:         store.DefaultTreeLimits.MaxDepth,
		MaxFolderEntries: lib.FolderLimit(),
	})
	addTreeDirs(tree.Dirs, add)

	if entries, topTrunc, err := fsbound.ReadDir(lib.Root, maxFolders); err == nil {
		truncated = truncated || topTrunc

		for _, e := range entries {
			if e.IsDir() && !fsbound.SkipDir(e.Name()) {
				add(filepath.Join(lib.Root, e.Name()), e.Name())
			}
		}
	}

	addDocAncestors(lib.Root, doc, add)

	return paths, names, truncated
}

func addTreeDirs(dirs []store.DirNode, add func(dir, label string)) {
	for _, d := range dirs {
		add(d.Path, d.RelDir)
		addTreeDirs(d.Dirs, add)
	}
}

// addDocAncestors adds the folders from root down to doc's folder, when
// doc is inside root.
func addDocAncestors(root, doc string, add func(dir, label string)) {
	if doc == "" {
		return
	}

	rel, err := filepath.Rel(root, filepath.Dir(doc))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := 1; i <= len(parts); i++ {
		subRel := strings.Join(parts[:i], "/")
		add(filepath.Join(root, filepath.FromSlash(subRel)), subRel)
	}
}
