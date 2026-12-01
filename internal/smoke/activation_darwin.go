//go:build darwin

package smoke

import (
	"time"

	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/ui"
)

// appActivation records whether bqui became the active app before the
// flows ran.
type appActivation struct {
	Active    bool
	Waited    time.Duration
	Frontmost string // the frontmost app's name when the wait ended
}

const activateTimeout = 5 * time.Second

// activateApp asks for bqui to become the active app, as a click on its
// Dock icon does, and waits until it is (or activateTimeout passes).
//
// Key equivalents reach bqui's keymap only in the key window of the active
// app; otherwise they go straight to the menus, which match by key code on
// the keyboard layout. A Mac whose GUI session cannot activate apps (one
// that shows the login window, for example) then fails the key flows one
// by one, so the app-active check names that cause once.
func activateApp(s *ui.Shell) appActivation {
	start := time.Now()

	onMain(func() {
		objc.Msg(s.NSApp, "activate")
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
	})
	waitMain(activateTimeout, func() bool { return objc.Send[bool](s.NSApp, "isActive") })

	var r appActivation

	onMain(func() {
		r.Active = objc.Send[bool](s.NSApp, "isActive")

		front := objc.Msg(objc.Msg(objc.Cls("NSWorkspace"), "sharedWorkspace"), "frontmostApplication")
		if front != objc.Nil {
			r.Frontmost = objc.GoString(objc.Msg(front, "localizedName"))
		}
	})

	r.Waited = time.Since(start)

	return r
}

func appActivationChecks(rep *Report, r appActivation) {
	rep.check("app-active", r.Active,
		"active %v after %v, frontmost app %q (key flows need bqui active: check the Mac's screen)",
		r.Active, r.Waited.Round(time.Millisecond), r.Frontmost)
}
