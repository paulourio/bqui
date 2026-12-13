package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	webFlag = flag.String("web", "", "vendored web directory to check instead of internal/editor/web")
	// -write-sums records the committed tree in vendored.sha256. Only for
	// a sums file that predates the tree; make update-assets writes it.
	writeSumsFlag = flag.Bool("write-sums", false, "rewrite vendored.sha256 from the vendored tree")
)

// TestVendoredAssetsMatchPins fails when the committed assets under
// internal/editor/web drift from the pins above or from vendored.sha256:
// a stamp that names another release, or any vendored file extra,
// missing or changed (run make update-assets).
func TestVendoredAssetsMatchPins(t *testing.T) {
	web := *webFlag
	if web == "" {
		web = filepath.Join("..", "..", "internal", "editor", "web")
	}

	if _, err := os.Stat(filepath.Join(web, "index.html")); err != nil {
		t.Skip("source tree not available (test binary run outside the repo)")
	}

	for _, a := range assets {
		b, err := os.ReadFile(filepath.Join(web, a.dir, stampFile))
		if err != nil {
			t.Fatalf("%s: vendored stamp missing: %v", a.name, err)
		}

		if got, want := strings.TrimSpace(string(b)), a.version+" "+a.digest; got != want {
			t.Errorf("%s: vendored %q, pinned %q; run make update-assets", a.name, got, want)
		}
	}

	if *writeSumsFlag {
		if err := writeSums(web, sumsFile); err != nil {
			t.Fatal(err)
		}
	}

	pinned, err := os.ReadFile(sumsFile)
	if err != nil {
		t.Fatal(err)
	}

	want, err := parseSums(pinned)
	if err != nil {
		t.Fatal(err)
	}

	got, err := treeSums(web)
	if err != nil {
		t.Fatal(err)
	}

	if len(want) == 0 {
		t.Fatalf("%s lists no file", sumsFile)
	}

	for _, d := range diffSums(want, got) {
		t.Errorf("vendored file %s against %s; run %s to download the pinned releases again", d, sumsFile, forceHint)
	}
}

