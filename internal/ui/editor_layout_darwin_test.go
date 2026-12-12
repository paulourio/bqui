//go:build darwin

package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/formatter"
	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/editor"
	"github.com/paulourio/bqui/internal/store"
)

func newTestLayoutPane(t *testing.T, layoutOpts func() *formatter.PrintOptions) (*EditorPane, <-chan editor.LayoutReply) {
	t.Helper()

	replies := make(chan editor.LayoutReply, 8)
	bridge, err := editor.New(editor.Options{
		LSP:      lsp.ServerOptions{DefaultLSPOptions: bqconfig.DefaultLSPOptions()},
		Schedule: func(fn func()) bool { fn(); return true },
		Eval: func(js string) {
			const prefix, suffix = "window.bqui&&window.bqui.recv(", ");"
			if !strings.HasPrefix(js, prefix) || !strings.HasSuffix(js, suffix) {
				return
			}

			var batch []editor.Envelope
			if err := json.Unmarshal([]byte(js[len(prefix):len(js)-len(suffix)]), &batch); err != nil {
				return
			}

			for _, env := range batch {
				var method string
				if env.T != "app" || json.Unmarshal(env.M, &method) != nil || method != "lineLayout" {
					continue
				}

				var r editor.LayoutReply
				if json.Unmarshal(env.P, &r) == nil {
					replies <- r
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("editor.New: %v", err)
	}

	t.Cleanup(func() { _ = bridge.Close() })
	bridge.Receive(`{"t":"app","m":"ready"}`)

	return &EditorPane{
		opts:        EditorOptions{LayoutOptions: layoutOpts},
		Bridge:      bridge,
		layoutSlots: make(chan struct{}, maxLayoutsInFlight),
	}, replies
}

func sendMirrorText(t *testing.T, p *EditorPane, doc string, version int64, text string) {
	t.Helper()

	payload, err := json.Marshal(map[string]any{
		"doc":       doc,
		"line":      0,
		"character": 0,
		"sync": map[string]any{
			"epoch":   1,
			"version": version,
			"text":    text,
		},
	})
	if err != nil {
		t.Fatalf("marshal changed: %v", err)
	}

	p.onChanged(payload)
}

func askLineLayout(t *testing.T, p *EditorPane, replies <-chan editor.LayoutReply, doc string, version int64, text string, lineOff int) editor.LayoutReply {
	t.Helper()

	off16 := len(utf16.Encode([]rune(text[:lineOff])))
	req, err := json.Marshal(editor.LayoutRequest{
		ID:      1,
		Doc:     doc,
		Epoch:   1,
		Version: version,
		Line:    strings.Count(text[:lineOff], "\n"),
		Offset:  off16,
		Mode:    editor.LayoutEnter,
	})
	if err != nil {
		t.Fatalf("marshal lineLayout: %v", err)
	}

	p.onLineLayout(req)

	select {
	case r := <-replies:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for lineLayout reply")
		return editor.LayoutReply{}
	}
}

func TestEditorLayoutDirectives(t *testing.T) {
	baseOpts := formatter.DefaultPrintOptions()
	baseOpts.Indentation = 2

	p, replies := newTestLayoutPane(t, func() *formatter.PrintOptions { return baseOpts })

	t.Run("file directive overrides LayoutOptions", func(t *testing.T) {
		doc := "-- bqlang: format.indentation = 4\nSELECT CASE\n"
		sendMirrorText(t, p, "d1", 1, doc)
		r := askLineLayout(t, p, replies, "d1", 1, doc, strings.LastIndexByte(doc, '\n')+1)
		if !r.OK || !r.Move || r.Column != 11 {
			t.Fatalf("got %+v, want ok=true move=true column=11", r)
		}
	})

	t.Run("per-statement directive", func(t *testing.T) {
		doc := strings.Join([]string{
			"SELECT CASE",
			"",
			"END;",
			"-- bqlang: format.indentation = 4",
			"SELECT CASE",
			"",
		}, "\n")
		sendMirrorText(t, p, "d2", 2, doc)

		r0 := askLineLayout(t, p, replies, "d2", 2, doc, len("SELECT CASE\n"))
		if !r0.OK || r0.Column != 9 {
			t.Fatalf("stmt 0: got %+v, want column=9", r0)
		}

		r1 := askLineLayout(t, p, replies, "d2", 2, doc, strings.LastIndexByte(doc, '\n')+1)
		if !r1.OK || r1.Column != 11 {
			t.Fatalf("stmt 1: got %+v, want column=11", r1)
		}
	})

	t.Run("over 1 MiB preserves top-of-file directive", func(t *testing.T) {
		const filler = "SELECT 1;\n"
		doc := "-- bqlang: format.indentation = 4\n" +
			strings.Repeat(filler, (formatter.MaxLineLayoutBytes+4096)/len(filler)) +
			"SELECT CASE\n"
		sendMirrorText(t, p, "d3", 3, doc)
		r := askLineLayout(t, p, replies, "d3", 3, doc, strings.LastIndexByte(doc, '\n')+1)
		if !r.OK || r.Column != 11 {
			t.Fatalf("got %+v, want column=11", r)
		}
	})

	t.Run("no-directive fast path uses LayoutOptions", func(t *testing.T) {
		custom := formatter.DefaultPrintOptions()
		custom.Indentation = 3
		pCustom, repliesCustom := newTestLayoutPane(t, func() *formatter.PrintOptions { return custom })

		doc := "SELECT CASE\n"
		sendMirrorText(t, pCustom, "d4", 1, doc)
		r := askLineLayout(t, pCustom, repliesCustom, "d4", 1, doc, strings.LastIndexByte(doc, '\n')+1)
		if !r.OK || r.Column != 10 {
			t.Fatalf("got %+v, want column=10", r)
		}
	})

	t.Run("preceding-line tabSize expands in onLineLayout", func(t *testing.T) {
		doc := "\tSELECT a\n\tFROM "
		sendMirrorText(t, p, "d5", 1, doc)
		lineOff := strings.LastIndexByte(doc, '\n') + 1
		req, err := json.Marshal(editor.LayoutRequest{
			ID:      2,
			Doc:     "d5",
			Epoch:   1,
			Version: 1,
			Line:    1,
			Offset:  lineOff,
			Mode:    editor.LayoutWord,
			TabSize: 4,
		})
		if err != nil {
			t.Fatal(err)
		}

		p.onLineLayout(req)
		r := <-replies
		if !r.OK || !r.Move || r.Column != 6 {
			t.Fatalf("tabSize=4 got %+v, want ok=true move=true column=6", r)
		}
	})
}

func TestEditorLayoutOptionsCache(t *testing.T) {
	tmp := t.TempDir()
	lib, err := store.OpenLibrary(filepath.Join(tmp, "libraries"), store.DefaultLibrary)
	if err != nil {
		t.Fatal(err)
	}

	wb1, err := lib.CreateWorkbook("wb1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wb2, err := lib.CreateWorkbook("wb2", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	writeCfg := func(dir string, indent int) string {
		bqlangDir := filepath.Join(dir, ".bqlang")
		if mkErr := os.MkdirAll(bqlangDir, 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		cfgPath := filepath.Join(bqlangDir, "config.toml")
		body := []byte("[format]\nindentation = " + string(rune('0'+indent)) + "\n")
		if wrErr := os.WriteFile(cfgPath, body, 0o600); wrErr != nil {
			t.Fatal(wrErr)
		}
		return cfgPath
	}

	cfg1Path := writeCfg(wb1.Path, 4)
	writeCfg(wb2.Path, 3)

	q1, err := lib.CreateQuery(wb1.Name, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	q2, err := lib.CreateQuery(wb2.Name, "SELECT 2")
	if err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(filepath.Join(tmp, "bqui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	ws, err := app.OpenWorkspace(app.WorkspaceOptions{DB: db, Library: lib, Delay: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ws.Switch(q1.Path); err != nil {
		t.Fatal(err)
	}

	loader, err := bqconfig.NewLoader("", bqconfig.WithHome(tmp), bqconfig.WithUserConfig(""))
	if err != nil {
		t.Fatal(err)
	}

	s := &Shell{
		App:       &App{opts: Options{Config: loader}},
		Workspace: ws,
	}

	if opts := s.layoutOptions(); opts == nil || opts.Indentation != 4 {
		t.Fatalf("wb1 layoutOptions: got %+v, want indentation 4", opts)
	}

	// Switching query invalidates the path-keyed cache.
	if _, err = ws.Switch(q2.Path); err != nil {
		t.Fatal(err)
	}
	if opts := s.layoutOptions(); opts == nil || opts.Indentation != 3 {
		t.Fatalf("wb2 layoutOptions: got %+v, want indentation 3", opts)
	}

	// Switching back, editing config, and clearing cache reloads new indentation.
	if _, err = ws.Switch(q1.Path); err != nil {
		t.Fatal(err)
	}
	if opts := s.layoutOptions(); opts == nil || opts.Indentation != 4 {
		t.Fatalf("wb1 reopen: got %+v, want indentation 4", opts)
	}
	if err = os.WriteFile(cfg1Path, []byte("[format]\nindentation = 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.layoutCache.clear()
	if opts := s.layoutOptions(); opts == nil || opts.Indentation != 5 {
		t.Fatalf("wb1 after clear: got %+v, want indentation 5", opts)
	}
}
