package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

// A Library is a root folder holding queries (files with one of its query
// extensions, .sql and .bql by default) directly and in
// nested subfolders (workbooks). Disk is the source of truth, so the tree can
// be edited in Finder or kept in git; workspace metadata (custom ordering,
// custom display titles, column styles and chart picks) lives under
// <anchor>/.bqlang/bqui/ where <anchor> is the enclosing .git repository root
// or the library root itself.
//
// Every window on a folder shares one *Library; it must not be copied.
type Library struct {
	Name string
	Root string
	// Managed is true for named libraries under ~/Documents/bqui/libraries
	// (OpenLibrary), where an empty library auto-creates its first dated
	// workbook and query; false for arbitrary folders opened via OpenFolder.
	Managed bool

	anchorOnce sync.Once
	anchor     *AnchorStore

	mu    sync.Mutex
	cache listingCache // CachedQueries

	// folderLimit lowers MaxFolderEntries for this library when above 0
	// (SetFolderLimit).
	folderLimit atomic.Int64

	// exts, when set, replaces defaultQueryExts (SetQueryExts).
	exts atomic.Pointer[[]string]
}

// Workbook is a folder of queries inside a Library. Name is its slash-separated
// path relative to Library.Root (e.g. "finance" or "analytics/finance").
type Workbook struct {
	Name string
	Path string
}

// LeafName returns the final path segment of w.Name ("finance" for
// "analytics/finance").
func (w Workbook) LeafName() string {
	if _, leaf, ok := strings.CutLast(w.Name, "/"); ok {
		return leaf
	}

	return w.Name
}

// Query is one query file. Name is the file name on disk without its query
// extension; Title is its custom display name when set in
// .bqlang/bqui/tree.json (empty or equal to Name otherwise). Workbook is the
// slash-separated folder relative to Library.Root ("" for files directly in
// Root).
type Query struct {
	Name     string
	Title    string
	Path     string
	Workbook string
	Modified time.Time
}

// DisplayTitle returns the query's custom display title when present, else its
// filename stem Name.
func (q Query) DisplayTitle() string {
	if q.Title != "" {
		return q.Title
	}

	return q.Name
}

// DefaultLibrary is used when no --library is given.
const DefaultLibrary = "default"

// Errors.
var (
	ErrBadName = errors.New("store: names cannot be empty, start with a dot, or contain a slash or colon")
	ErrExists  = errors.New("store: an item with that name already exists")
)

const (
	untitled       = "Untitled"
	workbookPrefix = "workbook-"
	importedName   = "imported"
)

// DefaultLibrariesDir is ~/Documents/bqui/libraries.
func DefaultLibrariesDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("store: %w", err)
	}

	return filepath.Join(home, "Documents", appDir, "libraries"), nil
}

// OpenLibrary opens (creating) librariesDir/name as a managed library.
func OpenLibrary(librariesDir, name string) (*Library, error) {
	if err := ValidFolderSegment(name); err != nil {
		return nil, err
	}

	dir := filepath.Join(librariesDir, name)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}

	canon, err := CanonicalDir(dir)
	if err != nil {
		canon = filepath.Clean(dir)
	}

	l := &Library{Name: name, Root: canon, Managed: true}
	l.AnchorStore()

	return l, nil
}

// OpenFolder opens an existing directory at dir without creating files in it.
func OpenFolder(dir string) (*Library, error) {
	canon, err := CanonicalDir(dir)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}

	name := filepath.Base(canon)
	if name == "" || name == string(filepath.Separator) || name == "." {
		name = canon
	}

	l := &Library{Name: name, Root: canon, Managed: false}
	l.AnchorStore()

	return l, nil
}

// AnchorStore returns the shared metadata AnchorStore for l, initializing it on
// first call (safe even when a test constructs &Library{Root: ...} directly).
func (l *Library) AnchorStore() *AnchorStore {
	l.anchorOnce.Do(func() {
		if l.Root == "" {
			return
		}

		canonRoot := CanonicalPath(l.Root)
		anchor := MetadataAnchor(canonRoot)
		l.anchor = AcquireAnchor(anchor)
		registerAnchorRoot(canonRoot, l.anchor.Anchor)
	})

	return l.anchor
}

// Anchor returns the canonical metadata anchor folder for l ("" when unset).
func (l *Library) Anchor() string {
	if a := l.AnchorStore(); a != nil {
		return a.Anchor
	}

	return ""
}

// Close releases the library's shared AnchorStore reference.
func (l *Library) Close() {
	if l == nil {
		return
	}

	if l.anchor != nil {
		l.anchor.Release()
	}
}

func (l *Library) anchorRelFile(absPath string) (string, bool) {
	a := l.AnchorStore()
	if a == nil {
		return "", false
	}

	return a.RelPath(absPath)
}

func (l *Library) anchorRelDir(absDir string) string {
	a := l.AnchorStore()
	if a == nil {
		return ""
	}

	rel, ok := a.RelPath(absDir)
	if !ok {
		return ""
	}

	return rel
}

func (l *Library) titleFromMeta(m TreeMeta, absPath, stem string) string {
	if len(m.Titles) == 0 {
		return ""
	}

	if rel, ok := l.anchorRelFile(absPath); ok {
		if t := m.TitleOf(rel); t != "" && t != stem {
			return t
		}
	}

	return ""
}

func (l *Library) customTitle(absPath, stem string) string {
	a := l.AnchorStore()
	if a == nil {
		return ""
	}

	m, err := a.Meta()
	if err != nil {
		return ""
	}

	return l.titleFromMeta(m, absPath, stem)
}

