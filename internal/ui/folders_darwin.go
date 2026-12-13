//go:build darwin

package ui

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/store"
)

type openLibrary struct {
	lib  *store.Library
	refs int
}

func libraryLayoutPath(lib *store.Library) string {
	if lib == nil || isDefaultLibrary(lib) {
		return ""
	}

	return lib.Root
}

// isDefaultLibrary reports whether lib is the default managed library,
// which the layout saves as "".
func isDefaultLibrary(lib *store.Library) bool {
	return lib != nil && lib.Managed && lib.Name == store.DefaultLibrary
}

func (a *App) primaryLaunchWindowID(ws *app.Workspace) string {
	if ws != nil {
		if id := ws.Tab().ID; id != "" {
			return id
		}
	}

	return store.FirstWindow
}

func (a *App) retainLibrary(lib *store.Library) {
	if lib == nil || lib.Root == "" {
		return
	}

	if a.libraries == nil {
		a.libraries = map[string]*openLibrary{}
	}

	key := store.CanonicalPath(lib.Root)
	if entry, ok := a.libraries[key]; ok {
		entry.refs++

		return
	}

	a.setQueryExts(lib)
	a.libraries[key] = &openLibrary{lib: lib, refs: 1}
}

// applyFolderExtensions gives every open library the query extensions of
// the user file ([ui.folders] extensions) and rescans the Folders tree of
// each window whose library's list changed. A file that does not load keeps
// the current list; each window's applyUserSettings reports the problem.
func (a *App) applyFolderExtensions() {
	cfg, err := a.opts.Config.ConfigFor("", true)
	if err != nil {
		return
	}

	a.queryExts, _ = app.FolderExtensions(cfg.UI)

	for _, entry := range a.libraries {
		if !a.setQueryExts(entry.lib) {
			continue
		}

		for _, s := range a.windows {
			if !s.closed && s.Workspace.Library() == entry.lib {
				s.Workbooks.refreshAsync()
			}
		}
	}
}

// setQueryExts gives lib the user file's query extensions and reports
// whether its list changed.
func (a *App) setQueryExts(lib *store.Library) bool {
	if lib == nil || len(a.queryExts) == 0 {
		return false
	}

	changed, err := lib.SetQueryExts(a.queryExts)

	return err == nil && changed
}

func (a *App) acquireFolder(dir string) (*store.Library, error) {
	canon, err := store.CanonicalDir(dir)
	if err != nil {
		return nil, err
	}

	if a.libraries == nil {
		a.libraries = map[string]*openLibrary{}
	}

	if entry, ok := a.libraries[canon]; ok {
		entry.refs++

		return entry.lib, nil
	}

	lib, err := store.OpenFolder(canon)
	if err != nil {
		return nil, err
	}

	a.setQueryExts(lib)
	a.libraries[canon] = &openLibrary{lib: lib, refs: 1}

	return lib, nil
}

func (a *App) releaseLibrary(lib *store.Library) {
	if lib == nil || lib.Root == "" || a.libraries == nil {
		return
	}

	key := store.CanonicalPath(lib.Root)
	entry, ok := a.libraries[key]
	if !ok {
		return
	}

	entry.refs--
	if entry.refs <= 0 {
		delete(a.libraries, key)
		entry.lib.Close()
	}
}

// LibraryRefCount returns the live window reference count of canonicalRoot
// (tests).
func (a *App) LibraryRefCount(dir string) int {
	key := store.CanonicalPath(dir)
	if entry, ok := a.libraries[key]; ok {
		return entry.refs
	}

	return 0
}

func (a *App) distinctLibraryCount() int {
	seen := make([]string, 0, len(a.windows))
	for _, w := range a.windows {
		if w.closed {
			continue
		}

		if lib := w.Workspace.Library(); lib != nil && lib.Root != "" {
			root := store.CanonicalPath(lib.Root)
			if !slices.Contains(seen, root) {
				seen = append(seen, root)
			}
		}
	}

	return len(seen)
}

func (a *App) refreshWindowTitles() {
	for _, w := range a.windows {
		if !w.closed {
			w.showTitle()
		}
	}
}

func (s *Shell) recordLibrary() {
	if s == nil || s.App == nil || s.State == nil {
		return
	}

	s.layout.SetLibrary(libraryLayoutPath(s.Workspace.Library()))
}

