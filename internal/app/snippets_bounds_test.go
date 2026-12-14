package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A snippets folder is looked at up to maxSnippetDirEntries entries, files
// of any kind included: a folder of exactly that many gets no warning, one
// more gets a warning that names the bound.
func TestSnippetDirEntriesBound(t *testing.T) {
	dir := t.TempDir()
	writeSnippets(t, dir, "a.code-snippets", `{"A": {"prefix": "a", "body": "x"}}`)

	for i := range maxSnippetDirEntries - 1 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("other%04d.txt", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if got, warnings := LoadSnippets([]string{dir}); len(got) != 1 || len(warnings) != 0 {
		t.Fatalf("at the bound: %d snippets, warnings %q; want 1 and none", len(got), warnings)
	}

	if err := os.WriteFile(filepath.Join(dir, "one-more.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, warnings := LoadSnippets([]string{dir})
	if len(warnings) != 1 || !strings.Contains(warnings[0], fmt.Sprintf("only %d entries", maxSnippetDirEntries)) {
		t.Fatalf("over the bound: warnings %q, want one naming %d entries", warnings, maxSnippetDirEntries)
	}
}

// A snippets folder contributes at most maxSnippetFiles files, the first by
// name; exactly that many are all read without a warning.
func TestSnippetFilesBound(t *testing.T) {
	dir := t.TempDir()

	for i := range maxSnippetFiles {
		writeSnippets(t, dir, fmt.Sprintf("f%03d.code-snippets", i), fmt.Sprintf(`{"S%03d": {"prefix": "p", "body": "x"}}`, i))
	}

	if got, warnings := LoadSnippets([]string{dir}); len(got) != maxSnippetFiles || len(warnings) != 0 {
		t.Fatalf("at the bound: %d snippets, warnings %q; want %d and none", len(got), warnings, maxSnippetFiles)
	}

	writeSnippets(t, dir, "z-last.code-snippets", `{"Last": {"prefix": "p", "body": "x"}}`)

	got, warnings := LoadSnippets([]string{dir})
	if len(got) != maxSnippetFiles || len(warnings) != 1 || !strings.Contains(warnings[0], fmt.Sprintf("first %d files", maxSnippetFiles)) {
		t.Fatalf("over the bound: %d snippets, warnings %q; want %d and one naming the bound", len(got), warnings, maxSnippetFiles)
	}

	for _, s := range got {
		if s.Name == "Last" {
			t.Fatal("over the bound: the last file by name was read")
		}
	}
}

// A snippet body of up to maxSnippetBody bytes is kept; a longer one drops
// the snippet.
func TestSnippetBodyBound(t *testing.T) {
	parse := func(n int) []Snippet {
		b, err := json.Marshal(map[string]any{"S": map[string]string{"prefix": "p", "body": strings.Repeat("x", n)}})
		if err != nil {
			t.Fatal(err)
		}

		got, err := ParseSnippets(b)
		if err != nil {
			t.Fatal(err)
		}

		return got
	}

	if got := parse(maxSnippetBody); len(got) != 1 || len(got[0].Body) != maxSnippetBody {
		t.Fatalf("at the bound: %d snippets, want 1 with the whole body", len(got))
	}

	if got := parse(maxSnippetBody + 1); len(got) != 0 {
		t.Fatalf("over the bound: %d snippets, want none", len(got))
	}
}

// A prefix of up to maxSnippetPrefix bytes is kept; a longer one is
// dropped, and a snippet left without a prefix is dropped with it.
func TestSnippetPrefixBound(t *testing.T) {
	at, over := strings.Repeat("p", maxSnippetPrefix), strings.Repeat("p", maxSnippetPrefix+1)

	b, err := json.Marshal(map[string]any{
		"At":   map[string]any{"prefix": at, "body": "x"},
		"Over": map[string]any{"prefix": over, "body": "x"},
		"Both": map[string]any{"prefix": []string{over, "ok"}, "body": "x"},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := ParseSnippets(b)
	if err != nil {
		t.Fatal(err)
	}

	byName := map[string][]string{}
	for _, s := range got {
		byName[s.Name] = s.Prefixes
	}

	if p := byName["At"]; len(p) != 1 || p[0] != at {
		t.Errorf("prefix at the bound: %q, want it kept", p)
	}

	if _, ok := byName["Over"]; ok {
		t.Error("a snippet whose only prefix is over the bound was kept")
	}

	if p := byName["Both"]; len(p) != 1 || p[0] != "ok" {
		t.Errorf("prefixes %q, want only the one under the bound", p)
	}
}