// ValidName checks a single file or folder segment typed by the user.
func ValidName(name string) error {
	if name == "" || strings.TrimSpace(name) != name || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/:\\\x00") {
		return ErrBadName
	}

	return nil
}

// ValidFolderSegment checks a single folder name segment, rejecting hidden and
// skipped dependency/build folder names (which the tree walker hides).
func ValidFolderSegment(name string) error {
	if err := ValidName(name); err != nil {
		return err
	}

	if fsbound.SkipDir(name) {
		return ErrBadName
	}

	return nil
}

// ValidRelDir validates a slash-separated folder path relative to Library.Root.
// "" is valid and refers to Library.Root itself.
func ValidRelDir(rel string) error {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return nil
	}

	return ValidNewRelDir(rel)
}

// ValidNewRelDir validates a non-empty slash-separated relative folder path
// (such as "finance" or "analytics/finance/q4") within fsbound.DefaultLimits.MaxDepth.
func ValidNewRelDir(rel string) error {
	if rel == "" || strings.TrimSpace(rel) != rel || strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return ErrBadName
	}

	parts := strings.Split(rel, "/")
	if len(parts) > fsbound.DefaultLimits.MaxDepth {
		return ErrBadName
	}

	for _, p := range parts {
		if err := ValidFolderSegment(p); err != nil {
			return err
		}
	}

	return nil
}

// MaxFolderEntries is the most directory entries one listing reads. All
// entries count, not only workbooks or query files, because the bound is on
// the folder I/O. It is far above a hand-made workbook and keeps one
// listing in the low milliseconds.
const MaxFolderEntries = 5_000

// listDir reads a folder for Workbooks and Queries (a test hook).
var listDir = fsbound.ReadDir

// FolderLimit is the most directory entries one listing of this library
// reads: MaxFolderEntries unless SetFolderLimit lowered it.
func (l *Library) FolderLimit() int {
	if n := l.folderLimit.Load(); n > 0 {
		return int(n)
	}

	return MaxFolderEntries
}

// SetFolderLimit makes listings read at most n entries, n between 1 and
// MaxFolderEntries; any other n restores MaxFolderEntries. Tests use it to
// cross the bound with a few files instead of thousands.
func (l *Library) SetFolderLimit(n int) {
	if n < 1 || n > MaxFolderEntries {
		n = 0
	}

	l.folderLimit.Store(int64(n))
}

// Workbooks lists the non-skipped top-level folders of l.Root by name. For the
// full recursive pruned tree, call ReadTree.
func (l *Library) Workbooks() (wbs []Workbook, truncated bool, err error) {
	entries, truncated, err := listDir(l.Root, l.FolderLimit())
	if err != nil {
		return nil, false, fmt.Errorf("store: %w", err)
	}

	for _, e := range entries {
		if e.IsDir() && !fsbound.SkipDir(e.Name()) {
			wbs = append(wbs, Workbook{Name: e.Name(), Path: filepath.Join(l.Root, e.Name())})
		}
	}

	slices.SortFunc(wbs, func(a, b Workbook) int { return compareNames(a.Name, b.Name) })

	return wbs, truncated, nil
}

// A Listing is one read of a folder inside the library.
type Listing struct {
	Queries []Query // in display order (custom order, else by DisplayTitle)
	// Truncated reports that the folder holds more than Limit entries;
	// the kept ones are then the first the system returned (disk order,
	// not name order), sorted afterwards.
	Truncated bool
	// Limit is the bound the listing applied (Library.FolderLimit).
	Limit int
	// Entries counts the directory entries read, of every kind: the I/O
	// the listing cost, for callers that budget several listings.
	Entries int
}

// Queries lists a folder's direct queries ("" for l.Root, or a relative path
// such as "analytics/finance") in display order.
func (l *Library) Queries(workbook string) (qs []Query, truncated bool, err error) {
	ls, err := l.List(workbook)

	return ls.Queries, ls.Truncated, err
}

// List reads a folder's direct queries, with what the read cost and each
// query's modification time and custom display title.
func (l *Library) List(workbook string) (Listing, error) {
	return l.list(workbook, true)
}

func (l *Library) dirOf(relDir string) string {
	relDir = cleanSlashRel(relDir)
	if relDir == "" {
		return l.Root
	}

	return filepath.Join(l.Root, filepath.FromSlash(relDir))
}

// list reads a folder; modTimes fills Query.Modified, one lstat per query.
func (l *Library) list(workbook string, modTimes bool) (Listing, error) {
	if err := ValidRelDir(workbook); err != nil {
		return Listing{}, err
	}

	relDir := cleanSlashRel(strings.TrimSpace(workbook))
	dir := l.dirOf(relDir)

	limit := l.FolderLimit()

	entries, truncated, err := listDir(dir, limit)
	if err != nil {
		return Listing{}, fmt.Errorf("store: %w", err)
	}

	meta, _ := l.AnchorStore().Meta()

	ls := Listing{Truncated: truncated, Limit: limit, Entries: len(entries)}

	exts := l.queryExts()

	for _, e := range entries {
		name, _, ok := cutQueryExt(e.Name(), exts)
		if e.IsDir() || !ok {
			continue
		}

		qPath := filepath.Join(dir, e.Name())
		info, reg := regularQueryStat(e, modTimes)
		if !reg {
			continue
		}

		q := Query{
			Name:     name,
			Title:    l.titleFromMeta(meta, qPath, name),
			Path:     qPath,
			Workbook: relDir,
		}
		if modTimes && info != nil {
			q.Modified = info.ModTime()
		}

		ls.Queries = append(ls.Queries, q)
	}

	savedOrder := meta.OrderOf(l.anchorRelDir(dir))
	_, ls.Queries, _ = orderSiblings(nil, ls.Queries, savedOrder)

	return ls, nil
}

