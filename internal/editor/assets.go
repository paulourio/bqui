// Package editor hosts the Monaco-based SQL editor: embedded web assets and
// the bridge that relays LSP traffic between Monaco's built-in LSP client and
// the in-process bqls server. Nothing here imports AppKit.
package editor

import (
	"bytes"
	"compress/gzip"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path"
	"strings"
	"sync"
)

// web holds index.html, bqui-editor.js, the gzip-compressed Monaco build
// under monaco/ and the editor font under fonts/. The third-party files are
// vendored (committed) so builds never download anything outside GOPROXY;
// `make update-assets` refreshes them deliberately (see tools/fetchassets).
//
//go:embed all:web
var web embed.FS

// ErrNotFound is returned for unknown asset paths.
var ErrNotFound = errors.New("editor: asset not found")

// maxMissPaths bounds the missed paths Misses keeps; the count keeps going.
const maxMissPaths = 16

// misses records asset requests Open could not serve. fetchassets leaves
// out the Monaco files bqui never loads, so a miss means one of them was
// needed after all; the smoke test fails on any.
var misses struct {
	sync.Mutex

	n     int
	paths []string // the most recent, at most maxMissPaths
}

// Misses reports how many asset requests found no file, and the most
// recent missed paths (at most 16).
func Misses() (int, []string) {
	misses.Lock()
	defer misses.Unlock()

	return misses.n, append([]string(nil), misses.paths...)
}

func recordMiss(p string) {
	misses.Lock()
	defer misses.Unlock()

	misses.n++
	if len(misses.paths) == maxMissPaths {
		misses.paths = misses.paths[1:]
	}

	misses.paths = append(misses.paths, p)
}

// Asset is one servable file.
type Asset struct {
	Body        []byte
	ContentType string
}

// Open returns the asset at urlPath (e.g. "/index.html",
// "/monaco/vs/loader.js"), transparently decompressing embedded .gz files.
// The compressed files themselves are not served: a path ending in .gz is
// ErrNotFound, and counted as a miss.
func Open(urlPath string) (Asset, error) {
	p := path.Clean("/" + urlPath)
	if p == "/" {
		p = "/index.html"
	}

	if strings.HasSuffix(p, ".gz") {
		recordMiss(p)

		return Asset{}, fmt.Errorf("%w: %s", ErrNotFound, p)
	}

	name := "web" + p

	body, err := web.ReadFile(name)
	if err != nil {
		gz, gzErr := web.ReadFile(name + ".gz")
		if gzErr != nil {
			recordMiss(p)

			return Asset{}, fmt.Errorf("%w: %s", ErrNotFound, p)
		}

		if body, err = gunzip(gz); err != nil {
			return Asset{}, fmt.Errorf("editor: %s: %w", p, err)
		}
	}

	return Asset{Body: body, ContentType: contentType(p)}, nil
}

// MonacoVersion returns the vendored Monaco version stamp, or "" if the
// assets are missing.
func MonacoVersion() string { return stamp("web/monaco/VERSION") }

// FontVersion returns the embedded editor font stamp, or "".
func FontVersion() string { return stamp("web/fonts/VERSION") }

func stamp(name string) string {
	b, err := fs.ReadFile(web, name)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(b))
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	return io.ReadAll(zr)
}

func contentType(p string) string {
	switch path.Ext(p) {
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".json":
		return "application/json"
	case ".ttf":
		return "font/ttf"
	case ".woff2":
		return "font/woff2"
	}

	if t := mime.TypeByExtension(path.Ext(p)); t != "" {
		return t
	}

	return "application/octet-stream"
}
