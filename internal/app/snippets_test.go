package app

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const vscodeSnippets = `{
	// A comment VS Code allows.
	"Daily partition": {
		"prefix": ["bqdaily", "daily"],
		"body": [
			"SELECT *",
			"FROM ${1:table}",
			"WHERE _PARTITIONDATE = ${2:CURRENT_DATE()}", /* trailing comma next */
		],
		"description": "Rows of one day, // not a comment",
	},
	"Python only": {"prefix": "py", "body": "print()", "scope": "python"},
	"SQL scoped": {"prefix": "cnt", "body": "COUNT(*)", "scope": "javascript, sql"},
	"No body": {"prefix": "nb"},
	"No prefix": {"body": "x"},
}`

func TestParseSnippets(t *testing.T) {
	got, err := ParseSnippets([]byte(vscodeSnippets))
	if err != nil {
		t.Fatal(err)
	}

	want := []Snippet{
		{
			Name: "Daily partition", Prefixes: []string{"bqdaily", "daily"},
			Body:        "SELECT *\nFROM ${1:table}\nWHERE _PARTITIONDATE = ${2:CURRENT_DATE()}",
			Description: "Rows of one day, // not a comment",
		},
		{Name: "SQL scoped", Prefixes: []string{"cnt"}, Body: "COUNT(*)"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseSnippets =\n%+v\nwant\n%+v", got, want)
	}

	if _, err := ParseSnippets([]byte(`{"a": `)); err == nil {
		t.Fatal("a truncated file parsed")
	}
}

func TestSnippetFolders(t *testing.T) {
	home := filepath.FromSlash("/Users/me")
	q := filepath.FromSlash("/Users/me/Documents/bqui/libraries/default/wb/q.sql")
	user := filepath.FromSlash("/Users/me/Library/Application Support/bqlang/config.toml")

	got := SnippetFolders(q, home, user)
	want := []string{
		filepath.FromSlash("/Users/me/Documents/bqui/libraries/default/wb/.bqlang/snippets"),
		filepath.FromSlash("/Users/me/Documents/bqui/libraries/default/.bqlang/snippets"),
		filepath.FromSlash("/Users/me/Documents/bqui/libraries/.bqlang/snippets"),
		filepath.FromSlash("/Users/me/Documents/bqui/.bqlang/snippets"),
		filepath.FromSlash("/Users/me/Documents/.bqlang/snippets"),
		filepath.FromSlash("/Users/me/Library/Application Support/bqlang/snippets"),
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SnippetFolders =\n%q\nwant\n%q", got, want)
	}

	// Outside home, no folder above the query is read; no user file, no
	// user folder; an unsaved document gets only the user folder.
	if got := SnippetFolders(filepath.FromSlash("/tmp/q.sql"), home, ""); len(got) != 0 {
		t.Errorf("outside home: %q", got)
	}

	if got := SnippetFolders("", home, user); len(got) != 1 {
		t.Errorf("unsaved document: %q", got)
	}
}

func writeSnippets(t *testing.T, dir, name, body string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSnippetsNearestWins(t *testing.T) {
	root := t.TempDir()
	near, far := filepath.Join(root, "near"), filepath.Join(root, "far")

	writeSnippets(t, near, "a.code-snippets", `{"Shared": {"prefix": "s", "body": "near"}}`)
	writeSnippets(t, far, "b.code-snippets", `{"Shared": {"prefix": "s", "body": "far"}, "Far": {"prefix": "f", "body": "x"}}`)
	writeSnippets(t, far, "sql.json", `{"Lang": {"prefix": "l", "body": "y"}}`)
	writeSnippets(t, far, "notes.txt", `not snippets`)
	writeSnippets(t, far, "bad.code-snippets", `{"Broken": `)

	got, warnings := LoadSnippets([]string{near, filepath.Join(root, "missing"), far})

	var names []string
	for _, s := range got {
		names = append(names, s.Name+"="+s.Body)
	}

	if want := []string{"Shared=near", "Far=x", "Lang=y"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("snippets = %v, want %v", names, want)
	}

	if len(warnings) != 1 || !strings.Contains(warnings[0], "bad.code-snippets") {
		t.Fatalf("warnings = %q, want one for the broken file", warnings)
	}
}

func TestLoadSnippetsBounds(t *testing.T) {
	t.Run("file size", func(t *testing.T) {
		dir := t.TempDir()
		writeSnippets(t, dir, "ok.code-snippets", `{"Ok": {"prefix": "o", "body": "x"}}`)

		big := filepath.Join(dir, "big.code-snippets")
		writeSnippets(t, dir, "big.code-snippets", `{}`)

		if err := os.Truncate(big, MaxSnippetFileBytes+1); err != nil {
			t.Fatal(err)
		}

		got, warnings := LoadSnippets([]string{dir})
		if len(got) != 1 || len(warnings) != 1 || !strings.Contains(warnings[0], "big.code-snippets") {
			t.Fatalf("over the size bound: %d snippets, warnings %q", len(got), warnings)
		}

		// Control: just under the bound reads (and fails only as JSON).
		if err := os.Truncate(big, MaxSnippetFileBytes); err != nil {
			t.Fatal(err)
		}

		if _, warnings := LoadSnippets([]string{dir}); len(warnings) != 1 || strings.Contains(warnings[0], "limit") {
			t.Fatalf("under the size bound: warnings %q", warnings)
		}
	})

	t.Run("count", func(t *testing.T) {
		dir := t.TempDir()

		var b strings.Builder

		b.WriteString("{")

		for i := range MaxSnippets + 1 {
			if i > 0 {
				b.WriteString(",")
			}

			fmt.Fprintf(&b, `"s%05d": {"prefix": "p", "body": "x"}`, i)
		}

		b.WriteString("}")
		writeSnippets(t, dir, "many.code-snippets", b.String())

		got, warnings := LoadSnippets([]string{dir})
		if len(got) != MaxSnippets || len(warnings) != 1 {
			t.Fatalf("over the count bound: %d snippets, warnings %q", len(got), warnings)
		}

		// Control: exactly at the bound, no warning.
		writeSnippets(t, dir, "many.code-snippets", strings.Replace(b.String(), fmt.Sprintf(`,"s%05d": {"prefix": "p", "body": "x"}`, MaxSnippets), "", 1))

		if got, warnings := LoadSnippets([]string{dir}); len(got) != MaxSnippets || len(warnings) != 0 {
			t.Fatalf("at the count bound: %d snippets, warnings %q", len(got), warnings)
		}
	})
}