// compareNames orders case-insensitively with numbers in numeric order
// (Untitled-2 before Untitled-10).
func compareNames(a, b string) int {
	ap, an := splitNumber(strings.ToLower(a))
	bp, bn := splitNumber(strings.ToLower(b))

	if c := strings.Compare(ap, bp); c != 0 || an == bn {
		if c != 0 {
			return c
		}

		return strings.Compare(a, b)
	}

	if an < bn {
		return -1
	}

	return 1
}

func splitNumber(s string) (string, int) {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}

	n := 0
	for _, c := range s[i:] {
		n = n*10 + int(c-'0')
	}

	return s[:i], n
}

// uniqueName returns base, or base-2, base-3, … that does not exist.
func uniqueName(exists func(string) bool, base string) string {
	if !exists(base) {
		return base
	}

	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d", base, i); !exists(n) {
			return n
		}
	}
}

func pathExists(p string) bool {
	_, err := os.Stat(p)

	return err == nil
}

func joinSlash(parent, leaf string) string {
	parent = cleanSlashRel(parent)
	if parent == "" {
		return leaf
	}

	return parent + "/" + leaf
}

// FreeWorkbookName is the name CreateWorkbook("", now) would give a new
// dated folder at Root now. It creates nothing.
func (l *Library) FreeWorkbookName(now time.Time) string {
	return uniqueName(func(n string) bool { return pathExists(filepath.Join(l.Root, n)) }, workbookPrefix+now.Format(time.DateOnly))
}

// WorkbookExists reports whether the library holds an existing folder at relDir
// ("" checks l.Root itself).
func (l *Library) WorkbookExists(relDir string) bool {
	relDir = cleanSlashRel(relDir)
	if relDir != "" && ValidNewRelDir(relDir) != nil {
		return false
	}

	fi, err := os.Stat(l.dirOf(relDir))

	return err == nil && fi.IsDir()
}

// FreeUntitledName is the name CreateQuery would give a new Untitled-N query in
// workbook ("" for Root) now. It creates nothing.
func (l *Library) FreeUntitledName(workbook string) string {
	if err := ValidRelDir(workbook); err != nil {
		return untitled + "-1"
	}

	return freeUntitled(l.dirOf(cleanSlashRel(workbook)), l.queryExts())
}

func freeUntitled(dir string, exts []string) string {
	for i := 1; ; i++ {
		if n := fmt.Sprintf("%s-%d", untitled, i); !nameTaken(dir, n, exts) {
			return n
		}
	}
}

// FreeQueryName is the filename stem CreateNamedQuery would give a query with
// rawTitle in workbook now: stem, or stem-2, -3, … when taken. It creates nothing.
func (l *Library) FreeQueryName(workbook, rawTitle string) (string, error) {
	_, stem, _, err := l.sanitizeStem(rawTitle)
	if err != nil {
		return "", err
	}

	if err := ValidRelDir(workbook); err != nil {
		return "", err
	}

	dir := l.dirOf(workbook)

	exts := l.queryExts()

	return uniqueName(func(n string) bool { return nameTaken(dir, n, exts) }, stem), nil
}

// CreateDir creates a folder at relDir (single-segment or nested, such as
// "analytics/finance/q4") inside l.Root; ErrExists if the target folder already
// exists.
func (l *Library) CreateDir(relDir string) (Workbook, error) {
	defer l.Invalidate()

	if err := ValidNewRelDir(relDir); err != nil {
		return Workbook{}, err
	}

	relDir = cleanSlashRel(relDir)
	p := l.dirOf(relDir)
	if pathExists(p) {
		return Workbook{}, ErrExists
	}

	if err := os.MkdirAll(p, dirPerm); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	return Workbook{Name: relDir, Path: p}, nil
}

// CreateWorkbook makes a folder (single-segment or nested); an empty name uses
// workbook-YYYY-MM-DD at Root, and leaf collisions add -2, -3, ….
func (l *Library) CreateWorkbook(name string, now time.Time) (Workbook, error) {
	defer l.Invalidate()

	if name == "" {
		name = workbookPrefix + now.Format(time.DateOnly)
	} else if err := ValidNewRelDir(name); err != nil {
		return Workbook{}, err
	}

	name = cleanSlashRel(name)

	parentRel, leaf := splitSlashDir(name)
	parentDir := l.dirOf(parentRel)

	leaf = uniqueName(func(n string) bool { return pathExists(filepath.Join(parentDir, n)) }, leaf)
	rel := joinSlash(parentRel, leaf)
	w := Workbook{Name: rel, Path: l.dirOf(rel)}

	if err := os.MkdirAll(w.Path, dirPerm); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	return w, nil
}

