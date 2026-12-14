package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/fsbound"
)

// Bounds of the snippet files bqui reads. Snippet folders hold hand-written
// files, so these are generous; past a bound bqui skips what is left and
// says so in a warning.
const (
	// MaxSnippetFileBytes is the largest snippet file read.
	MaxSnippetFileBytes = 1 << 20
	// maxSnippetFiles is how many files one snippets folder may contribute.
	maxSnippetFiles = 64
	// maxSnippetDirEntries is how many entries of a snippets folder are
	// looked at, files of any kind included.
	maxSnippetDirEntries = 1024
	// MaxSnippets is how many snippets the editor gets in all.
	MaxSnippets = 2000
	// maxSnippetBody is the longest snippet body kept, in bytes.
	maxSnippetBody = 64 << 10
	// maxSnippetPrefix is the longest prefix kept, in bytes.
	maxSnippetPrefix = 100
)

// SnippetsDir is the folder, inside a .bqlang folder or the user's bqlang
// folder, that holds snippet files.
const SnippetsDir = "snippets"

// Snippet is one editor snippet in VS Code's format: typing one of its
// prefixes offers Body, a TextMate snippet with $1 and ${2:default}
// placeholders.
type Snippet struct {
	Name        string   `json:"name"`
	Prefixes    []string `json:"prefixes"`
	Body        string   `json:"body"`
	Description string   `json:"description,omitempty"`
}

// ParseSnippets reads a VS Code snippet file (.code-snippets or a language
// file such as sql.json). The file is JSON with comments and trailing
// commas allowed. Entries without a prefix or a body are skipped, and so are
// entries whose scope lists languages other than SQL.
func ParseSnippets(data []byte) ([]Snippet, error) {
	var raw map[string]struct {
		Prefix      json.RawMessage `json:"prefix"`
		Body        json.RawMessage `json:"body"`
		Description json.RawMessage `json:"description"`
		Scope       string          `json:"scope"`
	}

	if err := json.Unmarshal(stripJSONC(data), &raw); err != nil {
		return nil, fmt.Errorf("app: snippets: %w", err)
	}

	names := make([]string, 0, len(raw))
	for n := range raw {
		names = append(names, n)
	}

	sort.Strings(names)

	out := make([]Snippet, 0, len(names))

	for _, name := range names {
		e := raw[name]
		if !sqlScope(e.Scope) {
			continue
		}

		var prefixes []string

		for _, p := range stringOrLines(e.Prefix) {
			if p = strings.TrimSpace(p); p != "" && len(p) <= maxSnippetPrefix {
				prefixes = append(prefixes, p)
			}
		}

		body := strings.Join(stringOrLines(e.Body), "\n")
		if len(prefixes) == 0 || body == "" || len(body) > maxSnippetBody {
			continue
		}

		out = append(out, Snippet{
			Name: name, Prefixes: prefixes, Body: body,
			Description: strings.Join(stringOrLines(e.Description), "\n"),
		})
	}

	return out, nil
}

// sqlScope reports whether a snippet's comma-separated scope (VS Code
// language IDs) includes SQL; an empty scope applies everywhere.
func sqlScope(scope string) bool {
	if strings.TrimSpace(scope) == "" {
		return true
	}

	for s := range strings.SplitSeq(scope, ",") {
		if s = strings.ToLower(strings.TrimSpace(s)); s == "sql" || s == "googlesql" || s == "bigquery" {
			return true
		}
	}

	return false
}

// stringOrLines decodes a string or an array of strings.
func stringOrLines(raw json.RawMessage) []string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}

	var lines []string
	if json.Unmarshal(raw, &lines) == nil {
		return lines
	}

	return nil
}

// stripJSONC removes // and /* */ comments and trailing commas outside
// strings, which VS Code allows in snippet files.
func stripJSONC(data []byte) []byte {
	out := make([]byte, 0, len(data))

	for i := 0; i < len(data); {
		switch c := data[i]; {
		case c == '"':
			j := stringEnd(data, i)
			out = append(out, data[i:j]...)
			i = j
		case commentEnd(data, i) > i:
			i = commentEnd(data, i)
		case c == ',' && closesNext(data, i+1):
			i++
		default:
			out = append(out, c)
			i++
		}
	}

	return out
}

