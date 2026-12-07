package store

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqui/internal/fsbound"
)

// A Library is a folder of workbooks (folders) holding queries (.sql
// files): ~/Documents/bqui/libraries/<name>/<workbook>/<query>.sql. Disk is
// the source of truth, so the tree can be edited in Finder or kept in git.
//
// Every window on a library shares one *Library; it must not be copied.
type Library struct {
	Name string
	Root string

	mu    sync.Mutex
	cache listingCache // CachedQueries

	// folderLimit lowers MaxFolderEntries for this library when above 0
	// (SetFolderLimit).
	folderLimit atomic.Int64
}

// Workbook is a folder of queries.
type Workbook struct {
	Name string
	Path string
}

// Query is one .sql file. Name is the file name without .sql.
type Query struct {
	Name     string
	Path     string
	Workbook string
	Modified time.Time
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

// OpenLibrary opens (creating) librariesDir/name.
func OpenLibrary(librariesDir, name string) (*Library, error) {
	if err := ValidName(name); err != nil {
		return nil, err
	}

	l := &Library{Name: name, Root: filepath.Join(librariesDir, name)}
	if err := os.MkdirAll(l.Root, dirPerm); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}

	return l, nil
}

// ValidName checks a workbook or query name typed by the user.
func ValidName(name string) error {
	if name == "" || strings.TrimSpace(name) != name || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/:\x00") {
		return ErrBadName
	}

	return nil
}

// MaxFolderEntries is the most directory entries one listing reads. All
// entries count, not only workbooks or .sql files, because the bound is on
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

// Workbooks lists the workbooks by name. truncated reports that the
// library folder holds more than FolderLimit entries; the kept ones
// are then the first the system returned (disk order, not name order),
// sorted afterwards.
func (l *Library) Workbooks() (wbs []Workbook, truncated bool, err error) {
	entries, truncated, err := listDir(l.Root, l.FolderLimit())
	if err != nil {
		return nil, false, fmt.Errorf("store: %w", err)
	}

	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			wbs = append(wbs, Workbook{Name: e.Name(), Path: filepath.Join(l.Root, e.Name())})
		}
	}

	slices.SortFunc(wbs, func(a, b Workbook) int { return compareNames(a.Name, b.Name) })

	return wbs, truncated, nil
}

// A Listing is one read of a workbook folder.
type Listing struct {
	Queries []Query // by name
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

// Queries lists a workbook's queries by name; see Listing for truncated.
func (l *Library) Queries(workbook string) (qs []Query, truncated bool, err error) {
	ls, err := l.List(workbook)

	return ls.Queries, ls.Truncated, err
}

// List reads a workbook folder: its queries by name, with what the read
// cost, and each query's modification time.
func (l *Library) List(workbook string) (Listing, error) {
	return l.list(workbook, true)
}

// list reads a workbook folder; modTimes fills Query.Modified, one lstat
// per query.
func (l *Library) list(workbook string, modTimes bool) (Listing, error) {
	dir := filepath.Join(l.Root, workbook)

	limit := l.FolderLimit()

	entries, truncated, err := listDir(dir, limit)
	if err != nil {
		return Listing{}, fmt.Errorf("store: %w", err)
	}

	ls := Listing{Truncated: truncated, Limit: limit, Entries: len(entries)}

	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), sqlExt)
		if e.IsDir() || !ok || strings.HasPrefix(name, ".") {
			continue
		}

		q := Query{Name: name, Path: filepath.Join(dir, e.Name()), Workbook: workbook}

		if modTimes {
			if info, err := e.Info(); err == nil {
				q.Modified = info.ModTime()
			}
		}

		ls.Queries = append(ls.Queries, q)
	}

	slices.SortFunc(ls.Queries, func(a, b Query) int { return compareNames(a.Name, b.Name) })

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

// FreeWorkbookName is the name CreateWorkbook("", now) would give a new
// workbook now. It creates nothing.
func (l *Library) FreeWorkbookName(now time.Time) string {
	return uniqueName(func(n string) bool { return pathExists(filepath.Join(l.Root, n)) }, workbookPrefix+now.Format(time.DateOnly))
}

