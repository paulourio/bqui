package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// anchorOwnerOf returns the UID owning path; tests replace it.
var anchorOwnerOf = func(path string) (uid uint32, ok bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}

	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}

	return st.Uid, true
}

// anchorCurrentUID returns the effective user running bqui; tests replace it.
var anchorCurrentUID = func() uint32 { return uint32(os.Getuid()) }

func anchorOwnedByMe(dir string) bool {
	if uid, ok := anchorOwnerOf(dir); ok {
		return uid == anchorCurrentUID()
	}

	return true
}

// CanonicalDir resolves dir to an absolute, symlink-free directory path.
func CanonicalDir(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("store: empty folder path")
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}

	if !info.IsDir() {
		return "", &os.PathError{Op: "open", Path: resolved, Err: syscall.ENOTDIR}
	}

	return filepath.Clean(resolved), nil
}

// CanonicalPath resolves symlinks on path or on its deepest existing ancestor
// directory (so non-existent target paths under /var -> /private/var on macOS
// still match canonical roots).
func CanonicalPath(path string) string {
	if path == "" {
		return ""
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}

	if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
		return filepath.Clean(resolved)
	}

	// Walk up until an existing ancestor resolves, then re-append the tail.
	var tail []string

	cur := filepath.Clean(abs)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs)
		}

		tail = append(tail, filepath.Base(cur))
		cur = parent

		if resolved, rerr := filepath.EvalSymlinks(cur); rerr == nil {
			out := resolved
			for _, seg := range slices.Backward(tail) {
				out = filepath.Join(out, seg)
			}

			return filepath.Clean(out)
		}
	}
}

var (
	rootsMu         sync.RWMutex
	registeredRoots = map[string]string{} // canonical root -> canonical anchor
)

func registerAnchorRoot(root, anchor string) {
	if root == "" || anchor == "" {
		return
	}

	rootsMu.Lock()
	defer rootsMu.Unlock()

	registeredRoots[root] = anchor
}

func lookupRegisteredAnchor(dir string) (string, bool) {
	rootsMu.RLock()
	defer rootsMu.RUnlock()

	bestRoot := ""
	bestAnchor := ""

	for root, anchor := range registeredRoots {
		if dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)) {
			if len(root) > len(bestRoot) {
				bestRoot = root
				bestAnchor = anchor
			}
		}
	}

	return bestAnchor, bestRoot != ""
}

// GitAnchor walks upward from dir looking for an enclosing .git directory or
// worktree/submodule .git file owned by the current user.
func GitAnchor(dir string) (string, bool) {
	cur := CanonicalPath(dir)
	if cur == "" {
		return "", false
	}

	for {
		gitPath := filepath.Join(cur, ".git")
		if info, err := os.Lstat(gitPath); err == nil && (info.IsDir() || info.Mode().IsRegular()) {
			if anchorOwnedByMe(cur) {
				return cur, true
			}
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}

		cur = parent
	}
}

// MetadataAnchor returns the folder whose .bqlang/bqui/ directory holds
// workspace metadata for root: the enclosing .git repository root when one
// exists and is owned by the current user, else a registered library root
// containing root, else root itself (canonicalized).
func MetadataAnchor(root string) string {
	canon := CanonicalPath(root)
	if canon == "" {
		return ""
	}

	if gitRoot, ok := GitAnchor(canon); ok {
		return gitRoot
	}

	if reg, ok := lookupRegisteredAnchor(canon); ok {
		return reg
	}

	return canon
}

// SameFileOrAbsent reports whether dst either does not exist on disk or is the
// exact same underlying file/inode as src (true on case-insensitive APFS when
// renaming "Revenue.sql" to "revenue.sql").
func SameFileOrAbsent(src, dst string) bool {
	dstInfo, err := os.Stat(dst)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}

	if err != nil {
		return false
	}

	srcInfo, err := os.Stat(src)
	if err != nil {
		return false
	}

	return os.SameFile(srcInfo, dstInfo)
}

// AnchorStore serializes access to <anchor>/.bqlang/bqui/tree.json across all
// Library instances sharing the same canonical metadata anchor, caching parsed
// TreeMeta by mtime and size.
type AnchorStore struct {
	Anchor string

	mu      sync.Mutex
	refs    int
	loaded  bool
	modTime time.Time
	size    int64
	meta    TreeMeta
}