// TestNewSumsKeepsPinsOfAssetsLeftAlone: an update that downloads nothing
// (stamps match, no -force) refuses a changed file instead of recording
// it, and records only the assets it downloaded. Control: the unchanged
// tree passes and keeps its pins.
func TestNewSumsKeepsPinsOfAssetsLeftAlone(t *testing.T) {
	web := t.TempDir()
	put := func(rel, body string) {
		p := filepath.Join(web, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	put("monaco/vs/loader.js.gz", "loader")
	put("fonts/LICENSE.gz", "ofl")

	old, err := treeSums(web)
	if err != nil {
		t.Fatal(err)
	}

	same, err := newSums(web, old, map[string]bool{})
	if err != nil || !maps.Equal(same, old) {
		t.Fatalf("unchanged tree: %v, %v; want the old pins", same, err)
	}

	put("monaco/vs/loader.js.gz", "tampered")

	if _, terr := newSums(web, old, map[string]bool{}); terr == nil || !strings.Contains(terr.Error(), forceHint) {
		t.Errorf("changed file under an asset left alone: err=%v, want a refusal naming %q", terr, forceHint)
	}

	if _, nerr := newSums(web, nil, map[string]bool{}); nerr == nil {
		t.Error("no recorded files: accepted")
	}

	// Downloaded this run: the tree as it is now is recorded; the other
	// asset keeps its pin.
	put("fonts/LICENSE.gz", "changed too")

	got, err := newSums(web, old, map[string]bool{"monaco": true})
	if err == nil {
		t.Errorf("fonts changed but not downloaded: recorded %v", got)
	}

	put("fonts/LICENSE.gz", "ofl")

	got, err = newSums(web, old, map[string]bool{"monaco": true})
	if err != nil {
		t.Fatal(err)
	}

	if got["monaco/vs/loader.js.gz"] == old["monaco/vs/loader.js.gz"] || got["fonts/LICENSE.gz"] != old["fonts/LICENSE.gz"] {
		t.Errorf("recorded %v from old %v", got, old)
	}
}

// TestDiffSums: a file added, removed or changed under an asset folder
// shows in the diff, and an unchanged tree shows nothing.
func TestDiffSums(t *testing.T) {
	web := t.TempDir()
	put := func(rel, body string) {
		p := filepath.Join(web, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	put("monaco/vs/loader.js.gz", "loader")
	put("monaco/VERSION", "v")
	put("fonts/LICENSE.gz", "ofl")
	put("index.html", "not an asset")

	sums, err := treeSums(web)
	if err != nil {
		t.Fatal(err)
	}

	pinned, err := parseSums(formatSums(sums))
	if err != nil {
		t.Fatal(err)
	}

	if len(pinned) != 3 {
		t.Fatalf("pinned %v, want the 3 asset files", pinned)
	}

	// Control: the same tree has no difference.
	if d := diffSums(pinned, sums); len(d) != 0 {
		t.Fatalf("unchanged tree: %v", d)
	}

	put("monaco/vs/loader.js.gz", "loadeR")
	put("monaco/vs/extra.js.gz", "x")

	if rerr := os.Remove(filepath.Join(web, "fonts", "LICENSE.gz")); rerr != nil {
		t.Fatal(rerr)
	}

	got, err := treeSums(web)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"missing fonts/LICENSE.gz", "extra monaco/vs/extra.js.gz", "changed monaco/vs/loader.js.gz"}
	if d := diffSums(pinned, got); !slices.Equal(d, want) {
		t.Errorf("diff = %q, want %q", d, want)
	}

	if _, err := parseSums([]byte("abc  monaco/x\n")); err == nil {
		t.Error("parseSums accepted a short digest")
	}
}

func TestPickers(t *testing.T) {
	cases := []struct {
		pick  func(string) (string, bool)
		entry string
		want  string
		ok    bool
	}{
		{pickMonaco, "package/min/vs/loader.js", "vs/loader.js", true},
		{pickMonaco, "package/LICENSE", "LICENSE", true},
		{pickMonaco, "package/min/vs/language/typescript/ts.worker.js", "", false},
		{pickMonaco, "package/esm/vs/editor/editor.api.js", "", false},
		{pickFont, "woff2/FiraCode-Regular.woff2", "FiraCode-Regular.woff2", true},
		{pickFont, "woff2/FiraCode-Bold.woff2", "FiraCode-Bold.woff2", true},
		{pickFont, "woff2/FiraCode-Light.woff2", "", false},
		{pickFont, "ttf/FiraCode-Regular.ttf", "", false},
		{pickFont, "README.txt", "", false},
	}

	for _, c := range cases {
		if got, ok := c.pick(c.entry); got != c.want || ok != c.ok {
			t.Errorf("pick(%q) = %q, %v", c.entry, got, ok)
		}
	}
}

// registry mimics Monaco's basic-languages/monaco.contribution.js.
const registry = `define("vs/basic-languages/monaco.contribution",[],(function(a,t){` +
	`i({id:"abap",extensions:[".abap"],loader:()=>new Promise((e,s)=>a(["../abap-D-t0cyap"],e,s))}),` +
	`i({id:"sql",extensions:[".sql"],loader:()=>new Promise((e,s)=>a(["../sql-32GpJSV2"],e,s))}),` +
	`i({id:"mysql",extensions:[],loader:()=>new Promise((e,s)=>a(["../mysql-CdtbpvbG"],e,s))}),` +
	`i({id:"html",extensions:[".html"],loader:()=>new Promise((e,s)=>a(["../html-Shared1"],e,s))})}));`

func TestLanguageChunks(t *testing.T) {
	got := languageChunks([]byte(registry))
	want := map[string]string{
		"abap": "vs/abap-D-t0cyap", "sql": "vs/sql-32GpJSV2",
		"mysql": "vs/mysql-CdtbpvbG", "html": "vs/html-Shared1",
	}

	if len(got) != len(want) {
		t.Fatalf("languageChunks = %v, want %v", got, want)
	}

	for id, chunk := range want {
		if got[id] != chunk {
			t.Errorf("%s: %q, want %q", id, got[id], chunk)
		}
	}
}

// TestKeepLanguages checks that the other languages' chunks go, that the
// kept language's chunk and the core stay, and that a chunk a kept file
// also names stays (html-Shared1 is required by the editor core here).
func TestKeepLanguages(t *testing.T) {
	files := map[string][]byte{
		"vs/basic-languages/monaco.contribution.js": []byte(registry),
		"vs/abap-D-t0cyap.js":                       []byte("abap"),
		"vs/sql-32GpJSV2.js":                        []byte("sql"),
		"vs/mysql-CdtbpvbG.js":                      []byte("mysql"),
		"vs/html-Shared1.js":                        []byte("html"),
		"vs/editor-X.js":                            []byte(`require(["./html-Shared1"])`),
	}

	if err := keepLanguages("sql")(files); err != nil {
		t.Fatal(err)
	}

	for _, gone := range []string{"vs/abap-D-t0cyap.js", "vs/mysql-CdtbpvbG.js"} {
		if _, ok := files[gone]; ok {
			t.Errorf("%s kept, want it left out", gone)
		}
	}

	for _, kept := range []string{"vs/sql-32GpJSV2.js", "vs/html-Shared1.js", "vs/editor-X.js", "vs/basic-languages/monaco.contribution.js"} {
		if _, ok := files[kept]; !ok {
			t.Errorf("%s left out, want it kept", kept)
		}
	}
}

// TestKeepLanguagesFails checks that a Monaco layout the filter cannot read
// stops the update instead of shipping a bundle without SQL.
func TestKeepLanguagesFails(t *testing.T) {
	if err := keepLanguages("sql")(map[string][]byte{"vs/loader.js": nil}); !errors.Is(err, errMissing) {
		t.Errorf("no registry: %v, want errMissing", err)
	}

	files := map[string][]byte{"vs/basic-languages/monaco.contribution.js": []byte(registry)}
	if err := keepLanguages("bigquery")(files); !errors.Is(err, errMissing) {
		t.Errorf("unknown language: %v, want errMissing", err)
	}
}

func makeTestTarGz(t *testing.T, name string, payload []byte) []byte {
	t.Helper()

	var buf bytes.Buffer

	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(payload))}); err != nil {
		t.Fatal(err)
	}

	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}

	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

func TestExtractMaxFileBoundAndHTTPTimeout(t *testing.T) {
	if httpClient.Timeout != 60*time.Second {
		t.Errorf("httpClient.Timeout = %v, want 60s", httpClient.Timeout)
	}

	orig := maxFile
	maxFile = 64
	t.Cleanup(func() { maxFile = orig })

	a := asset{
		name:   "test",
		format: "tgz",
		pick:   func(e string) (string, bool) { return e, true },
	}

	// Control: payload exactly at maxFile succeeds.
	at := makeTestTarGz(t, "ok.txt", bytes.Repeat([]byte("a"), 64))
	if files, _, err := extract(a, at, t.TempDir()); err != nil || files != 1 {
		t.Fatalf("extract at cap: files=%d err=%v, want 1, nil", files, err)
	}

	// Over bound: maxFile+1 fails with errTooBig instead of silently truncating.
	over := makeTestTarGz(t, "big.txt", bytes.Repeat([]byte("a"), 65))
	if _, _, err := extract(a, over, t.TempDir()); !errors.Is(err, errTooBig) {
		t.Fatalf("extract over cap: err=%v, want errTooBig", err)
	}
}
