package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeUser(t *testing.T, text string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
		t.Fatal(err)
	}

	return path
}

func readUser(t *testing.T, path string) string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

var composeKeys = []UserKey{{"agent", "off"}, {"keep_warm", "0s"}, {"send_schemas", false}}

func TestSetUserKeys(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{
			name: "existing table keeps comments, order and other keys",
			in: "# my settings\n[cost]\nmax_bytes_billed = \"1 GB\"\n\n[ui.compose]\n# which CLI\n  agent = \"kiro\"   # work laptop\n" +
				"total_timeout = \"90s\"\n\n[ui.compose.agents.kiro]\nmodel = \"claude-haiku-4.5\"\n",
			want: "# my settings\n[cost]\nmax_bytes_billed = \"1 GB\"\n\n[ui.compose]\n# which CLI\n  agent = \"off\"  # work laptop\n" +
				"total_timeout = \"90s\"\nkeep_warm = \"0s\"\nsend_schemas = false\n\n[ui.compose.agents.kiro]\nmodel = \"claude-haiku-4.5\"\n",
		},
		{
			name: "missing table goes at the end",
			in:   "[ui.editor]\nminimap = false",
			want: "[ui.editor]\nminimap = false\n\n[ui.compose]\nagent = \"off\"\nkeep_warm = \"0s\"\nsend_schemas = false\n",
		},
		{
			name: "a # inside a string is not a comment",
			in:   "[ui.compose]\nagent = \"a#b\" # note\nkeep_warm = '1#m'\nsend_schemas = true\n",
			want: "[ui.compose]\nagent = \"off\"  # note\nkeep_warm = \"0s\"\nsend_schemas = false\n",
		},
		{
			name: "header with spaces and a comment",
			in:   "[ ui . compose ] # mine\nagent = \"auto\"\r\n",
			want: "[ ui . compose ] # mine\nagent = \"off\"\r\nkeep_warm = \"0s\"\nsend_schemas = false\n",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writeUser(t, c.in)

			if err := SetUserKeys(path, "ui.compose", composeKeys); err != nil {
				t.Fatal(err)
			}

			if got := readUser(t, path); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}

			if st, _ := os.Stat(path); st.Mode().Perm() != 0o640 {
				t.Errorf("mode %v", st.Mode().Perm())
			}

			// Setting the same values again changes nothing.
			if err := SetUserKeys(path, "ui.compose", composeKeys); err != nil {
				t.Fatal(err)
			}

			if got := readUser(t, path); got != c.want {
				t.Errorf("second write changed the file:\n%s", got)
			}
		})
	}
}

func TestSetUserKeysCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.toml")

	if err := SetUserKeys(path, "ui.compose", []UserKey{{"agent", "kiro"}}); err != nil {
		t.Fatal(err)
	}

	if got := readUser(t, path); !strings.HasPrefix(got, userConfigHeader) || !strings.HasSuffix(got, "[ui.compose]\nagent = \"kiro\"\n") {
		t.Errorf("got %q", got)
	}
}

// Files bqui cannot edit cleanly are refused and left untouched.
func TestSetUserKeysRefuses(t *testing.T) {
	for _, c := range []struct {
		name, in string
		form     bool
	}{
		{"dotted keys under [ui]", "[ui]\ncompose.agent = \"kiro\"\n", true},
		{"inline table", "[ui]\ncompose = { agent = \"kiro\" }\n", true},
		{"syntax error", "[ui.compose\nagent = 1\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writeUser(t, c.in)

			err := SetUserKeys(path, "ui.compose", composeKeys)
			if err == nil || errors.Is(err, ErrUserFileForm) != c.form {
				t.Fatalf("err = %v", err)
			}

			if got := readUser(t, path); got != c.in {
				t.Errorf("file changed: %q", got)
			}

			entries, _ := os.ReadDir(filepath.Dir(path))
			if len(entries) != 1 {
				t.Errorf("temporary files left: %v", entries)
			}
		})
	}
}

func TestSetUserKeysBounds(t *testing.T) {
	path := writeUser(t, "")
	if err := os.Truncate(path, MaxUserFileBytes+1); err != nil {
		t.Fatal(err)
	}

	if err := SetUserKeys(path, "ui.compose", composeKeys); err == nil {
		t.Error("a file over the bound was edited")
	}

	if err := SetUserKeys(writeUser(t, ""), "ui.compose", []UserKey{{"bad key", "x"}}); err == nil {
		t.Error("a quoted key was written")
	}
}

func TestTOMLValue(t *testing.T) {
	for in, want := range map[any]string{true: "true", "a\"b\\c\n": `"a\"b\\c\u000A"`, "é": `"é"`} {
		if got, err := tomlValue(in); err != nil || got != want {
			t.Errorf("tomlValue(%q) = %q, %v", in, got, err)
		}
	}
}