// WorkbookExists reports whether the library holds a workbook folder
// named name.
func (l *Library) WorkbookExists(name string) bool {
	if ValidName(name) != nil {
		return false
	}

	fi, err := os.Stat(filepath.Join(l.Root, name))

	return err == nil && fi.IsDir()
}

// FreeQueryName is the name CreateNamedQuery would give a query named
// name in workbook now: name, or name-2, -3, … when taken. A workbook that
// does not exist yet takes name. It creates nothing.
func (l *Library) FreeQueryName(workbook, name string) (string, error) {
	if err := ValidName(name); err != nil {
		return "", err
	}

	dir := filepath.Join(l.Root, workbook)

	return uniqueName(func(n string) bool { return nameTaken(dir, n) }, name), nil
}

// CreateWorkbook makes a workbook; an empty name uses workbook-YYYY-MM-DD
// (with -2, -3… on collisions).
func (l *Library) CreateWorkbook(name string, now time.Time) (Workbook, error) {
	defer l.Invalidate()

	if name == "" {
		name = workbookPrefix + now.Format(time.DateOnly)
	} else if err := ValidName(name); err != nil {
		return Workbook{}, err
	}

	name = uniqueName(func(n string) bool { return pathExists(filepath.Join(l.Root, n)) }, name)
	w := Workbook{Name: name, Path: filepath.Join(l.Root, name)}

	if err := os.Mkdir(w.Path, dirPerm); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	return w, nil
}

