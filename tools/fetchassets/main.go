// Command fetchassets refreshes the vendored third-party web assets that
// internal/editor embeds: it downloads the pinned releases, verifies their
// published digests, and writes the needed files gzip-compressed. It needs no
// Node.js.
//
// It is a maintainer tool (`make update-assets`). Builds and CI never run it:
// the output is committed, so building bqui makes no network calls outside
// GOPROXY.
//
//   - Monaco editor (MIT): the AMD "min/vs" build. Language services bqui
//     never uses (TypeScript, CSS, HTML workers) are skipped; Monaco only
//     loads them when a model of that language exists.
//   - Fira Code (SIL OFL 1.1): the Regular and Bold WOFF2 files of the
//     release, which keep the ligatures (calt). Fira Code has no italic, so
//     WebKit slants Regular for italic tokens. The release zip holds no
//     license, so the OFL text comes from the repository at the same tag.
//
// License and notice files are extracted next to the assets. Every
// vendored file's SHA-256 goes to vendored.sha256 beside this tool, which
// TestVendoredAssetsMatchPins checks against the tree.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// asset is one pinned download. Bump version, url and digest together, run
// `make update-assets`, then review and commit internal/editor/web.
type asset struct {
	name    string
	version string
	url     string
	digest  string // "sha512-<base64>" (npm integrity) or "sha256:<hex>" (GitHub)
	format  string // "tgz" or "zip"
	dir     string // output directory under -web
	// pick maps an archive entry to its output path (relative to dir).
	pick func(entry string) (string, bool)
	// filter, if set, sees every picked file (output path → contents)
	// before any is written, and may delete some.
	filter func(files map[string][]byte) error
	// files are single files downloaded next to the archive's, each pinned
	// by its own digest (a license the archive leaves out).
	files []sideFile
}

// sideFile is one pinned file download written to dir/name.
type sideFile struct {
	url, digest, name string
}

var assets = []asset{
	{
		name:    "monaco-editor",
		version: "0.58.0",
		url:     "https://registry.npmjs.org/monaco-editor/-/monaco-editor-0.58.0.tgz",
		digest:  "sha512-Lj5hlfT4zdM5GSG9VxTHslWnwibGBvO6d9Mq/+9zmb1CkTZnib4+uAZUKl1zg+tMHRgY2OGax6hHKZNBtldR1g==",
		format:  "tgz",
		dir:     "monaco",
		pick:    pickMonaco,
		filter:  keepLanguages("sql"),
	},
	{
		// The release publishes no digest; these were taken on 2026-11-29.
		name:    "Fira Code",
		version: "6.2",
		url:     "https://github.com/tonsky/FiraCode/releases/download/6.2/Fira_Code_v6.2.zip",
		digest:  "sha256:0949915ba8eb24d89fd93d10a7ff623f42830d7c5ffc3ecbf960e4ecad3e3e79",
		format:  "zip",
		dir:     "fonts",
		pick:    pickFont,
		files: []sideFile{{
			url:    "https://raw.githubusercontent.com/tonsky/FiraCode/6.2/LICENSE",
			digest: "sha256:1d41e10031ab125302780a05ec4c91d218e47db0c7e37cf315cce5e608cdc25c",
			name:   "LICENSE",
		}},
	},
}

// monacoSkipped are path prefixes (relative to min/vs/) left out of the bundle.
var monacoSkipped = []string{
	"language/typescript/", "language/css/", "language/html/",
	"assets/ts.worker-", "assets/css.worker-", "assets/html.worker-",
	// The JSON language service and worker: bqui creates only SQL models.
	"language/json/", "assets/json.worker-",
	// The ESM bundler's editor worker; the AMD build loads
	// assets/editor.worker-* instead.
	"assets/editorWebWorkerMain-",
	// UI translations: bqui-editor.js sets English, which is built in.
	"nls/lang/",
}

