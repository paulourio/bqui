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

	outer := appkit.RestoreSplit(objc.Msg(s.Split, "splitView"), mainSplitAutosave)
	inner := appkit.RestoreSplit(objc.Msg(s.contentSplit, "splitView"), editorSplitAutosave)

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
// (--reset-state; call before NewShell).
func ResetSavedFrames() {
	appkit.RemoveDefault(appkit.WindowAutosaveKey(windowAutosaveID))
	appkit.RemoveDefault(appkit.SplitAutosaveKey(editorSplitAutosave))
	appkit.RemoveDefault(appkit.SplitAutosaveKey(mainSplitAutosave))
}
