//go:build darwin

package ui

import "github.com/paulourio/bqui/internal/store"

func librariesOverlap(a, b *store.Library) bool {
	if a == nil || b == nil {
		return false
	}

	if a == b || a.Root == b.Root {
		return true
	}

	aa, ba := a.Anchor(), b.Anchor()

	return aa != "" && aa == ba
}

// libraryEdited tells the other windows on s's library (or sharing its .git
// metadata anchor) that its folders changed: a query or folder was created,
// renamed, moved, reordered or trashed. follow (nil: none) runs at once in each
// of them, before anything can write to an old path, to keep that window's open
// query (Relink, or open another after a trash); its title then follows. Each
// window rebuilds its Queries tree once on the next turn of the main loop,
// however many changes that turn made. The library's cached listings are
// dropped first: some edits (Move to Trash) do not go through the Library.
// Main thread.
func (s *Shell) libraryEdited(follow func(w *Shell)) {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	lib.Invalidate()

	for _, w := range s.windows {
		wLib := w.Workspace.Library()
		if w == s || !librariesOverlap(lib, wLib) {
			continue
		}

		if wLib != lib {
			wLib.Invalidate()
		}

		if follow != nil {
			follow(w)
			w.updateTitle()
		}

		w.rebuildWorkbooksSoon()
	}
}

// libraryActivated drops the cached listings of s's library when the app comes
// to the front: Finder or git may have changed its folders while bqui was in
// the background. The next ⌘1–⌘9 or menu validation reads the folder again, and
// a shown Queries tree rescans off the main thread (coalesced so activation
// never stalls AppKit on large repositories). Main thread.
func (s *Shell) libraryActivated() {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	lib.Invalidate()

	if s.sideTabs.Selected() == SidebarWorkbooks {
		s.Workbooks.refreshAsync()
	}
}

// rebuildWorkbooksSoon rebuilds the Queries tree on the next turn of the main
// loop; further calls in the same turn join that rebuild.
func (s *Shell) rebuildWorkbooksSoon() {
	if s.workbooksStale {
		return
	}

	s.workbooksStale = true

	s.main(func() {
		s.workbooksStale = false
		s.Workbooks.rebuild()
	})
}
