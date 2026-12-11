//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const (
	healthErrorWidth  = 560
	healthErrorHeight = 400
	healthErrorInset  = 12.0
	// healthErrorIconSize is the app icon's side, as in an alert.
	healthErrorIconSize = 64.0
)

// healthErrorWindow shows a service's whole error, which the health
// popover and tooltip shorten: the app icon and a heading, as in an
// alert, then selectable text and a Copy button. One
// window serves every editor window and shows the error picked last;
// closing it frees it. Main thread only.
type healthErrorWindow struct {
	a       *App
	window  objc.ID
	icon    objc.ID // NSImageView: the app icon
	heading objc.ID // "<service> Error"
	text    *appkit.TextView
	copyBtn objc.ID
	shown   string // the text the window holds (Copy, tests)
}

// ShowHealthProblem opens the error window on svc's problem; a service
// without one opens nothing.
func (s *Shell) ShowHealthProblem(svc app.ServiceHealth) {
	text := svc.ProblemText()
	if text == "" {
		return
	}

	w := s.healthError
	if w == nil {
		w = s.newHealthErrorWindow()
		s.healthError = w
	}

	title := svc.Name + " Error"
	w.shown = text
	objc.Msg(w.window, "setTitle:", objc.String(title))
	objc.Msg(w.heading, "setStringValue:", objc.String(title))
	// The Dock icon can change while the window is open ([ui.appearance] icon).
	objc.Msg(w.icon, "setImage:", objc.Msg(s.NSApp, "applicationIconImage"))
	w.text.SetSpans([]appkit.Span{{Text: text}})

	if !objc.Send[bool](w.window, "isVisible") {
		objc.Msg(w.window, "center")
	}

	objc.Msg(w.window, "makeKeyAndOrderFront:", objc.Nil)
}

func (s *Shell) newHealthErrorWindow() *healthErrorWindow {
	w := &healthErrorWindow{a: s.App, text: appkit.NewTextView()}

	w.window = appkit.NewPlainWindow("Error", appkit.MakeRect(0, 0, healthErrorWidth, healthErrorHeight))
	objc.Msg(w.window, "setContentMinSize:", objc.Size{Width: 320, Height: 160})

	content := objc.Msg(w.window, "contentView")
	appkit.SetIdentifier(content, "health-error")

	w.icon = objc.Msg(objc.Cls("NSImageView"), "imageViewWithImage:", objc.Msg(s.NSApp, "applicationIconImage"))
	appkit.SetIdentifier(w.icon, "health-error-icon")
	appkit.UseAutoLayout(w.icon)
	appkit.Activate(
		appkit.EqualConst(appkit.Anchor(w.icon, "widthAnchor"), healthErrorIconSize),
		appkit.EqualConst(appkit.Anchor(w.icon, "heightAnchor"), healthErrorIconSize),
	)

	w.heading = appkit.BoldLabel("", 13)
	appkit.SetHuggingPriority(w.heading, appkit.OrientHorizontal, appkit.PriorityDefaultLow)
	header := appkit.HStack(12, w.icon, w.heading)

	w.copyBtn = appkit.Button("Copy", func() { appkit.CopyToPasteboard(w.shown) })
	appkit.SetIdentifier(w.copyBtn, "health-error-copy")

	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	buttons := appkit.HStack(8, spacer, w.copyBtn)
	body := appkit.VStack(8, 0, header, w.text.Scroll, buttons)
	appkit.SetHuggingPriority(w.text.Scroll, appkit.OrientVertical, appkit.PriorityDefaultLow)
	appkit.AddFilling(content, body, healthErrorInset)
	appkit.SetWindowCloseHandlers(w.window, appkit.WindowCloseHandlers{WillClose: w.closed})

	return w
}

// closed frees the window when it closes.
func (w *healthErrorWindow) closed() {
	if w.a.healthError == w {
		w.a.healthError = nil
	}

	win := w.window
	w.window = objc.Nil

	objc.Main(func() { // app-wide: after the window
		if win != objc.Nil {
			appkit.DetachContent(win)
			objc.Release(win)
		}
	})
}

// HealthErrorWindow is the error window and the text it shows (tests);
// Nil and "" while it is closed.
func (s *Shell) HealthErrorWindow() (objc.ID, string) {
	if s.healthError == nil {
		return objc.Nil, ""
	}

	return s.healthError.window, s.healthError.shown
}
