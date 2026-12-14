package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/fsbound"
)

const (
	// BquiMetaSubdir is the workspace metadata folder inside .bqlang.
	BquiMetaSubdir = ".bqlang/bqui"
	// TreeMetaFile stores custom sibling order and custom query titles.
	TreeMetaFile = "tree.json"
	// QueriesMetaSubdir mirrors per-query sidecars under BquiMetaSubdir.
	QueriesMetaSubdir = "queries"

	// MaxTreeMetaBytes caps <anchor>/.bqlang/bqui/tree.json reads and writes.
	MaxTreeMetaBytes = 512 << 10
	// MaxOrderDirs caps the number of directories with custom ordering in tree.json.
	MaxOrderDirs = 2_000
	// MaxCustomTitles caps the number of custom query titles in tree.json.
	MaxCustomTitles = 5_000
	// MaxQueryTitleBytes caps a query's custom display title in UTF-8 bytes.
	MaxQueryTitleBytes = 256
	// maxSanitizedStemBytes leaves room for "-999" collision suffixes and ".sql"
	// within the 255-byte filename limit.
	maxSanitizedStemBytes = 240

	treeMetaVersion = 1
)

// ErrTreeMetaUnreadable reports a corrupt or oversized tree.json file.
var ErrTreeMetaUnreadable = errors.New("store: tree metadata unreadable")

// TreeMeta holds per-directory custom child ordering and custom query display
// titles, keyed by slash-separated paths relative to the metadata anchor.
type TreeMeta struct {
	// Dirs maps an anchor-relative directory ("" for the anchor root) to an
	// ordered list of child entry names on disk (e.g. "finance", "rev.sql").
	Dirs map[string][]string
	// Titles maps an anchor-relative .sql file path (e.g. "finance/Q4 - Rev.sql")
	// to its custom display title when the title differs from the filename stem.
	Titles map[string]string
}

// IsEmpty reports whether m carries neither custom orders nor custom titles.
func (m *TreeMeta) IsEmpty() bool {
	return m == nil || (len(m.Dirs) == 0 && len(m.Titles) == 0)
}

// Clone returns a deep copy of m.
func (m *TreeMeta) Clone() TreeMeta {
	var out TreeMeta
	if m == nil {
		return out
	}

	if len(m.Dirs) > 0 {
		out.Dirs = make(map[string][]string, len(m.Dirs))
		for k, v := range m.Dirs {
			if len(v) > 0 {
				out.Dirs[k] = slices.Clone(v)
			}
		}
	}

	if len(m.Titles) > 0 {
		out.Titles = maps.Clone(m.Titles)
	}

	return out
}

// TitleOf returns the custom title recorded for relFile, or "" when none.
func (m *TreeMeta) TitleOf(relFile string) string {
	if m == nil || len(m.Titles) == 0 {
		return ""
	}

	return m.Titles[cleanSlashRel(relFile)]
}

// SetTitle sets or clears the custom title of relFile. When title is empty or
// equals stem (the file's on-disk stem without .sql), any stored entry is
// deleted so plain filenames carry zero metadata overhead.
func (m *TreeMeta) SetTitle(relFile, title, stem string) (changed bool) {
	relFile = cleanSlashRel(relFile)
	if relFile == "" {
		return false
	}

	if title == "" || title == stem {
		if _, ok := m.Titles[relFile]; !ok {
			return false
		}

		delete(m.Titles, relFile)
		if len(m.Titles) == 0 {
			m.Titles = nil
		}

		return true
	}

	if cur, ok := m.Titles[relFile]; ok && cur == title {
		return false
	}

	if m.Titles == nil {
		m.Titles = map[string]string{}
	}

	if _, exists := m.Titles[relFile]; !exists && len(m.Titles) >= MaxCustomTitles {
		evictLastKey(m.Titles)
	}

	m.Titles[relFile] = title

	return true
}

// OrderOf returns the saved child order for relDir ("" at anchor root).
func (m *TreeMeta) OrderOf(relDir string) []string {
	if m == nil || len(m.Dirs) == 0 {
		return nil
	}

	return m.Dirs[cleanSlashRel(relDir)]
}

// SetOrder sets or clears the saved child order for relDir. Duplicate and empty
// names are stripped while preserving first-seen order.
func (m *TreeMeta) SetOrder(relDir string, names []string) (changed bool) {
	relDir = cleanSlashRel(relDir)
	clean := cleanOrderNames(names)

	if len(clean) == 0 {
		if _, ok := m.Dirs[relDir]; !ok {
			return false
		}

		delete(m.Dirs, relDir)
		if len(m.Dirs) == 0 {
			m.Dirs = nil
		}

		return true
	}

	if slices.Equal(m.Dirs[relDir], clean) {
		return false
	}

	if m.Dirs == nil {
		m.Dirs = map[string][]string{}
	}

	if _, exists := m.Dirs[relDir]; !exists && len(m.Dirs) >= MaxOrderDirs {
		evictLastKey(m.Dirs)
	}

	m.Dirs[relDir] = clean

	return true
}