var (
	anchorsMu sync.Mutex
	anchors   = map[string]*AnchorStore{}
)

// AcquireAnchor returns the shared AnchorStore for anchor (canonicalized),
// incrementing its reference count.
func AcquireAnchor(anchor string) *AnchorStore {
	canon := CanonicalPath(anchor)

	anchorsMu.Lock()
	defer anchorsMu.Unlock()

	if a, ok := anchors[canon]; ok {
		a.refs++

		return a
	}

	a := &AnchorStore{Anchor: canon, refs: 1}
	anchors[canon] = a

	return a
}

// Release decrements the store's reference count, dropping it from the shared
// table when no callers remain.
func (a *AnchorStore) Release() {
	if a == nil {
		return
	}

	anchorsMu.Lock()
	defer anchorsMu.Unlock()

	a.refs--
	if a.refs <= 0 {
		delete(anchors, a.Anchor)
	}
}

// TreePath returns <anchor>/.bqlang/bqui/tree.json.
func (a *AnchorStore) TreePath() string {
	return TreeMetaPath(a.Anchor)
}

// RelPath returns absPath as a slash-separated path relative to a.Anchor, or
// false when absPath lies outside a.Anchor. The anchor itself yields "".
func (a *AnchorStore) RelPath(absPath string) (string, bool) {
	if a == nil || a.Anchor == "" || absPath == "" {
		return "", false
	}

	canon := CanonicalPath(absPath)
	rel, err := filepath.Rel(a.Anchor, canon)
	if err != nil {
		return "", false
	}

	if rel == "." {
		return "", true
	}

	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return filepath.ToSlash(rel), true
}

// Meta returns a snapshot copy of <anchor>/.bqlang/bqui/tree.json, rereading
// disk only when the file's modification time or size changes. A missing file
// returns an empty TreeMeta and nil error.
func (a *AnchorStore) Meta() (TreeMeta, error) {
	if a == nil || a.Anchor == "" {
		return TreeMeta{}, nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	m, err := a.loadLocked()

	return m.Clone(), err
}

func (a *AnchorStore) loadLocked() (TreeMeta, error) {
	p := a.TreePath()
	info, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		a.loaded, a.modTime, a.size, a.meta = true, time.Time{}, 0, TreeMeta{}

		return a.meta, nil
	}

	if err != nil {
		return TreeMeta{}, err
	}

	if a.loaded && info.ModTime().Equal(a.modTime) && info.Size() == a.size {
		return a.meta, nil
	}

	m, _, err := ReadTreeMeta(a.Anchor)
	if err != nil {
		return TreeMeta{}, err
	}

	a.loaded = true
	a.modTime = info.ModTime()
	a.size = info.Size()
	a.meta = m

	return a.meta, nil
}

// Update runs fn under the anchor lock against a mutable copy of TreeMeta and
// writes <anchor>/.bqlang/bqui/tree.json atomically when changed is true.
// When the resulting TreeMeta is empty, tree.json is removed instead of
// leaving an empty metadata file behind.
func (a *AnchorStore) Update(fn func(m *TreeMeta) (changed bool, err error)) error {
	if a == nil || a.Anchor == "" {
		return nil
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	cur, err := a.loadLocked()
	if err != nil {
		return err
	}

	next := cur.Clone()
	changed, err := fn(&next)
	if err != nil || !changed {
		return err
	}

	if err = WriteTreeMeta(a.Anchor, next); err != nil {
		return err
	}

	if next.IsEmpty() {
		a.loaded, a.modTime, a.size, a.meta = true, time.Time{}, 0, TreeMeta{}

		return nil
	}

	if info, statErr := os.Stat(a.TreePath()); statErr == nil {
		a.loaded = true
		a.modTime = info.ModTime()
		a.size = info.Size()
	} else {
		a.loaded = false
	}

	a.meta = next

	return nil
}

// Invalidate drops the cached TreeMeta so the next Meta call stats/reads disk.
func (a *AnchorStore) Invalidate() {
	if a == nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.loaded = false
}
