package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/fsbound"
)

// sumsFile lists the SHA-256 of every vendored file, one
// "<hex>  <dir>/<path>" line per file (sha256sum's format), relative to
// the web directory and sorted by path. It lives beside this tool, not in
// the embedded tree, so the app does not ship it. main records an asset's
// files there only after downloading and verifying its release; an asset
// it leaves alone must still match its recorded files.
// TestVendoredAssetsMatchPins compares the whole list with the tree.
const sumsFile = "vendored.sha256"

// forceHint is the command that downloads every pinned release again and
// records its files.
const forceHint = "make update-assets FORCE=1"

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
		if err := assetSums(web, a, sums); err != nil {
			return nil, err
		}
	}

	return sums, nil
}

// assetSums adds the hash of every file under web/<a.dir> to sums, keyed
// by its slash path relative to web.
func assetSums(web string, a asset, sums map[string]string) error {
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
		return fmt.Errorf("fetchassets: %w", err)
	}

	if truncated {
		return fmt.Errorf("fetchassets: %s holds more than %d entries or %d levels", root, sumsLimits.MaxEntries, sumsLimits.MaxDepth)
	}

	return nil
}

// pinnedSums returns the entries of sums under an asset's dir.
func pinnedSums(sums map[string]string, a asset) map[string]string {
	out := map[string]string{}

	for p, h := range sums {
		if strings.HasPrefix(p, a.dir+"/") {
			out[p] = h
		}
	}

	return out
}

// newSums returns the sums file's next contents: the files of each asset
// in fetched (downloaded and verified this run) as they are now, and for
// every other asset the entries of old, which its files must still match.
// A changed file under an asset left alone is an error naming the
// command that downloads it again: recording it would pin the change.
func newSums(web string, old map[string]string, fetched map[string]bool) (map[string]string, error) {
	sums := map[string]string{}

	for _, a := range assets {
		cur := map[string]string{}
		if err := assetSums(web, a, cur); err != nil {
			return nil, err
		}

		if fetched[a.dir] {
			maps.Copy(sums, cur)

			continue
		}

		want := pinnedSums(old, a)
		if len(want) == 0 {
			return nil, fmt.Errorf("fetchassets: %s has no recorded files in %s; run %s", a.name, sumsFile, forceHint)
		}

		if d := diffSums(want, cur); len(d) > 0 {
			return nil, fmt.Errorf("fetchassets: %s matches its pinned release stamp but not its recorded files (%s); run %s",
				a.name, strings.Join(d, ", "), forceHint)
		}

		maps.Copy(sums, want)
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
