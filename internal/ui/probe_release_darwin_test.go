//go:build darwin

package ui

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/webkit"
)

// TestClosedProbeWindowIsCollected closes an editor window and requires
// its EditorPane, its Bridge and its WebKit handlers to go, so a closed
// window returns its bqls memory. Each failure names what stayed.
func TestClosedProbeWindowIsCollected(t *testing.T) {
	scheme0, message0 := webkit.Owners()

	var p *ProbeWindow

	onMain(t, func() {
		ed, err := NewEditorPane(EditorOptions{})
		if err != nil {
			t.Error(err)

			return
		}

		p = openProbe(ed, appkit.MakeRect(0, 0, 800, 600))
	})

	if p == nil {
		t.FailNow()
	}

	if !p.Editor.WaitReady(editorTestTimeout) {
		t.Fatal("editor not ready")
	}

	pane, bridge := weak.Make(p.Editor), weak.Make(p.Editor.Bridge)

	onMain(t, func() { objc.WithPool(func() { _ = p.Close() }) })

	p = nil // drop the last reference before collecting

	// WebKit tears the page down asynchronously, on the main thread.
	deadline := time.Now().Add(editorTestTimeout)

	var scheme, message int

	for time.Now().Before(deadline) {
		runtime.GC()
		onMain(t, func() { scheme, message = webkit.Owners() })

		if pane.Value() == nil && bridge.Value() == nil && scheme == scheme0 && message == message0 {
			return
		}

		time.Sleep(100 * time.Millisecond)
	}

	t.Errorf("after closing: EditorPane collected %v, Bridge collected %v, scheme handlers %d (was %d), message handlers %d (was %d)",
		pane.Value() == nil, bridge.Value() == nil, scheme, scheme0, message, message0)
}

// editorTestTimeout bounds Monaco's start in the VM (no GPU) and the
// page's teardown.
const editorTestTimeout = 45 * time.Second
