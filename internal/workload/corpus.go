package workload

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// Bounds of a corpus read by Corpus: its files are bqlang's test data,
// but the folder is given at run time, so it is read with limits.
const (
	maxCorpusFiles     = 512
	maxCorpusFileBytes = 1 << 20
)

// Corpus rebuilds the document of bqlang's BenchmarkEditorCorpusDocument
// from its e2e/testdata/bqlint_corpus folder dir: every file of
// anti_patterns, compliant and examples, repeated until it holds at least
// n statements (n at least 1). It writes the corpus schemas to schemaDir with a size each
// (table i gets i+1 GiB), so bqpls prices most statements when schemaDir
// is one of its schema dirs. Probes use it to measure full republishes at
// the scale bqlang reports (docs/ROADMAP.md, bqlang delta protocol).
func Corpus(dir string, n int, schemaDir string) (string, error) {
	if n < 1 {
		return "", fmt.Errorf("workload: corpus of %d statements, want at least 1", n)
	}

	schemas, err := corpusFiles(filepath.Join(dir, "schemas", "*.json"))
	if err != nil {
		return "", err
	}

	if len(schemas) == 0 {
		return "", fmt.Errorf("workload: no schemas in %s", dir)
	}

	for i, f := range schemas {
		if err := sizeSchema(f, filepath.Join(schemaDir, filepath.Base(f)), int64(i+1)<<30); err != nil {
			return "", err
		}
	}

	var one strings.Builder

	for _, sub := range []string{"anti_patterns", "compliant", "examples"} {
		files, err := corpusFiles(filepath.Join(dir, sub, "*.sql"))
		if err != nil {
			return "", err
		}

		for _, f := range files {
			data, err := readCorpusFile(f)
			if err != nil {
				return "", err
			}

			one.WriteString(strings.TrimRight(string(data), "\n; "))
			one.WriteString(";\n\n")
		}
	}

	// A statement ends with ";\n", and each file with ";\n\n".
	perCopy := strings.Count(one.String(), ";\n")
	if perCopy == 0 {
		return "", fmt.Errorf("workload: no statements in %s", dir)
	}

	return strings.Repeat(one.String(), (n+perCopy-1)/perCopy), nil
}

func corpusFiles(pattern string) ([]string, error) {
	files, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}

	if len(files) > maxCorpusFiles {
		return nil, fmt.Errorf("workload: %d files match %s, over the %d limit", len(files), pattern, maxCorpusFiles)
	}

	return files, nil
}

func readCorpusFile(path string) ([]byte, error) {
	return fsbound.ReadFile(path, maxCorpusFileBytes)
}

// sizeSchema copies the table schema at src to dst with numBytes set.
func sizeSchema(src, dst string, numBytes int64) error {
	data, err := readCorpusFile(src)
	if err != nil {
		return err
	}

	var table map[string]any
	if jerr := json.Unmarshal(data, &table); jerr != nil {
		return fmt.Errorf("workload: %s: %w", src, jerr)
	}

	table["numBytes"] = strconv.FormatInt(numBytes, 10)

	out, err := json.Marshal(table)
	if err != nil {
		return err
	}

	return os.WriteFile(dst, out, 0o600)
}