func cleanOrderNames(names []string) []string {
	var clean []string
	seen := make(map[string]bool, len(names))

	for _, n := range names {
		if n == "" || strings.Contains(n, "/") || seen[n] {
			continue
		}

		seen[n] = true
		clean = append(clean, n)
	}

	return clean
}

func evictLastKey[V any](m map[string]V) {
	var drop string
	for k := range m {
		if drop == "" || k > drop {
			drop = k
		}
	}

	if drop != "" {
		delete(m, drop)
	}
}

// MoveEntry updates Titles and Dirs when an entry (query file or folder) moves
// or renames from fromRel to toRel (anchor-relative slash paths). A rename
// within the same parent keeps the item's slot in that parent's custom order.
func (m *TreeMeta) MoveEntry(fromRel, toRel string, isDir bool) (changed bool) {
	fromRel, toRel = cleanSlashRel(fromRel), cleanSlashRel(toRel)
	if fromRel == "" || toRel == "" || fromRel == toRel {
		return false
	}

	fromParent, fromBase := splitSlashDir(fromRel)
	toParent, toBase := splitSlashDir(toRel)
	changed = m.moveParentOrder(fromParent, fromBase, toParent, toBase)

	if !isDir {
		changed = m.moveQueryTitle(fromRel, toRel) || changed
	} else {
		changed = m.moveDirSubtree(fromRel, toRel) || changed
	}

	m.compactMaps()

	return changed
}

func (m *TreeMeta) moveParentOrder(fromParent, fromBase, toParent, toBase string) bool {
	order, ok := m.Dirs[fromParent]
	if !ok {
		return false
	}

	idx := slices.Index(order, fromBase)
	if idx < 0 {
		return false
	}

	if fromParent != toParent {
		next := slices.Delete(slices.Clone(order), idx, idx+1)
		if len(next) == 0 {
			delete(m.Dirs, fromParent)
		} else {
			m.Dirs[fromParent] = next
		}

		return true
	}

	next := make([]string, 0, len(order))
	for i, n := range order {
		if i == idx {
			next = append(next, toBase)
		} else if n != toBase {
			next = append(next, n)
		}
	}

	if slices.Equal(order, next) {
		return false
	}

	m.Dirs[fromParent] = next

	return true
}

// moveQueryTitle moves fromRel's title to toRel as it is. Whether it still
// differs from the new stem depends on the library's query extensions, so
// the caller settles that with SetTitle (Library.syncMovedQueryMeta).
func (m *TreeMeta) moveQueryTitle(fromRel, toRel string) bool {
	title, ok := m.Titles[fromRel]
	if !ok {
		return false
	}

	delete(m.Titles, fromRel)
	if title != "" {
		m.Titles[toRel] = title
	}

	return true
}

func (m *TreeMeta) compactMaps() {
	if len(m.Dirs) == 0 {
		m.Dirs = nil
	}

	if len(m.Titles) == 0 {
		m.Titles = nil
	}
}

func (m *TreeMeta) moveDirSubtree(fromPrefix, toPrefix string) bool {
	changed := false
	slash := fromPrefix + "/"

	if len(m.Dirs) > 0 {
		moved := map[string][]string{}
		for k, v := range m.Dirs {
			switch {
			case k == fromPrefix:
				delete(m.Dirs, k)
				moved[toPrefix] = v
				changed = true
			case strings.HasPrefix(k, slash):
				delete(m.Dirs, k)
				moved[toPrefix+"/"+strings.TrimPrefix(k, slash)] = v
				changed = true
			}
		}

		maps.Copy(m.Dirs, moved)
	}

	if len(m.Titles) > 0 {
		moved := map[string]string{}
		for k, v := range m.Titles {
			if strings.HasPrefix(k, slash) {
				delete(m.Titles, k)
				moved[toPrefix+"/"+strings.TrimPrefix(k, slash)] = v
				changed = true
			}
		}

		maps.Copy(m.Titles, moved)
	}

	return changed
}

// RemoveEntry drops Titles and Dirs entries for rel (and its descendants when
// isDir is true), and removes rel's basename from its parent's custom order.
func (m *TreeMeta) RemoveEntry(rel string, isDir bool) (changed bool) {
	rel = cleanSlashRel(rel)
	if rel == "" {
		return false
	}

	parent, base := splitSlashDir(rel)
	changed = m.removeParentOrder(parent, base)

	if !isDir {
		if _, ok := m.Titles[rel]; ok {
			delete(m.Titles, rel)
			changed = true
		}
	} else {
		changed = m.removeDirSubtree(rel) || changed
	}

	m.compactMaps()

	return changed
}

