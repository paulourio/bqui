package store

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
	"golang.org/x/sys/unix"

	"github.com/paulourio/bqui/internal/fsbound"
)

// SavedQuery is a .sql file in the saved-queries folder. An optional
// header comment holds metadata as TOML:
//
//	/* bqui
//	title = "Top words"
//	project = "my-project"
//	*/
//	SELECT ...
type SavedQuery struct {
	Path     string    `toml:"-"`
	Modified time.Time `toml:"-"`

	Title          string            `toml:"title,omitempty"`
	Project        string            `toml:"project,omitempty"`
	DefaultDataset string            `toml:"default_dataset,omitempty"`
	Labels         map[string]string `toml:"labels,omitempty"`
	// ID identifies the file across renames and moves (run history).
	ID string `toml:"id,omitempty"`
}

const (
	headerOpen  = "/* bqui\n"
	headerClose = "*/\n"
	queriesDir  = "bqui/queries"
	sqlExt      = ".sql"

	// MaxQueryBytes caps a query file read whole (opening, running,
	// moving); the editor slows down well before this size.
	MaxQueryBytes = 16 << 20
	// listHeadBytes is how much of each file ListQueries reads for its
	// header; a longer header lists the file under its file name.
	listHeadBytes = 64 << 10
)

// DefaultQueriesDir is ~/Documents/bqui/queries.
func DefaultQueriesDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("store: %w", err)
	}

	return filepath.Join(home, "Documents", filepath.FromSlash(queriesDir)), nil
}

// ListQueries returns the .sql files under dir (recursively), by path.
// The header is parsed from the first bytes of each file; bodies are not
// read. The walk stays within fsbound.DefaultLimits and skips hidden and
// dependency folders; callers that need to know whether the walk hit a
// bound should call ListQueriesBounded.
func ListQueries(dir string) ([]SavedQuery, error) {
	out, _, err := ListQueriesBounded(dir)

	return out, err
}

