package settings

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
	"github.com/paulourio/bqui/internal/store"
)

type folderEntry struct {
	path, label string
}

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

	hasRepo := false
	if anchor := lib.Anchor(); anchor != "" && store.CanonicalPath(anchor) != store.CanonicalPath(lib.Root) {
		add(anchor, "Repo: "+filepath.Base(anchor))
		hasRepo = len(paths) > 0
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

	ancestors := docAncestors(lib.Root, doc)
	for _, a := range ancestors {
		add(a.path, a.label)
	}

	// When truncation cut off part of the active query's ancestor chain, keep
	// those ancestors in top-down order at the tail (preserving "Repo: ..." at
	// slot 0 when maxFolders > 1, or the active leaf folder when maxFolders == 1).
	paths, names = keepActiveAncestors(paths, names, seen, ancestors, hasRepo, maxFolders)

	return paths, names, truncated
}

func keepActiveAncestors(paths, names []string, seen map[string]bool, ancestors []folderEntry, hasRepo bool, maxFolders int) ([]string, []string) {
	if len(ancestors) == 0 || len(paths) == 0 || maxFolders <= 0 {
		return paths, names
	}

	keepStart := 0
	if hasRepo && maxFolders > 1 {
		keepStart = 1
	}

	avail := len(paths) - keepStart
	if avail <= 0 {
		return paths, names
	}

	must := ancestors
	if len(must) > avail {
		must = must[len(must)-avail:]
	}

	mustSet := make(map[string]bool, len(must))
	var missing []folderEntry
	for _, a := range must {
		mustSet[a.path] = true
		if !seen[a.path] {
			missing = append(missing, a)
		}
	}

	if len(missing) == 0 {
		return paths, names
	}

	drop := len(missing)
	for i := len(paths) - 1; i >= keepStart && drop > 0; i-- {
		if !mustSet[paths[i]] {
			paths = append(paths[:i], paths[i+1:]...)
			names = append(names[:i], names[i+1:]...)
			drop--
		}
	}

	for _, a := range missing {
		paths = append(paths, a.path)
		names = append(names, a.label)
	}

	return paths, names
}

func addTreeDirs(dirs []store.DirNode, add func(dir, label string)) {
	for _, d := range dirs {
		add(d.Path, d.RelDir)
		addTreeDirs(d.Dirs, add)
	}
}

// docAncestors returns the folders from root down to doc's folder, when doc is
// inside root.
func docAncestors(root, doc string) []folderEntry {
	if root == "" || doc == "" {
		return nil
	}

	rel, err := filepath.Rel(store.CanonicalPath(root), store.CanonicalPath(filepath.Dir(doc)))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	out := make([]folderEntry, 0, len(parts))
	for i := 1; i <= len(parts); i++ {
		subRel := strings.Join(parts[:i], "/")
		out = append(out, folderEntry{
			path:  filepath.Clean(filepath.Join(root, filepath.FromSlash(subRel))),
			label: subRel,
		})
	}

	return out
}