func pickMonaco(entry string) (string, bool) {
	switch entry {
	case "package/LICENSE":
		return "LICENSE", true
	case "package/ThirdPartyNotices.txt":
		return "ThirdPartyNotices.txt", true
	}

	const prefix = "package/min/vs/"
	if !strings.HasPrefix(entry, prefix) || strings.HasSuffix(entry, ".d.ts") {
		return "", false
	}

	rel := strings.TrimPrefix(entry, prefix)
	for _, p := range monacoSkipped {
		if strings.HasPrefix(rel, p) {
			return "", false
		}
	}

	return "vs/" + rel, true
}

func pickFont(entry string) (string, bool) {
	switch entry {
	case "woff2/FiraCode-Regular.woff2", "woff2/FiraCode-Bold.woff2":
		return path.Base(entry), true
	}

	return "", false
}

const (
	maxDownload = 64 << 20
	// maxPicked bounds the uncompressed files one archive contributes.
	maxPicked   = 256 << 20
	stampFile   = "VERSION"
	dirPerm     = 0o755
	filePerm    = 0o644
	httpTimeout = 60 * time.Second
)

var (
	maxFile    int64 = 32 << 20
	httpClient       = &http.Client{Timeout: httpTimeout}
)

var (
	errDigest  = errors.New("fetchassets: digest mismatch")
	errUnsafe  = errors.New("fetchassets: refusing to replace directory")
	errMissing = errors.New("fetchassets: expected files missing from archive")
	errTooBig  = errors.New("fetchassets: archive too large")
)

func main() {
	web := flag.String("web", "web", "the embedded web directory (internal/editor/web)")
	force := flag.Bool("force", false, "re-download even if the stamps match")
	sums := flag.String("sums", filepath.Join("tools", "fetchassets", sumsFile), "the file that records every vendored file's SHA-256")
	flag.Parse()

	fetched := map[string]bool{}

	for _, a := range assets {
		got, err := fetch(a, *web, *force)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		fetched[a.dir] = got
	}

	if err := updateSums(*web, *sums, fetched); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// fetch downloads, verifies and writes asset a under web unless its stamp
// already names the pinned release (and force is off); it reports
// whether it did.
func fetch(a asset, web string, force bool) (bool, error) {
	out := filepath.Join(web, a.dir)
	stamp := a.version + " " + a.digest

	if !force {
		if b, err := os.ReadFile(filepath.Join(out, stampFile)); err == nil && strings.TrimSpace(string(b)) == stamp {
			return false, nil
		}
	}

	data, err := download(a.url)
	if err != nil {
		return false, err
	}

	if err = verify(data, a.digest); err != nil {
		return false, fmt.Errorf("%s: %w", a.name, err)
	}

	// Only ever replace a directory that is clearly ours: web/<dir>.
	if filepath.Base(filepath.Clean(web)) != "web" {
		return false, fmt.Errorf("%w %q (expected .../web/%s)", errUnsafe, out, a.dir)
	}

	if err = os.RemoveAll(out); err != nil {
		return false, fmt.Errorf("fetchassets: %w", err)
	}

	n, size, err := extract(a, data, out)
	if err != nil {
		return false, err
	}

	for _, f := range a.files {
		body, err := download(f.url)
		if err != nil {
			return false, err
		}

		if verr := verify(body, f.digest); verr != nil {
			return false, fmt.Errorf("%s %s: %w", a.name, f.name, verr)
		}

		written, err := writeGzip(filepath.Join(out, f.name+".gz"), bytes.NewReader(body))
		if err != nil {
			return false, err
		}

		n++
		size += written
	}

	fmt.Fprintf(os.Stderr, "fetchassets: %s %s: %d files, %.1f MiB compressed\n", a.name, a.version, n, float64(size)/(1<<20))

	if err := os.WriteFile(filepath.Join(out, stampFile), []byte(stamp+"\n"), filePerm); err != nil {
		return false, fmt.Errorf("fetchassets: %w", err)
	}

	return true, nil
}

func download(url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("fetchassets: %w", err)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetchassets: download %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetchassets: download %s: HTTP %d", url, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, fmt.Errorf("fetchassets: download %s: %w", url, err)
	}

	if int64(len(body)) > maxDownload {
		return nil, fmt.Errorf("%w: %s exceeds %d MiB", errTooBig, url, maxDownload>>20)
	}

	return body, nil
}

