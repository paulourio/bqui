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
	ed, err := NewEditorPane(EditorOptions{LSP: s.lspOptions(), Config: s.opts.Config, Stores: s.stores})
	if err != nil {
		return nil, err
	}

	return openProbe(ed, objc.Send[appkit.Rect](s.Window, "frame")), nil
}

// openProbe shows ed in a new window with frame, behind the others.
func openProbe(ed *EditorPane, frame appkit.Rect) *ProbeWindow {
	w := appkit.NewWindow("Probe", frame)
	objc.Msg(w, "setContentView:", ed.Web.View)
	objc.Msg(w, "orderBack:", objc.Nil)

	return &ProbeWindow{Window: w, Editor: ed}
}

// Close stops the probe's bqls server, detaches its page and closes its
// window (main thread), so the view and its WebKit process can go.
func (p *ProbeWindow) Close() error {
	err := p.Editor.Close()

	objc.Msg(p.Window, "setContentView:", objc.Nil)
	objc.Msg(p.Window, "close")
	objc.Release(p.Window)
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
