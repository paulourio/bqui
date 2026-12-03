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
	"github.com/paulourio/bqui/internal/webkit"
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

// TestHelpNavigationPolicy checks the Help view's policy on each kind of
// navigation: what it allows and what it hands to the browser.
func TestHelpNavigationPolicy(t *testing.T) {
	for _, c := range []struct {
		name   string
		nav    webkit.Navigation
		allow  bool
		opened bool
	}{
		{"help page", webkit.Navigation{URL: helpURL + "settings.html"}, true, false},
		{"help page link", webkit.Navigation{URL: helpURL + "index.html#reference", LinkActivated: true}, true, false},
		{"help page download", webkit.Navigation{URL: helpURL + "index.html", Download: true}, false, false},
		{"web link click", webkit.Navigation{URL: "https://example.com/", LinkActivated: true}, false, true},
		{"plain http link click", webkit.Navigation{URL: "http://example.com/", LinkActivated: true}, false, true},
		{"web link download", webkit.Navigation{URL: "https://example.com/x.zip", LinkActivated: true, Download: true}, false, false},
		{"web load, not a click", webkit.Navigation{URL: "https://example.com/"}, false, false},
		{"mailto click", webkit.Navigation{URL: "mailto:someone@example.com", LinkActivated: true}, false, false},
		{"file click", webkit.Navigation{URL: "file:///etc/hosts", LinkActivated: true}, false, false},
		{"dropped file", webkit.Navigation{URL: "file:///Users/x/notes.md"}, false, false},
		{"another bqui host", webkit.Navigation{URL: "bqui://elsewhere/index.html"}, false, false},
		{"editor page", webkit.Navigation{URL: "bqui://editor/index.html", LinkActivated: true}, false, false},
	} {
		var opened []string

		h := &helpWindow{openURL: func(u string) { opened = append(opened, u) }}

		if got := h.navigate(c.nav); got != c.allow || (len(opened) == 1) != c.opened || len(opened) > 1 {
			t.Errorf("%s: allow %v, opened %q; want allow %v, opened %v", c.name, got, opened, c.allow, c.opened)
		}
	}
}

// TestLastWindowAsksAboutSettings: unsaved Settings TOML edits ask before
// the last editor window closes and before a quit, and Cancel keeps both.
func TestLastWindowAsksAboutSettings(t *testing.T) {
	s, _, _ := newPanesShell(t, &app.FakeBackend{})

	onMain(t, func() {
		s.ShowPreferences()

		p := s.prefs
		if err := p.ensureWeb(); err != nil {
			t.Fatal(err)
		}

		var (
			asked  int
			answer int
		)

		p.confirm = func(string, string, ...string) int { asked++; return answer }
		p.dirty = true
		answer = alertSecond + 1 // Cancel

		if s.shouldClose() {
			t.Error("the last window closed over unsaved Settings edits after Cancel")
		}

		if s.CanQuit() {
			t.Error("the app quit over unsaved Settings edits after Cancel")
		}

		if asked != 2 || !p.dirty {
			t.Errorf("asked %d times, dirty %v; want 2 and the edits kept", asked, p.dirty)
		}

		answer = alertSecond // Discard

		if quit := s.CanQuit(); !quit || p.dirty {
			t.Errorf("Discard: quit allowed %v, dirty %v", quit, p.dirty)
		}

		if !s.shouldClose() || asked != 3 {
			t.Errorf("clean Settings: close refused or asked again (%d)", asked)
		}

		objc.Msg(p.window, "close")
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
	})

	// One load at a time: each waits for its policy decision, then long
	// enough for a load the policy let through to commit (the 404 page
	// of bqui://elsewhere would).
	for _, u := range []string{"https://example.invalid/", "file:///etc/hosts", "bqui://elsewhere/index.html"} {
		var before int

		onMain(t, func() {
			before = s.help.decided
			s.help.web.Load(u)
		})
		waitMain(t, "the policy decision on "+u, func() bool { return s.help.decided > before })
		time.Sleep(500 * time.Millisecond)

		onMain(t, func() {
			if got := s.help.web.URL(); got != home {
				t.Errorf("after loading %s the Help view is at %q", u, got)
			}
		})
	}

	onMain(t, func() {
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
