//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// Split view autosave names (AppKit keeps their divider positions).
const (
	editorSplitAutosave = "BQUIEditorResults"
	mainSplitAutosave   = "BQUIMainSplit"
)

// restoreSplits puts the dividers where the user left them, once the
// window is set up; it reports false when nothing was saved (first launch)
// so the defaults apply.
func (s *Shell) restoreSplits() bool {
	if s.opts.Deterministic {
		return false
	}

	objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

	suffix := s.opts.AutosaveSuffix
	outer := appkit.RestoreSplit(objc.Msg(s.Split, "splitView"), mainSplitAutosave+suffix)
	inner := appkit.RestoreSplit(objc.Msg(s.contentSplit, "splitView"), editorSplitAutosave+suffix)

	return outer && inner
}

// applyDefaultSplits gives the editor ~55% of the content height and the
// inspector room for a schema.
func (s *Shell) applyDefaultSplits() {
	objc.Msg(objc.Msg(s.Window, "contentView"), "layoutSubtreeIfNeeded")

	inner := objc.Msg(s.contentSplit, "splitView")
	h := objc.Send[appkit.Rect](inner, "bounds").Size.Height
	objc.Msg(inner, "setPosition:ofDividerAtIndex:", h*editorShare, int64(0))

	// Divider 1 separates the content from the inspector.
	outer := objc.Msg(s.Split, "splitView")
	w := objc.Send[appkit.Rect](outer, "bounds").Size.Width
	objc.Msg(outer, "setPosition:ofDividerAtIndex:", w-inspectorWidth, int64(1))
}

// ResetSavedFrames forgets the window frame and split sizes AppKit saved
// under the autosave suffix (--reset-state; call before NewShell).
func ResetSavedFrames(suffix string) {
	appkit.RemoveDefault(appkit.WindowAutosaveKey(windowAutosaveID + suffix))
	appkit.RemoveDefault(appkit.SplitAutosaveKey(editorSplitAutosave + suffix))
	appkit.RemoveDefault(appkit.SplitAutosaveKey(mainSplitAutosave + suffix))
}

// SplitPositions returns the editor height and the inspector width.
func (s *Shell) SplitPositions() (editorHeight, inspectorWidth float64) {
	inner := objc.ArrayItems(objc.Msg(objc.Msg(s.contentSplit, "splitView"), "arrangedSubviews"))
	outer := objc.ArrayItems(objc.Msg(objc.Msg(s.Split, "splitView"), "arrangedSubviews"))

	if len(inner) > 0 && len(outer) > 2 {
		editorHeight = appkit.ViewBounds(inner[0]).Size.Height
		inspectorWidth = appkit.ViewBounds(outer[2]).Size.Width
	}

	return editorHeight, inspectorWidth
}

// SetSplitPositions moves the editor/results and content/inspector
// dividers, as dragging them would.
func (s *Shell) SetSplitPositions(editorHeight, inspectorWidth float64) {
	objc.Msg(objc.Msg(s.contentSplit, "splitView"), "setPosition:ofDividerAtIndex:", editorHeight, int64(0))

	outer := objc.Msg(s.Split, "splitView")
	w := objc.Send[appkit.Rect](outer, "bounds").Size.Width
	objc.Msg(outer, "setPosition:ofDividerAtIndex:", w-inspectorWidth, int64(1))
}

// ForgetSavedFrames removes the window frame and split sizes saved under
// the shell's autosave suffix (smoke clean-up).
func (s *Shell) ForgetSavedFrames() { ResetSavedFrames(s.opts.AutosaveSuffix) }