func (m *TreeMeta) removeParentOrder(parent, base string) bool {
	order, ok := m.Dirs[parent]
	if !ok {
		return false
	}

	idx := slices.Index(order, base)
	if idx < 0 {
		return false
	}

	next := slices.Delete(slices.Clone(order), idx, idx+1)
	if len(next) == 0 {
		delete(m.Dirs, parent)
	} else {
		m.Dirs[parent] = next
	}

	return true
}

func (m *TreeMeta) removeDirSubtree(rel string) bool {
	changed := false
	slash := rel + "/"

	for k := range m.Dirs {
		if k == rel || strings.HasPrefix(k, slash) {
			delete(m.Dirs, k)
			changed = true
		}
	}

	for k := range m.Titles {
		if strings.HasPrefix(k, slash) {
			delete(m.Titles, k)
			changed = true
		}
	}

	return changed
}

func cleanSlashRel(rel string) string {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "." {
		return ""
	}

	return rel
}

func splitSlashDir(rel string) (parent, base string) {
	if p, b, ok := strings.CutLast(rel, "/"); ok {
		return p, b
	}

	return "", rel
}

// TreeMetaPath returns <anchor>/.bqlang/bqui/tree.json.
func TreeMetaPath(anchor string) string {
	return filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir), TreeMetaFile)
}

type treeMetaDisk struct {
	V      int                 `json:"v"`
	Dirs   map[string][]string `json:"dirs,omitempty"`
	Titles map[string]string   `json:"titles,omitempty"`
}

// ReadTreeMeta reads <anchor>/.bqlang/bqui/tree.json; exists is false when the
// file does not exist. Corrupt or oversized files fail with ErrTreeMetaUnreadable.
func ReadTreeMeta(anchor string) (m TreeMeta, exists bool, err error) {
	path := TreeMetaPath(anchor)
	b, err := fsbound.ReadFile(path, MaxTreeMetaBytes)

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return TreeMeta{}, false, nil
	case errors.Is(err, fsbound.ErrTooLarge):
		return TreeMeta{}, true, fmt.Errorf("%w: %w", ErrTreeMetaUnreadable, err)
	case err != nil:
		return TreeMeta{}, true, fmt.Errorf("store: read tree metadata: %w", err)
	}

	var disk treeMetaDisk
	if uerr := json.Unmarshal(b, &disk); uerr != nil || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		if uerr == nil {
			uerr = errors.New("not a JSON object")
		}

		return TreeMeta{}, true, fmt.Errorf("%w: %w", ErrTreeMetaUnreadable, uerr)
	}

	for k, list := range disk.Dirs {
		m.SetOrder(k, list)
	}

	for k, title := range disk.Titles {
		k = cleanSlashRel(k)
		if k == "" || title == "" {
			continue
		}

		// A title equal to the file's stem is kept here: the stem depends on
		// the library's query extensions (a.bq.sql is "a" under .bq.sql),
		// which a shared anchor does not know. Library.titleFromMeta ignores
		// such a title and the next SetTitle drops it. A title over
		// MaxQueryTitleBytes is cut, as one typed in the app is.
		m.SetTitle(k, truncateUTF8Bytes(title, MaxQueryTitleBytes), "")
	}

	return m, true, nil
}

// EncodeTreeMeta serializes m with deterministic, indented JSON for clean git diffs.
func EncodeTreeMeta(m TreeMeta) ([]byte, error) {
	disk := treeMetaDisk{V: treeMetaVersion, Dirs: m.Dirs, Titles: m.Titles}
	b, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("store: encode tree metadata: %w", err)
	}

	b = append(b, '\n')
	if len(b) > MaxTreeMetaBytes {
		return nil, fmt.Errorf("store: tree metadata of %d bytes is over the %d KiB limit: %w", len(b), MaxTreeMetaBytes>>10, fsbound.ErrTooLarge)
	}

	return b, nil
}

// WriteTreeMeta writes <anchor>/.bqlang/bqui/tree.json atomically, or removes
// it (and prunes empty .bqlang/bqui directories) when m.IsEmpty(). The anchor
// directory itself must exist.
func WriteTreeMeta(anchor string, m TreeMeta) error {
	path := TreeMetaPath(anchor)

	if m.IsEmpty() {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("store: remove tree metadata: %w", err)
		}

		pruneBquiMetaDirs(anchor, filepath.Dir(path))

		return nil
	}

	info, err := os.Stat(anchor)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}

	if !info.IsDir() {
		return fmt.Errorf("store: %s is not a folder", anchor)
	}

	b, err := EncodeTreeMeta(m)
	if err != nil {
		return err
	}

	if err = os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	return atomicWrite(path, b, ".tree-*.tmp", 0)
}

