package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// sumsFile lists the SHA-256 of every vendored file, one
// "<hex>  <dir>/<path>" line per file (sha256sum's format), relative to
// the web directory and sorted by path. It lives beside this tool, not in
// the embedded tree, so the app does not ship it. main rewrites it after
// every update; TestVendoredAssetsMatchPins compares it with the tree.
const sumsFile = "vendored.sha256"

// sumsLimits bound the walk of the vendored tree: Monaco's trimmed bundle
// and the fonts hold about 35 files in 4 levels. A walk cut at either
// bound is an error, not a shorter list. (fsbound.Walk leaves out hidden
// and dependency-named folders; the vendored layouts have none.)
var sumsLimits = fsbound.Limits{MaxEntries: 1000, MaxDepth: 8}

// treeSums hashes every file under web/<dir> for each asset's dir,
// keyed by its slash path relative to web.
func treeSums(web string) (map[string]string, error) {
	sums := map[string]string{}

	for _, a := range assets {
		root := filepath.Join(web, a.dir)

		truncated, err := fsbound.Walk(root, sumsLimits, func(p string, _ fs.DirEntry) error {
			rel, err := filepath.Rel(web, p)
			if err != nil {
				return err
			}

			body, err := fsbound.ReadFile(p, maxFile)
			if err != nil {
				return err
			}

			h := sha256.Sum256(body)
			sums[filepath.ToSlash(rel)] = hex.EncodeToString(h[:])

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("fetchassets: %w", err)
		}

		if truncated {
			return nil, fmt.Errorf("fetchassets: %s holds more than %d entries or %d levels", root, sumsLimits.MaxEntries, sumsLimits.MaxDepth)
		}
	}

	return sums, nil
}

// formatSums renders sums in sumsFile's format.
func formatSums(sums map[string]string) []byte {
	var b bytes.Buffer

	for _, p := range slices.Sorted(maps.Keys(sums)) {
		fmt.Fprintf(&b, "%s  %s\n", sums[p], p)
	}

	return b.Bytes()
}

// parseSums reads sumsFile's format.
func parseSums(data []byte) (map[string]string, error) {
	sums := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))

	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if line == "" {
			continue
		}

		sum, p, ok := strings.Cut(line, "  ")
		if !ok || len(sum) != sha256.Size*2 || p == "" || path.Clean(p) != p {
			return nil, fmt.Errorf("fetchassets: %s line %d: malformed %q", sumsFile, n, line)
		}

		if _, dup := sums[p]; dup {
			return nil, fmt.Errorf("fetchassets: %s line %d: %s listed twice", sumsFile, n, p)
		}

		sums[p] = sum
	}

	return sums, sc.Err()
}

// diffSums lists every file that is extra, missing or changed in got
// against the pinned want, sorted by path.
func diffSums(want, got map[string]string) []string {
	var out []string

	for p, w := range want {
		switch g, ok := got[p]; {
		case !ok:
			out = append(out, "missing "+p)
		case g != w:
			out = append(out, "changed "+p)
		}
	}

	for p := range got {
		if _, ok := want[p]; !ok {
			out = append(out, "extra "+p)
		}
	}

	slices.SortFunc(out, func(a, b string) int {
		_, pa, _ := strings.Cut(a, " ")
		_, pb, _ := strings.Cut(b, " ")

		return strings.Compare(pa, pb)
	})

	return out
}

// writeSums records the tree under web in the sums file at dst.
func writeSums(web, dst string) error {
	sums, err := treeSums(web)
	if err != nil {
		return err
	}

	return os.WriteFile(dst, formatSums(sums), filePerm)
}