// CreateQuery adds Untitled-N.sql (the lowest free N) with text. Text whose
// encoded file would exceed MaxQueryBytes fails with an error wrapping
// fsbound.ErrTooLarge and writes nothing.
func (l *Library) CreateQuery(workbook, text string) (Query, error) {
	defer l.Invalidate()

	dir := filepath.Join(l.Root, workbook)

	var name string

	for i := 1; name == ""; i++ {
		if n := fmt.Sprintf("%s-%d", untitled, i); !nameTaken(dir, n) {
			name = n
		}
	}

	q := Query{Name: name, Path: filepath.Join(dir, name+sqlExt), Workbook: workbook}

	b, err := encodeQuery(SavedQuery{Path: q.Path, ID: NewID()}, text)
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
// query's file (its ID header, the SQL and a closing newline) then stays
// within MaxQueryBytes, so the query can be opened.
var MaxNewQueryTextBytes = func() int {
	b, err := encodeQuery(SavedQuery{ID: NewID()}, "")
	if err != nil {
		panic(err) // a fixed header always encodes
	}

	return MaxQueryBytes - len(b)
}()

// CreateNamedQuery adds <name>.sql with text, or <name>-2.sql, -3, …
// when that name is taken. The name must pass ValidName. Text whose file
// would be over MaxQueryBytes (see MaxNewQueryTextBytes) fails with an
// error wrapping fsbound.ErrTooLarge, and nothing is written.
func (l *Library) CreateNamedQuery(workbook, name, text string) (Query, error) {
	return l.CreateNamedQueryID(workbook, name, NewID(), text)
}

// CreateNamedQueryID is CreateNamedQuery with the file's stable ID given:
// a draft (Open Job) picks its ID when it opens, so its editor document
// keeps its key when the file is created.
func (l *Library) CreateNamedQueryID(workbook, name, id, text string) (Query, error) {
	defer l.Invalidate()

	if err := ValidName(name); err != nil {
		return Query{}, err
	}

	if id == "" {
		id = NewID()
	}

	dir := filepath.Join(l.Root, workbook)
	name = uniqueName(func(n string) bool { return nameTaken(dir, n) }, name)

	q := Query{Name: name, Path: filepath.Join(dir, name+sqlExt), Workbook: workbook}

	b, err := encodeQuery(SavedQuery{Path: q.Path, ID: id}, text)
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

// RenameWorkbook renames a workbook folder.
func (l *Library) RenameWorkbook(old, name string) (Workbook, error) {
	defer l.Invalidate()

	if err := ValidName(name); err != nil {
		return Workbook{}, err
	}

	to := filepath.Join(l.Root, name)
	if old == name {
		return Workbook{Name: name, Path: to}, nil
	}

	if pathExists(to) {
		return Workbook{}, ErrExists
	}

	if err := os.Rename(filepath.Join(l.Root, old), to); err != nil {
		return Workbook{}, fmt.Errorf("store: %w", err)
	}

	return Workbook{Name: name, Path: to}, nil
}

// MoveQuery renames a query and/or moves it to another workbook, its
// sidecar with it. name is without .sql (a typed ".sql" suffix is
// dropped). A name whose query or sidecar exists is ErrExists.
func (l *Library) MoveQuery(q Query, workbook, name string) (Query, error) {
	defer l.Invalidate()

	name = strings.TrimSuffix(strings.TrimSpace(name), sqlExt)
	if err := ValidName(name); err != nil {
		return Query{}, err
	}

	to := Query{Name: name, Workbook: workbook, Path: filepath.Join(l.Root, workbook, name+sqlExt)}
	if to.Path == q.Path {
		return to, nil
	}

	if nameTaken(filepath.Dir(to.Path), name) {
		return Query{}, ErrExists
	}

	if err := os.Rename(q.Path, to.Path); err != nil {
		return Query{}, fmt.Errorf("store: %w", err)
	}

	// The sidecar goes with the query; when it cannot, the query goes
	// back, so neither is left without the other.
	if err := moveSidecar(q.Path, to.Path); err != nil {
		if berr := os.Rename(to.Path, q.Path); berr != nil {
			return Query{}, fmt.Errorf("%w; the query stays at %s: %w", err, to.Path, berr)
		}

		return Query{}, err
	}

	return to, nil
}

// DuplicateQuery copies a query as "<name> copy" (new file ID), with
// its sidecar.
func (l *Library) DuplicateQuery(q Query) (Query, error) {
	defer l.Invalidate()

	meta, body, err := ReadQuery(q.Path)
	if err != nil {
		return Query{}, err
	}

	dir := filepath.Join(l.Root, q.Workbook)
	name := uniqueName(func(n string) bool { return nameTaken(dir, n) }, q.Name+" copy")
	meta.Path, meta.ID, meta.Title = filepath.Join(dir, name+sqlExt), NewID(), ""

	// The sidecar first: a failed copy leaves no query behind.
	if err := copySidecar(q.Path, meta.Path); err != nil {
		return Query{}, err
	}

	if err := WriteQuery(meta, body); err != nil {
		_ = os.Remove(SidecarPath(meta.Path))

		return Query{}, err
	}

	return Query{Name: name, Path: meta.Path, Workbook: q.Workbook}, nil
}

// EnsureStarted creates the first workbook and query when the library is
// empty, holding text; it returns the query to open ("" if not empty).
//
// A listing cut at MaxFolderEntries still has workbooks, so truncation is
// ignored here.
func (l *Library) EnsureStarted(text string, now time.Time) (Query, error) {
	wbs, _, err := l.Workbooks()
	if err != nil || len(wbs) > 0 {
		return Query{}, err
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

// Find returns the query at path, if it is inside the library.
func (l *Library) Find(path string) (Query, bool) {
	rel, err := filepath.Rel(l.Root, path)
	if err != nil {
		return Query{}, false
	}

	workbook, file, ok := strings.Cut(filepath.ToSlash(rel), "/")
	name, isSQL := strings.CutSuffix(file, sqlExt)

	if !ok || !isSQL || strings.Contains(file, "/") || strings.HasPrefix(workbook, "..") {
		return Query{}, false
	}

	return Query{Name: name, Path: path, Workbook: workbook}, true
}

// EnsureID gives a query file a stable ID (header) and returns it.
func EnsureID(path string) (string, error) {
	meta, body, err := ReadQuery(path)
	if err != nil {
		return "", err
	}

	if meta.ID != "" {
		return meta.ID, nil
	}

	meta.ID = NewID()
	if meta.Title == strings.TrimSuffix(filepath.Base(path), sqlExt) {
		meta.Title = "" // the default title is the file name; don't freeze it
	}

	return meta.ID, WriteQuery(meta, body)
}

// NewID returns a random UUID.
func NewID() string {
	var b [16]byte

	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// MustWorkbooks lists workbooks, or none on error (UI conveniences). A
// listing cut at MaxFolderEntries is returned without saying so.
func (l *Library) MustWorkbooks() []Workbook {
	wbs, _, _ := l.Workbooks()

	return wbs
}