// stringEnd returns the index just past the JSON string starting at i.
func stringEnd(data []byte, i int) int {
	for j := i + 1; j < len(data); j++ {
		switch data[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}

	return len(data)
}

// commentEnd returns the index just past a comment starting at i, or i
// when none starts there. A line comment keeps its newline.
func commentEnd(data []byte, i int) int {
	if i+1 >= len(data) || data[i] != '/' {
		return i
	}

	switch data[i+1] {
	case '/':
		j := i + 2
		for j < len(data) && data[j] != '\n' {
			j++
		}

		return j
	case '*':
		j := i + 2
		for j+1 < len(data) && (data[j] != '*' || data[j+1] != '/') {
			j++
		}

		return min(j+2, len(data))
	}

	return i
}

// closesNext reports whether the next byte at or after i that is neither
// white space nor a comment closes an object or array, which makes a comma
// just before i a trailing one.
func closesNext(data []byte, i int) bool {
	for i < len(data) {
		switch {
		case strings.IndexByte(" \t\r\n", data[i]) >= 0:
			i++
		case commentEnd(data, i) > i:
			i = commentEnd(data, i)
		default:
			return data[i] == '}' || data[i] == ']'
		}
	}

	return false
}

// SnippetFolders lists the snippet folders for a query, nearest first: the
// .bqlang/snippets folder of the query's folder and of each folder above it,
// stopping below home (as the configuration walk does), then the user's
// folder next to the user configuration file. An empty query path (an
// unsaved document) gets only the user's folder; an empty userConfig skips
// it.
func SnippetFolders(queryPath, home, userConfig string) []string {
	var dirs []string

	if queryPath != "" {
		home = filepath.Clean(home)

		for d := filepath.Dir(filepath.Clean(queryPath)); ; d = filepath.Dir(d) {
			if home != "" && (d == home || !strings.HasPrefix(d, home+string(filepath.Separator))) {
				break
			}

			dirs = append(dirs, filepath.Join(d, bqconfig.DirName, SnippetsDir))

			if parent := filepath.Dir(d); parent == d {
				break
			}
		}
	}

	if userConfig != "" {
		dirs = append(dirs, filepath.Join(filepath.Dir(userConfig), SnippetsDir))
	}

	return dirs
}

// LoadSnippets reads the snippet files of folders, nearest first. A snippet
// in a nearer folder hides one of the same name further out. Missing
// folders are normal; unreadable or invalid files and the bounds above
// produce warnings, and loading goes on.
func LoadSnippets(folders []string) (snippets []Snippet, warnings []string) {
	seen := make(map[string]bool)

	for _, dir := range folders {
		files, warn := snippetFiles(dir)
		warnings = append(warnings, warn...)

		for _, path := range files {
			data, err := fsbound.ReadFile(path, MaxSnippetFileBytes)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("snippets: %s: %v", path, err))

				continue
			}

			list, err := ParseSnippets(data)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("snippets: %s: %v", path, err))

				continue
			}

			for _, sn := range list {
				if seen[sn.Name] {
					continue
				}

				if len(snippets) == MaxSnippets {
					return snippets, append(warnings, fmt.Sprintf("snippets: only the first %d snippets are used", MaxSnippets))
				}

				seen[sn.Name] = true
				snippets = append(snippets, sn)
			}
		}
	}

	return snippets, warnings
}

// snippetFiles lists a folder's snippet files in name order: *.code-snippets
// and the SQL language file sql.json.
func snippetFiles(dir string) (files, warnings []string) {
	f, err := os.Open(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			warnings = append(warnings, fmt.Sprintf("snippets: %s: %v", dir, err))
		}

		return nil, warnings
	}
	defer f.Close()

	// One entry past the bound tells a folder of exactly the bound from a
	// larger one.
	entries, err := f.ReadDir(maxSnippetDirEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, append(warnings, fmt.Sprintf("snippets: %s: %v", dir, err))
	}

	if len(entries) > maxSnippetDirEntries {
		warnings = append(warnings, fmt.Sprintf("snippets: %s: only %d entries are looked at", dir, maxSnippetDirEntries))
		entries = entries[:maxSnippetDirEntries]
	}

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".code-snippets") && !strings.EqualFold(name, "sql.json") {
			continue
		}

		files = append(files, filepath.Join(dir, name))
	}

	slices.Sort(files)

	if len(files) > maxSnippetFiles {
		warnings = append(warnings, fmt.Sprintf("snippets: %s: only the first %d files are read", dir, maxSnippetFiles))
		files = files[:maxSnippetFiles]
	}

	return files, warnings
}
