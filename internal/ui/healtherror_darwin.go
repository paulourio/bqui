//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

const (
	healthErrorWidth  = 560
	healthErrorHeight = 320
	healthErrorInset  = 12.0
)

// healthErrorWindow shows a service's whole error, which the health
// popover and tooltip shorten: selectable text and a Copy button. One
// window serves every editor window and shows the error picked last;
// closing it frees it. Main thread only.
type healthErrorWindow struct {
	a       *App
	window  objc.ID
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

	w.shown = text
	objc.Msg(w.window, "setTitle:", objc.String(svc.Name+" Error"))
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

	w.copyBtn = appkit.Button("Copy", func() { appkit.CopyToPasteboard(w.shown) })
	appkit.SetIdentifier(w.copyBtn, "health-error-copy")

	spacer := appkit.NewView()
	appkit.SetHuggingPriority(spacer, appkit.OrientHorizontal, appkit.PriorityDefaultLow)

	buttons := appkit.HStack(8, spacer, w.copyBtn)
	body := appkit.VStack(8, 0, w.text.Scroll, buttons)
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
