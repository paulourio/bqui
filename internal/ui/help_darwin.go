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
}

// maxHelpServed bounds helpWindow.served.
const maxHelpServed = 16

// helpMenu is the Help menu: the overview, then the reference pages.
func (s *Shell) helpMenu() appkit.Menu {
	item := func(title, symbol, id string, p help.Page) appkit.MenuItem {
		return appkit.MenuItem{Title: title, Symbol: symbol, ID: id, Run: func() { s.ShowHelp(p) }}
	}

	return appkit.Menu{Role: appkit.MenuHelp, Title: "Help", Items: []appkit.MenuItem{
		item(AppName+" Help", "questionmark.circle", "bqui.help", help.Overview),
		{},
		item("Keyboard Shortcuts", "keyboard", "bqui.helpKeyboardShortcuts", help.KeyboardShortcuts),
		item("Settings Reference", "list.bullet.rectangle", "bqui.helpSettings", help.SettingsReference),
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
	h := &helpWindow{a: s.App}

	web, err := webkit.New(webkit.Options{
		Scheme:      editorScheme,
		Serve:       h.serve,
		MessageName: help.MessageName,
		OnMessage:   openHelpLink,
		Inspectable: s.opts.Inspectable,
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

// openHelpLink opens a web link clicked in a help page in the browser.
// The page posts only http(s) links; anything else is ignored.
func openHelpLink(link string) {
	if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "http://") {
		return
	}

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

// CloseHelp closes the Help window, if open (smoke checks).
func (s *Shell) CloseHelp() {
	if s.help != nil && s.help.window != objc.Nil {
		objc.Msg(s.help.window, "close")
	}
}
