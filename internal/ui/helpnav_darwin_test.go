//go:build darwin

package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/help"
	"github.com/paulourio/bqui/internal/objc"
)

// TestLastWindowClosesHelpAndSettings: closing the last editor window
// closes Help and Settings too, so no window is left on a closed shell.
func TestLastWindowClosesHelpAndSettings(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() {
		s.ShowHelp(help.KeyboardShortcuts)
		s.ShowPreferences()

		if w, _ := s.HelpWindow(); w == objc.Nil || s.PreferencesWindow() == objc.Nil {
			t.Fatal("control: Help or Settings did not open")
		}

		objc.Msg(s.Window, "close")

		if w, _ := s.HelpWindow(); w != objc.Nil {
			t.Error("the Help window stayed open after the last editor window closed")
		}

		if s.PreferencesWindow() != objc.Nil {
			t.Error("the Settings window stayed open after the last editor window closed")
		}
	})
}

// TestHelpWindowStaysHome checks that the Help view never leaves the
// bundled pages: loads of a web page, a file (what a drop does) and
// another bqui:// host are refused, a click on a web link goes to the
// browser instead, and the view keeps no data on disk.
func TestHelpWindowStaysHome(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	var opened []string

	onMain(t, func() { s.ShowHelp(help.Overview) })
	waitMain(t, "index served", func() bool {
		_, served := s.HelpWindow()

		return slices.Contains(served, help.Overview.File())
	})

	home := helpURL + help.Overview.File()

	waitMain(t, "index committed", func() bool { return s.help.web.URL() == home })

	onMain(t, func() {
		s.help.openURL = func(u string) { opened = append(opened, u) }

		if s.help.web.Persistent() {
			t.Error("the Help view's website data store is persistent")
		}

		for _, u := range []string{"https://example.invalid/", "file:///etc/hosts", "bqui://elsewhere/index.html"} {
			s.help.web.Load(u)
		}
	})

	time.Sleep(time.Second) // a load the policy let through commits by now

	onMain(t, func() {
		if got := s.help.web.URL(); got != home {
			t.Errorf("the Help view left its page: %q", got)
		}

		if len(opened) != 0 {
			t.Errorf("a load opened the browser: %q", opened)
		}

		s.help.web.Eval(`var a = document.createElement('a'); a.href = 'https://example.invalid/x';
document.body.appendChild(a); a.click();`)
	})

	waitMain(t, "the clicked web link handed to the browser", func() bool { return len(opened) == 1 })

	onMain(t, func() {
		if !strings.HasPrefix(opened[0], "https://example.invalid/x") || s.help.web.URL() != home {
			t.Errorf("link click: opened %q, view at %q", opened, s.help.web.URL())
		}

		s.CloseHelp()
	})
}