// openWorkspaceForLibrary opens the workspace of tab row tabID on lib.
// launch marks a window restored at launch: only that open forgets the
// row's BigQuery session when the launch restores only part of its state.
func (a *App) openWorkspaceForLibrary(tabID string, lib *store.Library, launch bool) (*app.Workspace, error) {
	var (
		db     *store.DB
		sc     *app.Sidecars
		picks  *app.ChartPicks
		qDir   string
		fromWS *app.Workspace
	)

	if m := a.Main(); m != nil {
		fromWS = m.Workspace
	} else if a.opts.Workspace != nil {
		fromWS = a.opts.Workspace
	}

	if fromWS != nil {
		db = fromWS.DB()
		sc = fromWS.Sidecars()
		picks = fromWS.ChartPicks()
		qDir = fromWS.QueriesDir()
	}

	if lib != nil && lib.Root != "" {
		qDir = lib.Root
	}

	return app.OpenWorkspace(app.WorkspaceOptions{
		DB:         db,
		QueriesDir: qDir,
		Library:    lib,
		TabID:      tabID,
		Sidecars:   sc,
		ChartPicks: picks,
		// A safe launch reads no file outside the library at restore.
		SkipOutsideFile: a.State != nil && a.State.Mode() == app.RestoreSafe,
		ForgetSession:   launch && !a.State.RestoresSession(),
	})
}

// acquireDefaultLibrary returns the default library with one more
// reference: the open one, or one opened through Options.DefaultLibrary.
// It returns nil when the default library cannot be opened.
func (a *App) acquireDefaultLibrary() *store.Library {
	for _, entry := range a.libraries {
		if isDefaultLibrary(entry.lib) {
			entry.refs++

			return entry.lib
		}
	}

	if a.opts.DefaultLibrary == nil {
		return nil
	}

	lib := a.opts.DefaultLibrary()
	if lib == nil {
		return nil
	}

	// Its folder may be open already as a plain folder: share that one.
	if entry, ok := a.libraries[store.CanonicalPath(lib.Root)]; ok {
		lib.Close()

		entry.refs++

		return entry.lib
	}

	a.retainLibrary(lib)

	return lib
}

// restoreAdditionalWindows reopens the saved windows other than the first,
// each in its own saved library: a window saved on the default library
// ("") or on a folder that is gone opens the default library.
func (a *App) restoreAdditionalWindows(primaryID string) {
	launchWins := a.State.LaunchWindows()
	if len(launchWins) <= 1 {
		return
	}

	// Open saved non-primary windows; restore key window frontmost at the end.
	for _, lw := range launchWins {
		if lw.ID == "" || lw.ID == primaryID || len(a.windows) >= MaxWindows {
			continue
		}

		var (
			lib     *store.Library
			missing error
		)

		if lw.Library != "" {
			lib, missing = a.acquireFolder(lw.Library)
		}

		if lib == nil {
			if lib = a.acquireDefaultLibrary(); lib == nil {
				slog.Default().Warn("restoring a window: the default library is unavailable", "window", lw.ID)

				continue
			}
		}

		tabID := lw.Tab
		if tabID == "" {
			tabID = lw.ID
		}

		ws, err := a.openWorkspaceForLibrary(tabID, lib, true)
		if err != nil {
			a.releaseLibrary(lib)

			continue
		}

		s, err := a.newWindow(ws, lw.ID)
		if err != nil {
			a.releaseLibrary(lib)

			continue
		}

		if missing != nil {
			s.keepMissingLibrary(lw.Library, missing)
		}
	}

	a.refreshWindowTitles()
}

// keepMissingLibrary keeps dir, the folder the window was saved with but
// that could not be opened, in its saved layout, and says so in its status
// line. The window shows the default library meanwhile, or no library when
// that could not open either.
func (s *Shell) keepMissingLibrary(dir string, err error) {
	s.layout.SetLibrary(dir)
	slog.Default().Warn("saved folder unavailable", "path", dir, "err", err)
	s.warn(missingLibraryText(dir, s.Workspace.Library() != nil))
}

