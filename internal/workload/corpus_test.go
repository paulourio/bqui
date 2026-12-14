package workload

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// corpusDir writes a small corpus: one schema and sql files of the given
// statements under examples.
func corpusDir(t *testing.T, sqls ...string) string {
	t.Helper()

	dir := t.TempDir()
	for _, sub := range []string{"schemas", "anti_patterns", "compliant", "examples"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "schemas", "t.json"), []byte(`{"tableReference":{"tableId":"t"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for i, s := range sqls {
		if err := os.WriteFile(filepath.Join(dir, "examples", fmt.Sprintf("%02d.sql", i)), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

func TestCorpus(t *testing.T) {
	dir := corpusDir(t, "SELECT 1;\nSELECT 2;\n", "SELECT 3\n")
	out := t.TempDir()

	text, err := Corpus(dir, 7, out)
	if err != nil {
		t.Fatal(err)
	}

	// Three statements a copy, so 7 needs three copies.
	if got := strings.Count(text, "SELECT 3;"); got != 3 {
		t.Errorf("%d copies, want 3:\n%s", got, text)
	}

	data, err := os.ReadFile(filepath.Join(out, "t.json"))
	if err != nil {
		t.Fatal(err)
	}

	var table map[string]any
	if err := json.Unmarshal(data, &table); err != nil || table["numBytes"] != "1073741824" {
		t.Errorf("sized schema = %s (%v), want numBytes 1 GiB", data, err)
	}
}

// A corpus of fewer than one statement is an error naming the count; one
// statement still gives one copy.
func TestCorpusCount(t *testing.T) {
	dir := corpusDir(t, "SELECT 1;\n")

	for _, n := range []int{-1, 0} {
		_, err := Corpus(dir, n, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d statements", n)) {
			t.Errorf("Corpus(n=%d) err = %v, want an error naming %d", n, err, n)
		}
	}

	text, err := Corpus(dir, 1, t.TempDir())
	if err != nil || strings.Count(text, "SELECT 1;") != 1 {
		t.Errorf("Corpus(n=1) = %q, %v, want one copy", text, err)
	}
}

func TestCorpusBounds(t *testing.T) {
	t.Run("file at and over the size limit", func(t *testing.T) {
		dir := corpusDir(t, "SELECT 1;\n")
		path := filepath.Join(dir, "examples", "00.sql")

		if err := os.Truncate(path, maxCorpusFileBytes); err != nil {
			t.Fatal(err)
		}

		if _, err := Corpus(dir, 1, t.TempDir()); err != nil {
			t.Errorf("at the limit: %v", err)
		}

		if err := os.Truncate(path, maxCorpusFileBytes+1); err != nil {
			t.Fatal(err)
		}

		if _, err := Corpus(dir, 1, t.TempDir()); err == nil {
			t.Error("over the limit: no error")
		}
	})

	t.Run("files at and over the count limit", func(t *testing.T) {
		sqls := make([]string, maxCorpusFiles)
		for i := range sqls {
			sqls[i] = "SELECT 1;"
		}

		dir := corpusDir(t, sqls[:maxCorpusFiles-1]...)
		if err := os.WriteFile(filepath.Join(dir, "examples", "zz.sql"), []byte("SELECT 1;"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := Corpus(dir, 1, t.TempDir()); err != nil {
			t.Errorf("at the limit: %v", err)
		}

		if err := os.WriteFile(filepath.Join(dir, "examples", "zzz.sql"), []byte("SELECT 1;"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := Corpus(dir, 1, t.TempDir()); err == nil || !strings.Contains(err.Error(), "limit") {
			t.Errorf("over the limit: %v", err)
		}
	})

	t.Run("no statements", func(t *testing.T) {
		if _, err := Corpus(corpusDir(t), 1, t.TempDir()); err == nil {
			t.Error("no error")
		}
	})
}
