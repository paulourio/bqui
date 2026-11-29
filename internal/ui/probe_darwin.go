//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// ProbeWindow is a second editor, with its own bqls server and WebKit
// process, in a window of its own configured like the main editor. The
// memory profile opens one to measure what a window adds before bqui has
// real multiple windows; it has no results, explorer or inspector.
type ProbeWindow struct {
	Window objc.ID
	Editor *EditorPane
}

// OpenProbeWindow opens a ProbeWindow behind the main window (main thread).
func (s *Shell) OpenProbeWindow() (*ProbeWindow, error) {
	ed, err := NewEditorPane(EditorOptions{LSP: s.lspOptions(), Config: s.opts.Config})
	if err != nil {
		return nil, err
	}

	frame := objc.Send[appkit.Rect](s.Window, "frame")
	w := appkit.NewWindow("Probe", frame)
	objc.Msg(w, "setContentView:", ed.Web.View)
	objc.Msg(w, "orderBack:", objc.Nil)

	return &ProbeWindow{Window: w, Editor: ed}, nil
}

// Close stops the probe's bqls server and closes its window (main thread).
// It also drops the web view's alloc reference, which webkit.New keeps for
// the life of the app (step 4 of docs/multiple-windows.md releases views
// for real windows), so the view and its WebKit process can go.
func (p *ProbeWindow) Close() error {
	err := p.Editor.Close()

	objc.Msg(p.Window, "setContentView:", objc.Nil)
	objc.Msg(p.Window, "close")
	objc.Release(p.Window)
	objc.Release(p.Editor.Web.View)
	p.Window = objc.Nil

	return err
}

// WebProcessID is the pid of the WebKit process that renders ed's page,
// or 0 before WebKit has started one.
func (p *EditorPane) WebProcessID() int {
	if !objc.RespondsTo(p.Web.View, "_webProcessIdentifier") {
		return 0
	}

	return int(objc.Send[int32](p.Web.View, "_webProcessIdentifier"))
}