// missingLibraryText is the status line for a window whose saved folder
// dir could not open; hasLibrary says whether it shows the default library.
func missingLibraryText(dir string, hasLibrary bool) string {
	if hasLibrary {
		return "Could not open folder " + dir + "; this window shows the default library."
	}

	return "Could not open folder " + dir + "; no library is open."
}

func (a *App) noteRecentFolder(canonDir string) {
	if canonDir == "" {
		return
	}

	if !a.opts.Deterministic {
		appkit.NoteRecentDocumentURL(canonDir)
	}

	if a.settings != nil && a.settings.NoteRecentFolder(canonDir) {
		a.saveSettings()
		a.RebuildMenus()
	}
}

func (a *App) clearRecentFolders() {
	if !a.opts.Deterministic {
		appkit.ClearRecentDocuments()
	}

	if a.settings != nil && a.settings.ClearRecentFolders() {
		a.saveSettings()
		a.RebuildMenus()
	}
}

func (s *Shell) canReuseForFolder() bool {
	if s == nil || s.closed || s.busy() {
		return false
	}

	if _, hasDraft := s.Workspace.Draft(); hasDraft {
		return false
	}

	return s.Workspace.Tab().File == "" && !s.Workspace.Dirty()
}

func (s *Shell) switchLibraryInPlace(lib *store.Library) error {
	oldWS := s.workspace()
	oldLib := oldWS.Library()

	newWS, err := s.openWorkspaceForLibrary(s.id, lib, false)
	if err != nil {
		return err
	}

	s.closePicker()
	s.closeParked()
	s.Results.Reset()
	s.clearPanes()
	s.panesDoc = ""

	oldWS.SetOnWrite(nil)
	_ = oldWS.Forget()

	s.wsMu.Lock()
	s.Workspace = newWS
	s.wsMu.Unlock()
	s.Workspace.SetOnWrite(func() { s.main(s.showTitle) })
	s.releaseLibrary(oldLib)

	if s.composeIdx != nil {
		s.composeIdx.mu.Lock()
		clear(s.composeIdx.byPath)
		s.composeIdx.mu.Unlock()
	}

	s.recordLibrary()
	s.Workbooks.expanded = nil
	s.Workbooks.lastExpandedDoc = ""
	s.restoreWorkspace()
	s.applyUserSettings()
	s.Runs.Reload()
	s.SelectSidebar(SidebarWorkbooks)
	s.Workbooks.Reload()
	s.refreshWindowTitles()
	s.RebuildMenus()

	return nil
}

// ChooseFolder runs an NSOpenPanel to choose a query folder (File ▸ Open Folder…,
// ⌃⌘O) and opens or focuses its window.
func (s *Shell) ChooseFolder() {
	startDir := s.Workspace.QueriesDir()
	if lib := s.Workspace.Library(); lib != nil && lib.Root != "" {
		startDir = filepath.Dir(lib.Root)
	}

	if dir, ok := appkit.OpenFolder("Open Folder", startDir); ok {
		s.OpenFolder(dir)
	}
}

// OpenFolder opens dir as a query folder following macOS window conventions:
//  1. If an open window already displays dir, bring that window to the front.
//  2. Else if the active window holds an untouched unlinked buffer, switch it
//     to dir in place.
//  3. Else open a new window on dir (up to MaxWindows).
func (a *App) OpenFolder(dir string) *Shell {
	cur := a.Main()

	canon, err := store.CanonicalDir(dir)
	if err != nil {
		if cur != nil {
			cur.fail("Open Folder", err)
		}

		return nil
	}

	if existing := a.focusExistingFolderWindow(canon); existing != nil {
		return existing
	}

	if cur != nil && cur.canReuseForFolder() {
		return a.reuseWindowForFolder(cur, canon)
	}

	return a.openNewFolderWindow(cur, canon)
}

func (a *App) focusExistingFolderWindow(canon string) *Shell {
	for _, w := range a.windows {
		if w.closed {
			continue
		}

		if lib := w.Workspace.Library(); lib != nil && store.CanonicalPath(lib.Root) == canon {
			objc.Msg(w.Window, "makeKeyAndOrderFront:", objc.Nil)
			a.last = w
			a.noteRecentFolder(canon)

			return w
		}
	}

	return nil
}