func verify(data []byte, want string) error {
	var got string

	switch {
	case strings.HasPrefix(want, "sha512-"):
		sum := sha512.Sum512(data)
		got = "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	case strings.HasPrefix(want, "sha256:"):
		sum := sha256.Sum256(data)
		got = "sha256:" + hex.EncodeToString(sum[:])
	default:
		return fmt.Errorf("%w: unsupported digest %q", errDigest, want)
	}

	if got != want {
		return fmt.Errorf("%w: got %s", errDigest, got)
	}

	return nil
}

type entryFunc func(name string, r io.Reader) error

// extract writes the archive entries a picks under out, gzip-compressed,
// after a's filter has seen them all.
func extract(a asset, data []byte, out string) (files int, compressed int64, err error) {
	picked := map[string][]byte{}
	total := 0
	collect := func(name string, r io.Reader) error {
		rel, ok := a.pick(name)
		if !ok {
			return nil
		}

		rel = path.Clean(rel)
		if rel == "." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			return nil
		}

		body, rerr := io.ReadAll(io.LimitReader(r, maxFile+1))
		if rerr != nil {
			return fmt.Errorf("fetchassets: %s: %w", name, rerr)
		}

		if int64(len(body)) > maxFile {
			return fmt.Errorf("%w: %s exceeds %d bytes", errTooBig, name, maxFile)
		}

		if total += len(body); total > maxPicked {
			return fmt.Errorf("%w: %s picks more than %d MiB", errTooBig, a.name, maxPicked>>20)
		}

		picked[rel] = body

		return nil
	}

	switch a.format {
	case "tgz":
		err = walkTarGz(data, collect)
	case "zip":
		err = walkZip(data, collect)
	default:
		err = fmt.Errorf("fetchassets: unknown format %q", a.format)
	}

	if err == nil && len(picked) == 0 {
		err = fmt.Errorf("%w: %s", errMissing, a.name)
	}

	if err == nil && a.filter != nil {
		err = a.filter(picked)
	}

	if err != nil {
		return 0, 0, err
	}

	for rel, body := range picked {
		n, werr := writeGzip(filepath.Join(out, filepath.FromSlash(rel)+".gz"), bytes.NewReader(body))
		if werr != nil {
			return files, compressed, werr
		}

		files++
		compressed += n
	}

	return files, compressed, nil
}

// monacoRegistry is Monaco's basic-languages registry: each language's id
// and the chunk its loader requires.
const monacoRegistry = "vs/basic-languages/monaco.contribution.js"

// keepLanguages returns a Monaco filter that drops the syntax-mode chunk of
// every language in the registry except keep. bqui creates models of those
// languages only, and the standalone editor has no command that changes a
// model's language, so the other chunks are never loaded. A chunk that any
// other kept file also names stays.
func keepLanguages(keep ...string) func(map[string][]byte) error {
	return func(files map[string][]byte) error {
		reg, ok := files[monacoRegistry]
		if !ok {
			return fmt.Errorf("%w: %s", errMissing, monacoRegistry)
		}

		drop, err := otherLanguageChunks(languageChunks(reg), keep)
		if err != nil {
			return err
		}

		keepShared(files, drop)

		for chunk := range drop {
			delete(files, chunk+".js")
		}

		fmt.Fprintf(os.Stderr, "fetchassets: Monaco: left out %d syntax modes, kept %v\n", len(drop), keep)

		return nil
	}
}

