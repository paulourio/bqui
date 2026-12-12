//go:build darwin

package ui

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// TestStartupCodeActionLogsNoConsoleError delays the main-thread delivery of
// the initial outbox flush and the editor's other posts briefly, as a busy
// UI thread does, so Monaco instantiates its idle CodeActionController
// before InitializeResult arrives.
// Without ordering textDocument/didOpen ahead of early requests,
// setServerCapabilities triggers provideCodeActions before didOpen and logs
// bqpls's "document not open" console error.
func TestStartupCodeActionLogsNoConsoleError(t *testing.T) {
	dir := t.TempDir()

	for round := range 3 {
		var (
			p       *ProbeWindow
			delayed atomic.Int64
		)

		onMain(t, func() {
			ed, err := NewEditorPane(EditorOptions{
				Post: func(fn func()) {
					objc.Main(func() { appkit.After(0.08, fn) })
				},
				Schedule: func(fn func()) bool {
					delayed.Add(1)

					return objc.MainQueued(func() { appkit.After(0.08, fn) })
				},
			})
			if err != nil {
				t.Error(err)

				return
			}

			ed.SetDocument(Document{
				Key:  "q",
				Path: filepath.Join(dir, "Query?.sql"),
				Text: "SELECT COUNT(1) AS n FROM t",
			})

			p = openProbe(ed, appkit.MakeRect(0, 0, 800, 600))
		})

		if p == nil {
			t.FailNow()
		}

		if !p.Editor.WaitReady(editorTestTimeout) {
			onMain(t, func() { objc.WithPool(func() { _ = p.Close() }) })
			t.Fatalf("round %d: editor not ready", round)
		}

		// Wait until bqpls has published diagnostics for the initial document
		// and any setTimeout(..., 0) error throw from provideCodeActions has
		// reached Go.
		deadline := time.Now().Add(10 * time.Second)
		for p.Editor.Bridge.Stats().ServerByMethod["textDocument/publishDiagnostics"].N == 0 {
			if time.Now().After(deadline) {
				onMain(t, func() { objc.WithPool(func() { _ = p.Close() }) })
				t.Fatalf("round %d: bqpls never published diagnostics", round)
			}

			time.Sleep(20 * time.Millisecond)
		}

		if _, err := p.Editor.ProbeOptions(10 * time.Second); err != nil {
			onMain(t, func() { objc.WithPool(func() { _ = p.Close() }) })
			t.Fatalf("round %d: options probe: %v", round, err)
		}

		errs, bootErr := p.Editor.Diagnostics()
		onMain(t, func() { objc.WithPool(func() { _ = p.Close() }) })

		if delayed.Load() == 0 {
			t.Fatalf("round %d: no outbox flush went through the delaying Schedule", round)
		}

		if bootErr != "" || len(errs) > 0 {
			t.Fatalf("round %d: boot=%q, %d console errors; first: %q", round, bootErr, len(errs), firstOrEmpty(errs))
		}
	}
}

func firstOrEmpty(ss []string) string {
	if len(ss) == 0 {
		return ""
	}

	return ss[0]
}
