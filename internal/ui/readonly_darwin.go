//go:build darwin

package ui

import (
	"log/slog"
	"path/filepath"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

// slowAccessCheck is how long a write-access check of the open file may
// take before the log says so (a hung network volume).
const slowAccessCheck = 2 * time.Second

// lockText is the one wording of a read-only file's state: the banner's
// title and hint, and the message Monaco shows at the cursor when an edit
// is refused (also the status bar's).
func lockText(a app.Access, name string) (title, hint, editorMessage string) {
	title = name + " is read-only"
	if a.Folder {
		hint = "Its folder does not let bqui change it."
	}

	return title, hint, name + " is read-only. File ▸ Save As… makes an editable copy."
}

// lockName is the open file's name as the lock's texts show it.
func (s *Shell) lockName() string {
	return filepath.Base(s.Workspace.Tab().File)
}

// applyLock brings the editor, the banner and the commands in line with
// the open file's access (Workspace.Access), when it changed since last
// shown. It does no I/O. Main thread only.
func (s *Shell) applyLock() {
	a := s.Workspace.Access()
	if a == s.lockShown {
		return
	}

	s.showLock(a)
}

// showLock shows access a: the editor's lock and its message, the note
// and the commands, the Diags pane's Fix All included. syncDocPath calls
// it after a rename, whose access is unchanged but whose name is not.
func (s *Shell) showLock(a app.Access) {
	s.lockShown = a
	_, _, msg := lockText(a, s.lockName())
	s.Editor.SetLock(s.Workspace.DocKey(), a.Locked, msg)
	s.renderLockNote(a)
	s.syncControls()

	if s.Diags != nil {
		s.Diags.syncControls()
	}
}

// renderLockNote shows the read-only note above the editor: Save As… for
// a locked file, and Discard Edits too while it holds unsaved edits.
func (s *Shell) renderLockNote(a app.Access) {
	if s.LockNote == nil {
		return
	}

	if !a.ReadOnly {
		s.LockNote.Hide()
		appkit.SetHidden(s.lockBar, true)

		return
	}

	title, hint, _ := lockText(a, s.lockName())
	saveAs := func() { s.SaveQueryAs() }

	links := []appkit.BannerLink{{Label: "Save As…", Text: "Save an editable copy.", Run: saveAs}}
	if !a.Locked {
		links = []appkit.BannerLink{
			{Label: "Save As…", Text: "Keep your unsaved edits in an editable copy.", Run: saveAs},
			{Label: "Discard Edits", Text: "Show the file as it is, read-only.", Run: s.discardReadOnlyEdits},
		}
	}

	s.LockNote.ShowNoteLinks(title, links, hint)
	appkit.SetHidden(s.lockBar, false)
}

// recheckAccess checks again, off the main thread, whether bqui may write
// the open file, and applies the answer if the same file still shows.
// One check runs per window at a time: a trigger meanwhile asks for one
// more after it, so a hung volume holds one goroutine, never the main
// thread. Main thread only.
func (s *Shell) recheckAccess() {
	if s.closed {
		return
	}

	if s.accessBusy {
		s.accessAgain = true

		return
	}

	path := s.Workspace.Tab().File
	if path == "" {
		return
	}

	doc := s.Workspace.DocKey()
	s.accessBusy = true

	go func() {
		t0 := time.Now()
		denied := store.WriteDenied(path)

		if d := time.Since(t0); d > slowAccessCheck {
			slog.Warn("checking whether the open query is writable was slow", "path", path, "took", d)
		}

		s.main(func() {
			s.accessBusy = false

			if s.Workspace.RecordAccess(doc, path, denied) {
				s.applyLock()
			}

			if s.accessAgain {
				s.accessAgain = false
				s.recheckAccess()
			}
		})
	}()
}

// watchKey checks the open file's access whenever the window becomes key:
// switching windows, coming back to bqui, a panel or alert closing. The
// observer lives as long as the window.
func (s *Shell) watchKey() {
	center := objc.Msg(objc.Cls("NSNotificationCenter"), "defaultCenter")
	objc.Msg(center, "addObserver:selector:name:object:",
		objc.TargetFor(s.Window, func(objc.ID) { s.recheckAccess() }), objc.Sel(objc.ActionSelector),
		objc.String("NSWindowDidBecomeKeyNotification"), s.Window)
}

// onLockedEdit hears that the page refused an edit (what: insert, append,
// compose, format, …) because the document is locked.
func (s *Shell) onLockedEdit(doc, _ string) {
	if doc != s.Workspace.DocKey() {
		return
	}

	s.warn(s.lockedNote())
}

// lockedNote is the status bar's reason an edit of the open file was
// refused.
func (s *Shell) lockedNote() string {
	return s.lockName() + " is read-only: Save As… makes an editable copy."
}

// discardReadOnlyEdits asks, then shows the read-only file as it is on
// disk and locks it. The editor's last reports come first, so a late
// keystroke cannot dirty the reverted text again.
func (s *Shell) discardReadOnlyEdits() {
	key := s.Workspace.DocKey()

	s.afterEditorReports(func() {
		s.main(func() {
			if s.Workspace.DocKey() != key {
				return
			}

			_, name := s.Workspace.Heading()
			if s.ask("Discard your edits to “"+name+"”?", "The editor shows the file as it is, read-only.", "Discard", "Cancel") != appkit.AlertFirst {
				return
			}

			// The question was modal: the window may have closed, or
			// another document opened, meanwhile.
			if s.closed || s.Workspace.DocKey() != key {
				return
			}

			s.Workspace.RevertToFile()
			s.showDocument()
			s.updateTitle()
		})
	})
}