func (a *App) reuseWindowForFolder(cur *Shell, canon string) *Shell {
	lib, err := a.acquireFolder(canon)
	if err != nil {
		cur.fail("Open Folder", err)

		return nil
	}

	if err = cur.switchLibraryInPlace(lib); err != nil {
		a.releaseLibrary(lib)
		cur.fail("Open Folder", err)

		return nil
	}

	objc.Msg(cur.Window, "makeKeyAndOrderFront:", objc.Nil)
	a.noteRecentFolder(canon)

	return cur
}

func (a *App) openNewFolderWindow(cur *Shell, canon string) *Shell {
	if len(a.windows) >= MaxWindows {
		if cur != nil {
			cur.status(atMaxWindows)
		}

		return nil
	}

	lib, err := a.acquireFolder(canon)
	if err != nil {
		if cur != nil {
			cur.fail("Open Folder", err)
		}

		return nil
	}

	id := newWindowID()
	ws, err := a.openWorkspaceForLibrary(id, lib, false)
	if err != nil {
		a.releaseLibrary(lib)
		if cur != nil {
			cur.fail("Open Folder", err)
		}

		return nil
	}

	s, err := a.newWindow(ws, id)
	if err != nil {
		a.releaseLibrary(lib)
		if cur != nil {
			cur.fail("Open Folder", err)
		}

		return nil
	}

	if cur != nil && cur.Window != objc.Nil {
		next := objc.Send[appkit.Point](cur.Window, "cascadeTopLeftFromPoint:", appkit.Point{})
		objc.Send[appkit.Point](s.Window, "cascadeTopLeftFromPoint:", next)
		s.recordFrame()
	}

	s.SelectSidebar(SidebarWorkbooks)
	a.noteRecentFolder(canon)
	a.refreshWindowTitles()

	return s
}

// OpenExternalPaths opens each folder or .sql file handed to bqui by Finder,
// Dock drop (`application:openURLs:`), or single-instance CLI forwarding.
func (a *App) OpenExternalPaths(paths []string) {
	for _, p := range paths {
		a.OpenExternalPath(p)
	}
}

// OpenExternalPath opens a directory via OpenFolder or a .sql file in an
// enclosing folder window (or the active window).
func (a *App) OpenExternalPath(path string) {
	if path == "" {
		return
	}

	info, err := os.Stat(path)
	if err != nil {
		if cur := a.Main(); cur != nil {
			cur.fail("Open", err)
		}

		return
	}

	if info.IsDir() {
		a.OpenFolder(path)

		return
	}

	canon := store.CanonicalPath(path)
	for _, w := range a.windows {
		if w.closed {
			continue
		}

		if lib := w.Workspace.Library(); lib != nil {
			if q, ok := lib.Find(canon); ok {
				objc.Msg(w.Window, "makeKeyAndOrderFront:", objc.Nil)
				a.last = w
				w.OpenLibraryQuery(q.Path)

				return
			}
		}
	}

	if cur := a.Main(); cur != nil {
		objc.Msg(cur.Window, "makeKeyAndOrderFront:", objc.Nil)
		cur.OpenQuery(canon)
	}
}

func (s *Shell) openRecentFolderMenu() appkit.MenuItem {
	var items []appkit.MenuItem

	var recents []string
	if s.settings != nil {
		recents = s.settings.RecentFolders
	}

	baseCounts := make(map[string]int, len(recents))
	for _, p := range recents {
		baseCounts[filepath.Base(p)]++
	}

	for _, p := range recents {
		folder := p
		label := filepath.Base(folder)
		if baseCounts[label] > 1 {
			label = label + " — " + filepath.Base(filepath.Dir(folder))
		}

		items = append(items, appkit.MenuItem{
			Title:  label,
			Symbol: "folder",
			Run:    func() { s.OpenFolder(folder) },
		})
	}

	if len(items) > 0 {
		items = append(items,
			appkit.MenuItem{},
			appkit.MenuItem{
				Title: "Clear Menu",
				Run:   s.clearRecentFolders,
			},
		)
	}

	return appkit.MenuItem{
		Title:   "Open Recent Folder",
		Symbol:  "clock",
		Enabled: func() bool { return len(recents) > 0 },
		Submenu: &appkit.Menu{Title: "Open Recent Folder", Items: items},
	}
}