// ListQueriesBounded is ListQueries that also reports whether the walk hit
// fsbound.DefaultLimits (entry count or depth).
func ListQueriesBounded(dir string) (out []SavedQuery, truncated bool, err error) {
	truncated, err = fsbound.Walk(dir, fsbound.DefaultLimits, func(path string, _ fs.DirEntry) error {
		if !strings.EqualFold(filepath.Ext(path), sqlExt) {
			return nil
		}

		head, rerr := fsbound.ReadHead(path, listHeadBytes)
		if rerr != nil {
			return nil //nolint:nilerr // unreadable files are skipped, not fatal for the list
		}

		q, _, perr := parseQueryBytes(path, head, false, nil)
		if perr != nil {
			return nil //nolint:nilerr // a bad header skips the file, as before
		}

		if info, serr := os.Stat(path); serr == nil {
			q.Modified = info.ModTime()
		}

		out = append(out, q)

		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("store: list queries: %w", err)
	}

	slices.SortFunc(out, func(a, b SavedQuery) int { return strings.Compare(a.Path, b.Path) })

	return out, truncated, nil
}

// ReadQuery reads a saved query: metadata and the SQL body. Without a
// title in its header the title is the file name less its extension
// (filepath.Ext); Library.ReadQuery uses the library's query extensions
// instead. A file over MaxQueryBytes fails with fsbound.ErrTooLarge.
func ReadQuery(path string) (SavedQuery, string, error) {
	return readQuery(path, nil)
}

// ReadQuery is store.ReadQuery with the default title of a query l holds
// cut by l's query extensions, as the tree names the file (a.bq.sql is "a"
// under [".bq.sql"]). A file outside l keeps store.ReadQuery's rule.
func (l *Library) ReadQuery(path string) (SavedQuery, string, error) {
	return readQuery(path, l.titleExts(path))
}

// DefaultQueryTitle is the title a query file at path has without one in
// its header: its name less filepath.Ext.
func DefaultQueryTitle(path string) string { return defaultQueryTitle(path, nil) }

// DefaultQueryTitle is store.DefaultQueryTitle with l's rule for a query l
// holds: its name less the longest of l's query extensions.
func (l *Library) DefaultQueryTitle(path string) string {
	return defaultQueryTitle(path, l.titleExts(path))
}

// titleExts is l's query extensions when path is a query l holds (Find,
// which needs no file yet), nil for any other path.
func (l *Library) titleExts(path string) []string {
	if _, ok := l.Find(path); ok {
		return l.queryExts()
	}

	return nil
}

func readQuery(path string, exts []string) (SavedQuery, string, error) {
	b, err := fsbound.ReadFile(path, MaxQueryBytes)
	if err != nil {
		return SavedQuery{}, "", fmt.Errorf("store: read query: %w", err)
	}

	q, body, err := parseQueryBytes(path, b, true, exts)
	if err != nil {
		return SavedQuery{}, "", err
	}

	if info, serr := os.Stat(path); serr == nil {
		q.Modified = info.ModTime()
	}

	return q, body, nil
}

// QueryID returns a query file's header ID ("" without one). It reads only
// the first 64 KiB, as ListQueries does, so a longer header gives "".
func QueryID(path string) (string, error) {
	head, err := fsbound.ReadHead(path, listHeadBytes)
	if err != nil {
		return "", fmt.Errorf("store: query id: %w", err)
	}

	q, _, err := parseQueryBytes(path, head, false, nil)
	if err != nil {
		return "", err
	}

	return q.ID, nil
}

// parseQuery splits a query file's header from its SQL body.
func parseQuery(path string, b []byte) (SavedQuery, string, error) {
	return parseQueryBytes(path, b, true, nil)
}

// defaultQueryTitle is the title of a query file without one in its
// header: its name less the longest of exts it ends in, or less
// filepath.Ext when none matches (or exts is nil).
func defaultQueryTitle(path string, exts []string) string {
	base := filepath.Base(path)
	if stem, _, ok := cutQueryExt(base, exts); ok {
		return stem
	}

	return queryStem(base)
}

func parseQueryBytes(path string, b []byte, needBody bool, exts []string) (SavedQuery, string, error) {
	var q SavedQuery
	bodyBytes := b

	if meta, sqlBytes, _, ok := cutQueryHeader(b); ok {
		decoded, err := decodeQueryHeader(path, meta)
		if err != nil {
			return SavedQuery{}, "", err
		}

		q = decoded
		bodyBytes = sqlBytes
	}

	q.Path = path
	if q.Title == "" {
		q.Title = defaultQueryTitle(path, exts)
	}

	var body string
	if needBody && len(bodyBytes) > 0 {
		body = string(bodyBytes)
	}

	return q, body, nil
}

func cutQueryHeader(b []byte) (meta, sqlBytes []byte, hasOpen, ok bool) {
	var rest []byte
	switch {
	case bytes.HasPrefix(b, []byte("/* bqui\r\n")):
		rest = b[len("/* bqui\r\n"):]
	case bytes.HasPrefix(b, []byte(headerOpen)):
		rest = b[len(headerOpen):]
	default:
		return nil, b, false, false
	}

	iLF := bytes.Index(rest, []byte(headerClose))
	iCRLF := bytes.Index(rest, []byte("*/\r\n"))

	idx, closeLen := -1, 0
	if iLF >= 0 && (iCRLF < 0 || iLF < iCRLF) {
		idx, closeLen = iLF, len(headerClose)
	} else if iCRLF >= 0 {
		idx, closeLen = iCRLF, len("*/\r\n")
	}

	if idx < 0 {
		return nil, b, true, false
	}

	return rest[:idx], rest[idx+closeLen:], true, true
}

func decodeQueryHeader(path string, meta []byte) (SavedQuery, error) {
	var q SavedQuery
	if _, err := toml.Decode(string(meta), &q); err != nil {
		return SavedQuery{}, fmt.Errorf("store: %s header: %w", filepath.Base(path), err)
	}

	return q, nil
}

// WriteQuery writes a saved query atomically with a stable header (keys in
// a fixed order) so files diff cleanly in git. A title equal to the file
// name less filepath.Ext is left out; Library.WriteQuery uses the
// library's query extensions instead. A file that would exceed
// MaxQueryBytes fails with an error wrapping fsbound.ErrTooLarge and writes
// nothing.
func WriteQuery(q SavedQuery, sqlText string) error {
	return writeQuery(q, sqlText, nil)
}

// WriteQuery is store.WriteQuery leaving out the title l.DefaultQueryTitle
// gives (a query outside l keeps store.WriteQuery's rule).
func (l *Library) WriteQuery(q SavedQuery, sqlText string) error {
	return writeQuery(q, sqlText, l.titleExts(q.Path))
}

func writeQuery(q SavedQuery, sqlText string, exts []string) error {
	b, err := encodeQuery(q, sqlText, exts)
	if err != nil {
		return err
	}

	if len(b) > MaxQueryBytes {
		return fmt.Errorf("store: the query file would be over the %d MiB limit: %w", MaxQueryBytes>>20, fsbound.ErrTooLarge)
	}

	return writeQueryFile(q.Path, b)
}

// encodeQuery is the file WriteQuery writes for q and sqlText; exts are
// the query extensions that name the default title (nil: filepath.Ext).
func encodeQuery(q SavedQuery, sqlText string, exts []string) ([]byte, error) {
	var buf bytes.Buffer

	header := SavedQuery{Title: q.Title, Project: q.Project, DefaultDataset: q.DefaultDataset, Labels: q.Labels, ID: q.ID}

	// The file name is the default title; don't freeze it into the header
	// (it would go stale after a rename).
	if header.Title == defaultQueryTitle(q.Path, exts) {
		header.Title = ""
	}

	var meta bytes.Buffer
	if err := toml.NewEncoder(&meta).Encode(header); err != nil {
		return nil, fmt.Errorf("store: encode header: %w", err)
	}

	if meta.Len() > 0 {
		buf.WriteString(headerOpen)
		buf.Write(meta.Bytes())
		buf.WriteString(headerClose)
	}

	if sqlText != "" {
		if strings.TrimRight(sqlText, "\r\n") == "" {
			buf.WriteString(sqlText)
		} else {
			buf.WriteString(strings.TrimRight(sqlText, "\n"))
			buf.WriteString("\n")
		}
	}

	return buf.Bytes(), nil
}

// writeQueryFile writes b to path atomically, making its folder. A
// symbolic link keeps pointing at its file, which gets the text; an
// existing file keeps its permissions; a read-only file is refused.
func writeQueryFile(path string, b []byte) error {
	target, perm, err := queryWriteTarget(path)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(target), dirPerm); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	return atomicWrite(target, b, ".query-*.sql", perm)
}