// pruneBquiMetaDirs removes empty directories under <anchor>/.bqlang/bqui (and
// .bqlang itself only when completely empty) so clearing metadata leaves a
// repository clean.
func pruneBquiMetaDirs(anchor, dir string) {
	bqlangDir := filepath.Join(anchor, ".bqlang")
	bquiDir := filepath.Join(anchor, filepath.FromSlash(BquiMetaSubdir))

	cur := filepath.Clean(dir)
	for strings.HasPrefix(cur, bquiDir+string(filepath.Separator)) || cur == bquiDir || cur == bqlangDir {
		if os.Remove(cur) != nil {
			return // non-empty or unremovable: stop climbing
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return
		}

		cur = parent
	}
}

// SanitizeQueryStem validates a user-supplied query name or display title,
// returning:
//   - title: cleaned display title (control chars stripped, trimmed, <= 256 B)
//   - stem: safe single-segment filename stem without .sql (passes ValidName, <= 240 B)
//   - custom: true when title != stem (so title should be persisted in tree.json)
//
// An empty or whitespace/control-only input returns ErrBadName. A trailing
// default query extension (".sql", ".bql") typed by the user on a plain
// filename is stripped, matching MoveQuery.
func SanitizeQueryStem(raw string) (title, stem string, custom bool, err error) {
	return sanitizeQueryStem(raw, defaultQueryExts)
}

// sanitizeStem is SanitizeQueryStem stripping any of l's query extensions.
func (l *Library) sanitizeStem(raw string) (title, stem string, custom bool, err error) {
	return sanitizeQueryStem(raw, l.queryExts())
}

func sanitizeQueryStem(raw string, exts []string) (title, stem string, custom bool, err error) {
	var clean strings.Builder
	clean.Grow(len(raw))

	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError && len(raw) > 0 && !utf8.ValidString(raw) {
			if r == '\t' || r == '\n' || r == '\r' {
				clean.WriteByte(' ')
			}

			continue
		}

		clean.WriteRune(r)
	}

	title = collapseSpaces(strings.TrimSpace(clean.String()))
	if title == "" {
		return "", "", false, ErrBadName
	}

	// If the user typed a plain filename ending in a query extension
	// ("top words.sql"), drop it so we don't produce "top words.sql.sql".
	if withoutExt, ok := cutTypedExt(title, exts); ok && withoutExt != "" && ValidName(withoutExt) == nil && len(withoutExt) <= maxSanitizedStemBytes {
		return withoutExt, withoutExt, false, nil
	}

	title = strings.TrimSpace(truncateUTF8Bytes(title, MaxQueryTitleBytes))
	if title == "" {
		return "", "", false, ErrBadName
	}

	if ValidName(title) == nil && len(title) <= maxSanitizedStemBytes {
		return title, title, false, nil
	}

	// Build a readable, cross-platform filename stem preserving case and words.
	var sb strings.Builder
	sb.Grow(len(title))

	for _, r := range title {
		switch r {
		case '/', ':', '\\':
			sb.WriteString(" - ")
		default:
			sb.WriteRune(r)
		}
	}

	stem = collapseSeparators(sb.String())
	stem = strings.TrimLeft(stem, ". ")
	stem = strings.TrimRight(stem, ". ")
	stem = strings.TrimSpace(truncateUTF8Bytes(stem, maxSanitizedStemBytes))
	stem = strings.TrimLeft(stem, ". ")
	stem = strings.TrimRight(stem, ". ")

	if stem == "" || ValidName(stem) != nil {
		stem = "query"
	}

	return title, stem, title != stem, nil
}

// cutTypedExt drops the longest trailing extension of exts, in any case,
// from a name the user typed.
func cutTypedExt(s string, exts []string) (string, bool) {
	cut := 0
	for _, ext := range exts {
		if len(ext) > cut && len(s) >= len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
			cut = len(ext)
		}
	}

	if cut == 0 {
		return s, false
	}

	return strings.TrimSpace(s[:len(s)-cut]), true
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func collapseSeparators(s string) string {
	fields := strings.Fields(s)
	var out []string

	for _, f := range fields {
		if f == "-" && len(out) > 0 && out[len(out)-1] == "-" {
			continue
		}

		out = append(out, f)
	}

	return strings.Trim(strings.Join(out, " "), "-")
}
