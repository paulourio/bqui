//go:build darwin

package ui

// libraryEdited tells the other windows on s's library that its folders
// changed: a query or workbook was created, renamed, moved or trashed.
// follow (nil: none) runs at once in each of them, before anything can
// write to an old path, to keep that window's open query (Relink, or open
// another after a trash); its title then follows. Each window rebuilds its
// Workbooks tree once on the next turn of the main loop, however many
// changes that turn made. The library's cached listings are dropped first:
// some edits (Move to Trash) do not go through the Library. Main thread.
func (s *Shell) libraryEdited(follow func(w *Shell)) {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	lib.Invalidate()

	for _, w := range s.windows {
		if w == s || w.Workspace.Library() != lib {
			continue
		}

		if follow != nil {
			follow(w)
			w.updateTitle()
		}

		w.rebuildWorkbooksSoon()
	}
}

// libraryActivated drops the cached listings of s's library when the app
// comes to the front: Finder or git may have changed its folders while
// bqui was in the background. The next ⌘1–⌘9 or menu validation reads
// the folder again, and a shown Workbooks tree rereads the library on the
// next turn of the main loop (its Filter only narrows the last read).
// Main thread.
func (s *Shell) libraryActivated() {
	lib := s.Workspace.Library()
	if lib == nil {
		return
	}

	lib.Invalidate()

	if s.sideTabs.Selected() == SidebarWorkbooks {
		s.rebuildWorkbooksSoon()
	}
}

// rebuildWorkbooksSoon rebuilds the Workbooks tree on the next turn of the
// main loop; further calls in the same turn join that rebuild.
func (s *Shell) rebuildWorkbooksSoon() {
	if s.workbooksStale {
		return
	}

	s.workbooksStale = true

	s.main(func() {
		s.workbooksStale = false
		if s.sideTabs != nil && s.sideTabs.Selected() != SidebarWorkbooks {
			s.Workbooks.read = false

			return
		}

		s.Workbooks.rebuild()
	})
}
