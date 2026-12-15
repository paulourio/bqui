//go:build darwin

package ui

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/help"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/webkit"
)

const (
	helpHost   = "help"
	helpURL    = editorScheme + "://" + helpHost + "/"
	helpWidth  = 860
	helpHeight = 680
)

// helpWindow is the Help window: the bundled docs rendered by
// internal/help in a web view, served from the bqui:// scheme. One
// window serves every editor window; closing it frees it.
type helpWindow struct {
	a      *App
	window objc.ID
	web    *webkit.WebView
	served []string // pages served, newest last (smoke checks); at most maxHelpServed
	// openURL opens a clicked web link in the browser (tests replace it).
	openURL func(string)
	decided int // navigation decisions made (tests)
}

// maxHelpServed bounds helpWindow.served.
const maxHelpServed = 16

// helpMenu is the Help menu: the overview, then the reference pages.
func (s *Shell) helpMenu() appkit.Menu {
	show := func(p help.Page) func() { return func() { s.ShowHelp(p) } }

	return appkit.Menu{Role: appkit.MenuHelp, Title: "Help", Items: []appkit.MenuItem{
		{Title: AppName + " Help", Symbol: "questionmark.circle", ID: "bqui.help", Run: show(help.Overview)},
		{},
		{Title: "Keyboard Shortcuts", Symbol: "keyboard", ID: "bqui.helpKeyboardShortcuts", Run: show(help.KeyboardShortcuts)},
		{Title: "Vim Mode", Symbol: "character.textbox", ID: "bqui.helpVim", Run: show(help.VimMode)},
		{Title: "Settings Reference", Symbol: "list.bullet.rectangle", ID: "bqui.helpSettings", Run: show(help.SettingsReference)},
	}}
}

// ShowHelp opens the Help window on page p, created on first use.
func (s *Shell) ShowHelp(p help.Page) {
	h := s.help
	if h == nil {
		var err error

		if h, err = s.newHelpWindow(); err != nil {
			s.warn("Help: " + err.Error())

			return
		}

		s.help = h
	}

	h.web.Load(helpURL + p.File())

	if !objc.Send[bool](h.window, "isVisible") {
		objc.Msg(h.window, "center")
	}

	objc.Msg(h.window, "makeKeyAndOrderFront:", objc.Nil)
}

func (s *Shell) newHelpWindow() (*helpWindow, error) {
	h := &helpWindow{a: s.App, openURL: openHelpLink}

	web, err := webkit.New(webkit.Options{
		Scheme:      editorScheme,
		Serve:       h.serve,
		Inspectable: s.opts.Inspectable,
		Ephemeral:   true,
		Navigate:    h.navigate,
	})
	if err != nil {
		return nil, err
	}

	h.web = web
	h.window = appkit.NewPlainWindow(AppName+" Help", appkit.MakeRect(0, 0, helpWidth, helpHeight))
	objc.Msg(h.window, "setContentMinSize:", objc.Size{Width: 480, Height: 320})
	content := objc.Msg(h.window, "contentView")
	appkit.SetIdentifier(content, "help")
	appkit.AddFilling(content, web.View, 0)
	appkit.SetWindowCloseHandlers(h.window, appkit.WindowCloseHandlers{WillClose: h.closed})

	return h, nil
}

// serve answers the web view's bqui://help/<page> requests. Other hosts
// and files are not found, so the window shows only bundled pages.
func (h *helpWindow) serve(host, path string) webkit.Response {
	p, ok := help.PageForFile(path)
	if host != helpHost || !ok {
		return webkit.Response{Status: http.StatusNotFound, ContentType: "text/plain", Body: []byte("not found: " + path)}
	}

	body, err := help.Render(p)
	if err != nil {
		return webkit.Response{Status: http.StatusInternalServerError, ContentType: "text/plain", Body: []byte(err.Error())}
	}

	if len(h.served) == maxHelpServed {
		h.served = h.served[1:]
	}

	h.served = append(h.served, p.File())

	return webkit.Response{ContentType: "text/html; charset=utf-8", Body: body}
}

// navigate is the Help view's navigation policy: it stays on the bundled
// pages. A click on a web link opens the link in the browser; every
// other navigation (a dropped file or URL, a download, a page's own
// redirect) is refused.
func (h *helpWindow) navigate(n webkit.Navigation) bool {
	h.decided++

	if strings.HasPrefix(n.URL, helpURL) && !n.Download {
		return true
	}

	if n.LinkActivated && !n.Download && (strings.HasPrefix(n.URL, "https://") || strings.HasPrefix(n.URL, "http://")) {
		h.openURL(n.URL)
	}

	return false
}

// openHelpLink opens a web link clicked in a help page in the browser.
func openHelpLink(link string) {
	if !appkit.OpenURL(link) {
		slog.Default().Warn("help: cannot open link", "url", link)
	}
}

// closed frees the web view and the window when the Help window closes.
func (h *helpWindow) closed() {
	if h.web != nil {
		h.web.Close()
		h.web = nil
	}

	if h.a.help == h {
		h.a.help = nil
	}

	win := h.window
	h.window = objc.Nil

	objc.Main(func() { // app-wide: after the window
		if win != objc.Nil {
			appkit.DetachContent(win)
			objc.Release(win)
		}
	})
}

// HelpWindow is the Help window and the pages it served, newest last
// (smoke checks); Nil and none while it is closed.
func (s *Shell) HelpWindow() (objc.ID, []string) {
	if s.help == nil {
		return objc.Nil, nil
	}

	return s.help.window, append([]string(nil), s.help.served...)
}

// closeAppWindows closes the Help, Settings and service error windows
// when the last editor window closes: the app quits once no window is
// left, and their menus would otherwise act on a closed editor window.
// Unsaved Settings TOML edits were resolved first (shouldClose).
func (a *App) closeAppWindows() {
	if a.help != nil && a.help.window != objc.Nil {
		objc.Msg(a.help.window, "close")
	}

	if a.healthError != nil && a.healthError.window != objc.Nil {
		objc.Msg(a.healthError.window, "close")
	}

	if a.prefs != nil && a.prefs.window != objc.Nil {
		objc.Msg(a.prefs.window, "close")
	}
}

// settingsResolved asks about unsaved Settings TOML edits before the
// app quits or its last window closes, and reports whether that may go
// on now. After a Save, then runs once the file is written.
func (a *App) settingsResolved(then func()) bool {
	return a.prefs == nil || a.prefs.resolveDirty(then)
}

// CanQuit answers a quit request (⌘Q): unsaved Settings TOML edits ask
// first, Cancel keeps the app running, and Save quits after writing.
func (a *App) CanQuit() bool {
	return a.settingsResolved(func() { objc.Msg(a.NSApp, "terminate:", objc.Nil) })
}

// CloseHelp closes the Help window, if open (smoke checks).
func (s *Shell) CloseHelp() {
	if s.help != nil && s.help.window != objc.Nil {
		objc.Msg(s.help.window, "close")
	}
}