// queryWriteTarget is the file a write of path replaces (the file a
// symbolic link points at) and the permissions it keeps (0 for a new
// file). A file bqui may not write fails with a *ReadOnlyError, which
// wraps fs.ErrPermission.
func queryWriteTarget(path string) (target string, perm fs.FileMode, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, 0, nil
	}

	if err != nil {
		return "", 0, fmt.Errorf("store: %w", err)
	}

	target = path

	if info.Mode()&fs.ModeSymlink != 0 {
		if target, err = filepath.EvalSymlinks(path); err != nil {
			return "", 0, fmt.Errorf("store: %s links to a missing file: %w", filepath.Base(path), err)
		}

		if info, err = os.Stat(target); err != nil {
			return "", 0, fmt.Errorf("store: %w", err)
		}
	}

	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("store: %s is not a regular file", filepath.Base(path))
	}

	if unix.Access(target, unix.W_OK) != nil {
		return "", 0, &ReadOnlyError{Path: path, Err: fs.ErrPermission}
	}

	if unix.Access(filepath.Dir(target), unix.W_OK|unix.X_OK) != nil {
		return "", 0, &ReadOnlyError{Path: path, Folder: true, Err: fs.ErrPermission}
	}

	return target, info.Mode().Perm(), nil
}

// ReadOnlyError is why bqui may not replace the query file at Path:
// the file (a link's target) or, with Folder, its folder is not
// writable. It wraps Err (fs.ErrPermission).
type ReadOnlyError struct {
	Path   string
	Folder bool
	Err    error
}

func (e *ReadOnlyError) Error() string {
	if e.Folder {
		return fmt.Sprintf("store: the folder of %s is read-only: %v", filepath.Base(e.Path), e.Err)
	}

	return fmt.Sprintf("store: %s is read-only: %v", filepath.Base(e.Path), e.Err)
}

func (e *ReadOnlyError) Unwrap() error { return e.Err }

// WriteDenied is why a write of the query file at path would be refused
// for permission, by the rule the write itself uses (links followed), or
// nil. A missing file, a folder, a dangling link and other errors give
// nil: the write reports those. It reads no file contents.
func WriteDenied(path string) *ReadOnlyError {
	_, _, err := queryWriteTarget(path)

	ro, _ := errors.AsType[*ReadOnlyError](err)

	return ro
}

// ReadOnly reports whether the file at path exists and bqui may not
// replace it: the file (a link's target), or the folder that holds it
// (a save writes a temporary file there and renames it over the file),
// is not writable. A folder or a missing file is not read-only.
func ReadOnly(path string) bool {
	return WriteDenied(path) != nil
}

// atomicWrite writes b to path through a temporary file named by pattern
// in the same folder, which must exist. perm, when not 0, is the
// replaced file's permissions, kept (the temporary file is 0600).
func atomicWrite(path string, b []byte, pattern string, perm fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}

	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()

		return fmt.Errorf("store: %w", err)
	}

	if perm != 0 {
		if err := tmp.Chmod(perm); err != nil {
			_ = tmp.Close()

			return fmt.Errorf("store: %w", err)
		}
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	return nil
}

// QueryFileName turns a title into a safe file name ("Top words" →
// "top-words.sql").
func QueryFileName(title string) string {
	var b strings.Builder

	dash := false

	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			b.WriteRune(r)

			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')

			dash = true
		}
	}

	name := strings.Trim(b.String(), "-")
	if name == "" {
		name = "query"
	}

	const maxStemBytes = 255 - len(sqlExt)
	if len(name) > maxStemBytes {
		cut := maxStemBytes
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}

		name = strings.TrimRight(name[:cut], "-")
		if name == "" {
			name = "query"
		}
	}

	return name + sqlExt
}