// CreateQuery adds Untitled-N (the lowest free N, with the first query
// extension) with text in workbook
// ("" for Root), written as plain SQL without a bqui header. Text over
// MaxNewQueryTextBytes fails wrapping fsbound.ErrTooLarge and writes nothing.
func (l *Library) CreateQuery(workbook, text string) (Query, error) {
	defer l.Invalidate()

	if err := ValidRelDir(workbook); err != nil {
		return Query{}, err
	}

	if len(text) > MaxNewQueryTextBytes {
		return Query{}, fmt.Errorf("store: the query file would be over the %d MiB limit: %w", MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	relDir := cleanSlashRel(workbook)
	dir := l.dirOf(relDir)

	exts := l.queryExts()
	name := freeUntitled(dir, exts)

	q := Query{Name: name, Path: filepath.Join(dir, name+exts[0]), Workbook: relDir}

	b, err := encodeQuery(SavedQuery{Path: q.Path}, text, l.queryExts())
	if err != nil {
		return Query{}, err
	}

	if len(b) > MaxQueryBytes {
		return Query{}, fmt.Errorf("store: the query file would be over the %d MiB limit: %w", MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	if err := writeQueryFile(q.Path, b); err != nil {
		return Query{}, err
	}

	return q, nil
}

// MaxNewQueryTextBytes is the most SQL CreateNamedQuery takes: a new
// query's file (an optional ID header, the SQL and a closing newline) then
// stays within MaxQueryBytes, so the query can always be opened.
var MaxNewQueryTextBytes = func() int {
	b, err := encodeQuery(SavedQuery{ID: NewID()}, "", nil)
	if err != nil {
		panic(err) // a fixed header always encodes
	}

	return MaxQueryBytes - len(b)
}()

// CreateNamedQuery adds a query named rawTitle (sanitizing invalid path
// characters for the filename and storing rawTitle in tree.json when needed),
// written as plain SQL without a bqui header.
func (l *Library) CreateNamedQuery(workbook, rawTitle, text string) (Query, error) {
	return l.createNamedQuery(workbook, rawTitle, "", text, false)
}

// CreateNamedQueryID is CreateNamedQuery with an optional explicit header ID
// (when id is "", no /* bqui */ header is written to the query file).
func (l *Library) CreateNamedQueryID(workbook, rawTitle, id, text string) (Query, error) {
	return l.createNamedQuery(workbook, rawTitle, id, text, false)
}

// CreateExactQuery adds a query named rawTitle in workbook ("" for Root), using
// the same naming and custom-title rules as MoveQuery: blank names fail with
// ErrBadName, and an existing query with the same filename stem (or custom
// display title) in workbook fails with ErrExists instead of appending -2.
func (l *Library) CreateExactQuery(workbook, rawTitle, text string) (Query, error) {
	return l.createNamedQuery(workbook, rawTitle, "", text, true)
}

func (l *Library) createNamedQuery(workbook, rawTitle, id, text string, exact bool) (Query, error) {
	defer l.Invalidate()

	title, stem, custom, err := l.sanitizeStem(rawTitle)
	if err != nil {
		return Query{}, err
	}

	if err = ValidRelDir(workbook); err != nil {
		return Query{}, err
	}

	if len(text) > MaxNewQueryTextBytes {
		return Query{}, fmt.Errorf("store: the query file would be over the %d MiB limit: %w", MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	relDir := cleanSlashRel(workbook)
	dir := l.dirOf(relDir)
	exts := l.queryExts()

	stem, err = l.resolveCreateStem(relDir, dir, title, stem, custom, exact, exts)
	if err != nil {
		return Query{}, err
	}

	q := Query{Name: stem, Path: filepath.Join(dir, stem+exts[0]), Workbook: relDir}
	if custom {
		q.Title = title
	}

	b, err := encodeQuery(SavedQuery{Path: q.Path, ID: id}, text, l.queryExts())
	if err != nil {
		return Query{}, err
	}

	if len(b) > MaxQueryBytes {
		return Query{}, fmt.Errorf("store: the query file would be over the %d MiB limit: %w", MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	if err = writeQueryFile(q.Path, b); err != nil {
		return Query{}, err
	}

	if custom {
		if relFile, ok := l.anchorRelFile(q.Path); ok {
			_ = l.AnchorStore().Update(func(m *TreeMeta) (bool, error) {
				return m.SetTitle(relFile, title, stem), nil
			})
		}
	}

	return q, nil
}

func (l *Library) resolveCreateStem(relDir, dir, title, stem string, custom, exact bool, exts []string) (string, error) {
	taken := func(n string) bool { return nameTaken(dir, n, exts) }
	if !exact {
		return uniqueName(taken, stem), nil
	}

	if !custom {
		if taken(stem) {
			return "", ErrExists
		}

		return stem, nil
	}

	if l.displayTitleTakenExcept(relDir, title, "") {
		return "", ErrExists
	}

	if taken(stem) {
		stem = uniqueName(taken, stem)
	}

	return stem, nil
}

// RenameWorkbook renames a folder's leaf segment within its parent folder.
func (l *Library) RenameWorkbook(oldRel, newLeaf string) (Workbook, error) {
	return l.RenameDir(oldRel, newLeaf)
}

// RenameDir renames the leaf segment of oldRel to newLeaf within oldRel's
// parent folder, moving any .bqlang/bqui/ metadata with it. Case-only renames
// on case-insensitive APFS ("Finance" -> "finance") succeed cleanly.
func (l *Library) RenameDir(oldRel, newLeaf string) (Workbook, error) {
	defer l.Invalidate()

	oldRel = cleanSlashRel(oldRel)
	if err := ValidNewRelDir(oldRel); err != nil {
		return Workbook{}, err
	}

	if err := ValidFolderSegment(newLeaf); err != nil {
		return Workbook{}, err
	}

	parentRel, _ := splitSlashDir(oldRel)
	newRel := joinSlash(parentRel, newLeaf)
	fromPath := l.dirOf(oldRel)
	toPath := l.dirOf(newRel)

	if oldRel == newRel {
		return Workbook{Name: newRel, Path: toPath}, nil
	}

	if !SameFileOrAbsent(fromPath, toPath) {
		return Workbook{}, ErrExists
	}

	fromAnchorRel := l.anchorRelDir(fromPath)

	if err := os.Rename(fromPath, toPath); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	toAnchorRel := l.anchorRelDir(toPath)
	if a := l.AnchorStore(); a != nil {
		if err := moveSidecarDir(a.Anchor, fromAnchorRel, toAnchorRel); err != nil {
			if berr := os.Rename(toPath, fromPath); berr != nil {
				return Workbook{}, fmt.Errorf("%w; the folder stays at %s: %w", err, toPath, berr)
			}

			return Workbook{}, err
		}

		_ = a.Update(func(m *TreeMeta) (bool, error) {
			return m.MoveEntry(fromAnchorRel, toAnchorRel, true), nil
		})
	}

	return Workbook{Name: newRel, Path: toPath}, nil
}

// MoveDir moves the folder at oldRel under targetParentRel ("" moves to Root),
// keeping its leaf name and moving its .bqlang/bqui/ metadata with it. Moving a
// folder into itself or one of its own descendants returns ErrBadName; a target
// name collision returns ErrExists.
func (l *Library) MoveDir(oldRel, targetParentRel string) (Workbook, error) {
	defer l.Invalidate()

	oldRel = cleanSlashRel(oldRel)
	targetParentRel = cleanSlashRel(targetParentRel)

	if err := ValidNewRelDir(oldRel); err != nil {
		return Workbook{}, err
	}

	if err := ValidRelDir(targetParentRel); err != nil {
		return Workbook{}, err
	}

	if targetParentRel == oldRel || strings.HasPrefix(targetParentRel, oldRel+"/") {
		return Workbook{}, ErrBadName
	}

	_, leaf := splitSlashDir(oldRel)
	newRel := joinSlash(targetParentRel, leaf)
	fromPath := l.dirOf(oldRel)
	toPath := l.dirOf(newRel)

	if newRel == oldRel {
		return Workbook{Name: newRel, Path: toPath}, nil
	}

	if pathExists(toPath) {
		return Workbook{}, ErrExists
	}

	fromAnchorRel := l.anchorRelDir(fromPath)

	if err := os.MkdirAll(filepath.Dir(toPath), dirPerm); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	if err := os.Rename(fromPath, toPath); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	toAnchorRel := l.anchorRelDir(toPath)
	if a := l.AnchorStore(); a != nil {
		if err := moveSidecarDir(a.Anchor, fromAnchorRel, toAnchorRel); err != nil {
			if berr := os.Rename(toPath, fromPath); berr != nil {
				return Workbook{}, fmt.Errorf("%w; the folder stays at %s: %w", err, toPath, berr)
			}

			return Workbook{}, err
		}

		_ = a.Update(func(m *TreeMeta) (bool, error) {
			return m.MoveEntry(fromAnchorRel, toAnchorRel, true), nil
		})
	}

	return Workbook{Name: newRel, Path: toPath}, nil
}

// Reorder saves the custom child display order for relDir ("" for Root) in
// <anchor>/.bqlang/bqui/tree.json. Entries are on-disk child names (folder
// names and query file names such as "<stem>.sql").
func (l *Library) Reorder(relDir string, orderedDiskNames []string) error {
	defer l.Invalidate()

	if err := ValidRelDir(relDir); err != nil {
		return err
	}

	a := l.AnchorStore()
	if a == nil {
		return nil
	}

	anchorRel := l.anchorRelDir(l.dirOf(relDir))

	return a.Update(func(m *TreeMeta) (bool, error) {
		return m.SetOrder(anchorRel, orderedDiskNames), nil
	})
}

// HasOrder reports whether relDir ("" for Root) has a saved custom child order,
// which Reorder(relDir, nil) clears.
func (l *Library) HasOrder(relDir string) bool {
	if ValidRelDir(relDir) != nil {
		return false
	}

	a := l.AnchorStore()
	if a == nil {
		return false
	}

	m, err := a.Meta()
	if err != nil {
		return false
	}

	return len(m.OrderOf(l.anchorRelDir(l.dirOf(relDir)))) > 0
}

// ForgetMeta removes any custom title and custom order entry for path (a query
// file or folder) from <anchor>/.bqlang/bqui/tree.json after path is trashed.
func (l *Library) ForgetMeta(absPath string, isDir bool) {
	defer l.Invalidate()

	a := l.AnchorStore()
	if a == nil {
		return
	}

	rel, ok := a.RelPath(absPath)
	if !ok || rel == "" {
		return
	}

	_ = a.Update(func(m *TreeMeta) (bool, error) {
		return m.RemoveEntry(rel, isDir), nil
	})
}

// MoveQuery renames a query (supporting custom display titles with invalid path
// characters sanitized for the filename) and/or moves it to another folder
// ("" for Root), moving its sidecar and tree.json metadata with it.
func (l *Library) MoveQuery(q Query, workbook, rawTitle string) (Query, error) {
	defer l.Invalidate()

	// Only the library's own files move: not a file outside Root, nor
	// one reached through a symbolic link. (The extension is not checked:
	// a query keeps moving after its extension leaves the list.)
	if !l.contains(q.Path) {
		return Query{}, ErrBadName
	}

	to, title, err := l.resolveMovedQuery(q, workbook, rawTitle)
	if err != nil {
		return Query{}, err
	}

	fromAnchorRel, hasFromRel := l.anchorRelFile(q.Path)

	if to.Path != q.Path {
		if err = renameQueryWithSidecar(q.Path, to.Path); err != nil {
			return Query{}, err
		}
	}

	l.syncMovedQueryMeta(fromAnchorRel, hasFromRel, to, title)

	return to, nil
}

func (l *Library) resolveMovedQuery(q Query, workbook, rawTitle string) (to Query, title string, err error) {
	title, stem, custom, err := l.sanitizeStem(rawTitle)
	if err != nil {
		return Query{}, "", err
	}

	if err = ValidRelDir(workbook); err != nil {
		return Query{}, "", err
	}

	relDir := cleanSlashRel(workbook)
	targetDir := l.dirOf(relDir)
	exts, ext := l.queryExts(), l.queryExtOf(q.Path)

	if !slices.Contains(exts, ext) {
		exts = append(slices.Clone(exts), ext)
	}

	if !custom {
		if nameTakenExcept(targetDir, stem, exts, q.Path) {
			return Query{}, "", ErrExists
		}
	} else {
		if l.displayTitleTakenExcept(relDir, title, q.Path) {
			return Query{}, "", ErrExists
		}

		// Disambiguate sanitized stem collisions against OTHER files while
		// keeping q's own stem when only its custom title changed.
		if nameTakenExcept(targetDir, stem, exts, q.Path) {
			stem = uniqueName(func(n string) bool { return nameTakenExcept(targetDir, n, exts, q.Path) }, stem)
		}
	}

	to = Query{Name: stem, Workbook: relDir, Path: filepath.Join(targetDir, stem+ext)}
	if custom {
		to.Title = title
	}

	return to, title, nil
}

func renameQueryWithSidecar(fromPath, toPath string) error {
	if err := os.MkdirAll(filepath.Dir(toPath), dirPerm); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	if err := os.Rename(fromPath, toPath); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	// The sidecar goes with the query; when it cannot, the query goes back, so
	// neither is left without the other.
	if err := moveSidecar(fromPath, toPath); err != nil {
		if berr := os.Rename(toPath, fromPath); berr != nil {
			return fmt.Errorf("%w; the query stays at %s: %w", err, toPath, berr)
		}

		return err
	}

	return nil
}

func (l *Library) syncMovedQueryMeta(fromAnchorRel string, hasFromRel bool, to Query, title string) {
	a := l.AnchorStore()
	if a == nil {
		return
	}

	toAnchorRel, hasToRel := a.RelPath(to.Path)
	if !hasFromRel && !hasToRel {
		return
	}

	_ = a.Update(func(m *TreeMeta) (bool, error) {
		changed := false
		if hasFromRel && hasToRel && fromAnchorRel != toAnchorRel {
			changed = m.MoveEntry(fromAnchorRel, toAnchorRel, false) || changed
		}

		if hasToRel {
			changed = m.SetTitle(toAnchorRel, title, to.Name) || changed
		}

		return changed, nil
	})
}

func (l *Library) displayTitleTakenExcept(relDir, title, exceptPath string) bool {
	ls, err := l.list(relDir, false)
	if err != nil {
		return false
	}

	exceptCanon := ""
	if exceptPath != "" {
		exceptCanon = CanonicalPath(exceptPath)
	}

	for _, existing := range ls.Queries {
		if exceptCanon != "" && CanonicalPath(existing.Path) == exceptCanon {
			continue
		}

		if existing.DisplayTitle() == title {
			return true
		}
	}

	return false
}

// DuplicateQuery copies a query as "<name> copy" (and "<title> copy" when
// custom-titled), with its sidecar.
func (l *Library) DuplicateQuery(q Query) (Query, error) {
	defer l.Invalidate()

	if err := l.validateDuplicateSource(q); err != nil {
		return Query{}, err
	}

	meta, body, err := l.ReadQuery(q.Path)
	if err != nil {
		return Query{}, err
	}

	dir := l.dirOf(q.Workbook)
	exts, ext := l.queryExts(), l.queryExtOf(q.Path)
	baseStem := boundedCopyStem(q.Name, ext)
	name := uniqueName(func(n string) bool { return nameTaken(dir, n, exts) }, baseStem)

	// Preserve a legacy header ID style only when the source file itself had an
	// embedded header ID; plain files duplicate as plain files.
	newID := ""
	if meta.ID != "" {
		newID = NewID()
	}

	meta.Path, meta.ID, meta.Title = filepath.Join(dir, name+ext), newID, ""

	// The sidecar first: a failed copy leaves no query behind.
	if err := copySidecar(q.Path, meta.Path); err != nil {
		return Query{}, err
	}

	if err := l.WriteQuery(meta, body); err != nil {
		_ = os.Remove(SidecarPath(meta.Path))

		return Query{}, err
	}

	out := Query{Name: name, Path: meta.Path, Workbook: q.Workbook}
	l.copyDuplicateTitle(q, &out)

	return out, nil
}

func (l *Library) validateDuplicateSource(q Query) error {
	if l == nil || l.Root == "" {
		return ErrBadName
	}

	if err := ValidRelDir(q.Workbook); err != nil {
		return err
	}

	rel, ok := relWithinRoot(l.Root, q.Path)
	if !ok {
		return ErrBadName
	}

	relDir, file := splitSlashDir(filepath.ToSlash(rel))
	if err := ValidRelDir(relDir); err != nil {
		return err
	}

	if file == "" || strings.HasPrefix(file, ".") {
		return ErrBadName
	}

	if q.Name == "" || strings.HasPrefix(q.Name, ".") || strings.ContainsAny(q.Name, "/:\\\x00") {
		return ErrBadName
	}

	if err := noSymlinksInRel(l.Root, rel); err != nil {
		return ErrBadName
	}

	realRoot, err := filepath.EvalSymlinks(l.Root)
	if err != nil {
		return ErrBadName
	}

	if realPath, rerr := filepath.EvalSymlinks(q.Path); rerr == nil {
		if r, relErr := filepath.Rel(realRoot, realPath); relErr != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return ErrBadName
		}
	}

	return nil
}

func noSymlinksInRel(root, rel string) error {
	cur := root
	for seg := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}

		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			return err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			return ErrBadName
		}
	}

	return nil
}

func (l *Library) copyDuplicateTitle(src Query, out *Query) {
	srcTitle := src.DisplayTitle()
	if srcTitle == "" || srcTitle == src.Name {
		srcTitle = l.customTitle(src.Path, src.Name)
	}

	if srcTitle == "" || srcTitle == src.Name {
		return
	}

	dupTitle := truncateUTF8Bytes(srcTitle+" copy", MaxQueryTitleBytes)
	if dupTitle == out.Name {
		return
	}

	out.Title = dupTitle
	if relFile, ok := l.anchorRelFile(out.Path); ok {
		_ = l.AnchorStore().Update(func(m *TreeMeta) (bool, error) {
			return m.SetTitle(relFile, dupTitle, out.Name), nil
		})
	}
}

func boundedCopyStem(name, ext string) string {
	const copySuffix = " copy"

	maxStem := maxSanitizedStemBytes
	// Reserve room for "-999" and the longest extension (including legacy .bqui.json).
	if over := 255 - max(len(ext), len(LegacySidecarExt)) - len("-999"); over < maxStem {
		maxStem = over
	}

	if len(name)+len(copySuffix) <= maxStem {
		return name + copySuffix
	}

	if maxStem <= len(copySuffix) {
		return truncateUTF8Bytes("query", maxStem)
	}

	prefix := strings.TrimRight(truncateUTF8Bytes(name, maxStem-len(copySuffix)), " .")
	if prefix == "" {
		return "query" + copySuffix
	}

	return prefix + copySuffix
}

// HasAnyQuery reports whether l holds at least one query within
// DefaultTreeLimits without creating anything on disk.
func (l *Library) HasAnyQuery() (Query, bool, error) {
	var first Query
	found := false

	t := l.ReadTree(context.Background(), TreeLimits{
		MaxEntries:       DefaultTreeLimits.MaxEntries,
		MaxDepth:         DefaultTreeLimits.MaxDepth,
		MaxFolderEntries: l.FolderLimit(),
		ModTimes:         false,
	})
	if t.Err != nil {
		return Query{}, false, t.Err
	}

	t.WalkQueries(func(q Query) bool {
		first, found = q, true

		return false
	})

	return first, found, nil
}

// EnsureStarted creates the first workbook and query when a managed library is
// empty, holding text; for an arbitrary opened folder (Managed == false), it
// never creates files on disk and instead returns the first existing query if
// any (or Query{} when the folder has no queries).
func (l *Library) EnsureStarted(text string, now time.Time) (Query, error) {
	if !l.Managed {
		first, ok, err := l.HasAnyQuery()
		if err != nil || !ok {
			return Query{}, err
		}

		return first, nil
	}

	wbs, _, err := l.Workbooks()
	if err != nil {
		return Query{}, err
	}

	if len(wbs) > 0 {
		return Query{}, nil
	}

	// Also do not create a dated folder if root itself already holds queries.
	if qs, _, qerr := l.Queries(""); qerr == nil && len(qs) > 0 {
		return Query{}, nil
	}

	w, err := l.CreateWorkbook("", now)
	if err != nil {
		return Query{}, err
	}

	return l.CreateQuery(w.Name, text)
}

// ImportQueries moves an old saved-queries folder (M10) into the
// "imported" workbook, once. Missing or empty folders are ignored.
func (l *Library) ImportQueries(oldDir string) (bool, error) {
	defer l.Invalidate()

	list, err := ListQueries(oldDir)
	if err != nil || len(list) == 0 {
		return false, err
	}

	dest := filepath.Join(l.Root, importedName)
	if pathExists(dest) {
		return false, nil
	}

	if err := os.Rename(oldDir, dest); err != nil {
		return false, fmt.Errorf("store: import %s: %w", oldDir, err)
	}

	return true, nil
}

// Find returns the query at path, if it lies inside l.Root (at Root or nested
// up to fsbound.DefaultLimits.MaxDepth inside non-skipped folders).
func (l *Library) Find(path string) (Query, bool) {
	if l == nil || l.Root == "" || path == "" {
		return Query{}, false
	}

	rel, ok := relWithinRoot(l.Root, path)
	if !ok {
		return Query{}, false
	}

	relSlash := filepath.ToSlash(rel)
	relDir, file := splitSlashDir(relSlash)

	name, _, isQuery := cutQueryExt(file, l.queryExts())
	if !isQuery {
		return Query{}, false
	}

	if relDir != "" {
		parts := strings.Split(relDir, "/")
		if len(parts) > fsbound.DefaultLimits.MaxDepth {
			return Query{}, false
		}

		for _, seg := range parts {
			if seg == "" || seg == "." || seg == ".." || fsbound.SkipDir(seg) {
				return Query{}, false
			}
		}
	}

	resolved := filepath.Join(l.Root, rel)

	return Query{
		Name:     name,
		Title:    l.customTitle(resolved, name),
		Path:     resolved,
		Workbook: relDir,
	}, true
}

// Holds returns the query at path when it is one bqui may write on its
// own: Find accepts it and no part of it below Root is a symbolic link
// (the listings skip those; they save only on an explicit Save). A path
// that does not exist yet passes. It costs one Lstat per path segment
// below Root.
func (l *Library) Holds(path string) (Query, bool) {
	q, ok := l.Find(path)
	if !ok || !l.contains(q.Path) {
		return Query{}, false
	}

	return q, true
}

// contains reports whether path lies inside Root with no symbolic link
// below Root, the file itself included, whatever its extension.
func (l *Library) contains(path string) bool {
	rel, ok := relWithinRoot(l.Root, path)
	if !ok || noSymlinksInRel(l.Root, rel) != nil {
		return false
	}

	info, err := os.Lstat(path)

	return err != nil || info.Mode()&os.ModeSymlink == 0
}

func relWithinRoot(root, path string) (string, bool) {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, true
	}

	cRoot, cPath := CanonicalPath(root), CanonicalPath(path)
	if cRoot == "" || cPath == "" {
		return "", false
	}

	rel, err := filepath.Rel(cRoot, cPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return rel, true
}

// FolderHasNonQueryFiles reports whether dirPath contains any entries other
// than l's queries, legacy .bqui.json sidecars, .DS_Store, or bqui's own
// .bqlang/bqui metadata (bounded by fsbound.DefaultLimits). truncated reports
// that the scan hit its entry or depth limit before verifying every entry.
func (l *Library) FolderHasNonQueryFiles(dirPath string) (hasOther, truncated bool, err error) {
	listing, other, err := l.InspectForTrash(dirPath)
	return other, listing.Truncated, err
}

// InspectForTrash verifies the folder and collects the query paths for
// sidecar cleanup in one walk. Only paths are populated in the listing.
// Unrecognized hidden or dependency directories, symbolic links, non-query
// files and incomplete scans preclude removal.
func (l *Library) InspectForTrash(dirPath string) (listing Listing, hasOther bool, err error) {
	listing.Limit = fsbound.DefaultLimits.MaxEntries
	errStop := errors.New("non-query entry found")
	exts := l.queryExts()

	listing.Truncated, err = fsbound.Inspect(
		dirPath,
		fsbound.DefaultLimits,
		func(p string, d fs.DirEntry) error {
			if !allowedTrashDir(dirPath, p, d) {
				hasOther = true
				return errStop
			}
			return nil
		},
		func(p string, d fs.DirEntry) error {
			isQuery, ok := allowedTrashEntry(dirPath, p, d, exts)
			if !ok {
				hasOther = true
				return errStop
			}
			if isQuery {
				listing.Queries = append(listing.Queries, Query{Path: p})
			}
			return nil
		},
	)
	if errors.Is(err, errStop) {
		return listing, true, nil
	}
	return listing, hasOther, err
}

func bqlangTail(dirPath, p string) ([]string, bool) {
	rel, err := filepath.Rel(dirPath, p)
	if err != nil {
		return nil, false
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")
	idx := slices.Index(parts, ".bqlang")
	if idx < 0 {
		return nil, false
	}

	return parts[idx+1:], true
}

func allowedTrashDir(dirPath, p string, d fs.DirEntry) bool {
	tail, inBqlang := bqlangTail(dirPath, p)
	if !inBqlang {
		return d.Name() == ".bqlang" || !fsbound.SkipDir(d.Name())
	}

	switch len(tail) {
	case 0:
		return true
	case 1:
		return tail[0] == "bqui"
	case 2:
		return tail[0] == "bqui" && tail[1] == "queries"
	default:
		return tail[0] == "bqui" && tail[1] == "queries" && !fsbound.SkipDir(d.Name())
	}
}

func allowedTrashEntry(dirPath, p string, d fs.DirEntry, exts []string) (isQuery, ok bool) {
	if !d.Type().IsRegular() {
		return false, false
	}

	name := d.Name()
	if name == ".DS_Store" {
		return false, true
	}

	if tail, inBqlang := bqlangTail(dirPath, p); inBqlang {
		if len(tail) == 2 && tail[0] == "bqui" && tail[1] == "tree.json" {
			return false, true
		}

		isSidecar := len(tail) >= 3 && tail[0] == "bqui" && tail[1] == "queries" &&
			strings.HasSuffix(strings.ToLower(name), SidecarExt)

		return false, isSidecar
	}

	if strings.HasSuffix(strings.ToLower(name), LegacySidecarExt) {
		return false, true
	}

	if _, _, match := cutQueryExt(name, exts); match {
		return true, true
	}

	return false, false
}

// NewID returns a random UUID.
func NewID() string {
	var b [16]byte

	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// MustWorkbooks lists top-level workbooks, or none on error (UI conveniences).
func (l *Library) MustWorkbooks() []Workbook {
	wbs, _, _ := l.Workbooks()

	return wbs
}