// otherLanguageChunks returns the chunks of the registry's languages other
// than keep, less any chunk a kept language also uses.
func otherLanguageChunks(chunks map[string]string, keep []string) (map[string]bool, error) {
	drop := map[string]bool{}

	for lang, chunk := range chunks {
		if !slices.Contains(keep, lang) {
			drop[chunk] = true
		}
	}

	for _, lang := range keep {
		chunk, ok := chunks[lang]
		if !ok {
			return nil, fmt.Errorf("%w: language %q in %s", errMissing, lang, monacoRegistry)
		}

		delete(drop, chunk)
	}

	return drop, nil
}

// keepShared removes from drop every chunk that a file staying in files
// names, so a module shared with the core is never left out.
func keepShared(files map[string][]byte, drop map[string]bool) {
	for rel, body := range files {
		if rel == monacoRegistry || drop[strings.TrimSuffix(rel, ".js")] {
			continue
		}

		for chunk := range drop {
			if bytes.Contains(body, []byte(path.Base(chunk))) {
				delete(drop, chunk)
			}
		}
	}
}

// languageChunks maps each language id in Monaco's basic-languages registry
// to the chunk its loader requires, as an output path without ".js"
// ("vs/sql-32GpJSV2"). Each registration reads i({id:"sql",…,loader:…
// a(["../sql-32GpJSV2"],…)}).
func languageChunks(registry []byte) map[string]string {
	out := map[string]string{}

	for _, seg := range strings.Split(string(registry), `{id:"`)[1:] {
		id, rest, ok := strings.Cut(seg, `"`)
		if !ok {
			continue
		}

		_, after, ok := strings.Cut(rest, `["../`)
		if !ok {
			continue
		}

		if chunk, _, ok := strings.Cut(after, `"]`); ok {
			out[id] = "vs/" + chunk
		}
	}

	return out
}

func walkTarGz(data []byte, fn entryFunc) error {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("fetchassets: %w", err)
	}

	tr := tar.NewReader(zr)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("fetchassets: tar: %w", err)
		}

		if hdr.Typeflag == tar.TypeReg {
			if err := fn(hdr.Name, tr); err != nil {
				return err
			}
		}
	}
}

func walkZip(data []byte, fn entryFunc) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("fetchassets: zip: %w", err)
	}

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("fetchassets: zip %s: %w", f.Name, err)
		}

		err = fn(f.Name, rc)
		_ = rc.Close()

		if err != nil {
			return err
		}
	}

	return nil
}

func writeGzip(dst string, r io.Reader) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), dirPerm); err != nil {
		return 0, fmt.Errorf("fetchassets: %w", err)
	}

	var buf bytes.Buffer

	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return 0, fmt.Errorf("fetchassets: %w", err)
	}

	if _, err := io.Copy(zw, r); err != nil {
		return 0, fmt.Errorf("fetchassets: %s: %w", dst, err)
	}

	if err := zw.Close(); err != nil {
		return 0, fmt.Errorf("fetchassets: %w", err)
	}

	if err := os.WriteFile(dst, buf.Bytes(), filePerm); err != nil {
		return 0, fmt.Errorf("fetchassets: %w", err)
	}

	return int64(buf.Len()), nil
}

// updateSums checks the tree under web against the sums file at dst and
// records the files of the assets in fetched there (newSums), with git's
// checkout mode like the vendored files. A missing file counts as empty.
func updateSums(web, dst string, fetched map[string]bool) error {
	data, err := os.ReadFile(dst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("fetchassets: %w", err)
	}

	old, err := parseSums(data)
	if err != nil {
		return err
	}

	sums, err := newSums(web, old, fetched)
	if err != nil {
		return err
	}

	return os.WriteFile(dst, formatSums(sums), filePerm)
}

// writeSums records every vendored file under web in the sums file at
// dst, as the test's -write-sums does once for a list that predates the
// tree.
func writeSums(web, dst string) error {
	sums, err := treeSums(web)
	if err != nil {
		return err
	}

	return os.WriteFile(dst, formatSums(sums), filePerm)
}
