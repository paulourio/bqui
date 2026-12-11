package ui

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/objc"
)

var cgKeys struct {
	once    sync.Once
	event   func(source uintptr, code uint16, down bool) uintptr
	flags   func(event uintptr, flags uint64)
	release func(ref uintptr)
	err     error
}

// systemKey is the NSEvent macOS makes for key code with flags, its
// characters translated by the current layout as for a real keystroke
// (⌃\ carries "\x1c", ignoring modifiers "\\"). Main thread.
func systemKey(t *testing.T, code uint16, flags uint64, down bool) objc.ID {
	t.Helper()
	cgKeys.once.Do(func() {
		h, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			cgKeys.err = err
			return
		}
		purego.RegisterLibFunc(&cgKeys.event, h, "CGEventCreateKeyboardEvent")
		purego.RegisterLibFunc(&cgKeys.flags, h, "CGEventSetFlags")
		purego.RegisterLibFunc(&cgKeys.release, h, "CFRelease")
	})
	if cgKeys.err != nil {
		t.Fatal(cgKeys.err)
	}
	cg := cgKeys.event(0, code, down)
	defer cgKeys.release(cg)
	cgKeys.flags(cg, flags)

	return objc.Msg(objc.Cls("NSEvent"), "eventWithCGEvent:", objc.ID(cg))
}

// layoutKey is the key code that types ch on the current layout.
func layoutKey(t *testing.T, ch string) uint16 {
	t.Helper()
	if ch == " " {
		return 49
	}
	for code := range uint16(128) {
		ev := appkit.NewKeyEvent(appkit.EventKeyDown, 0, 0, "", code)
		if objc.GoString(objc.Msg(ev, "charactersByApplyingModifiers:", uint64(0))) == ch {
			return code
		}
	}
	t.Fatalf("no key types %q on this layout", ch)

	return 0
}

// TestGhostAskKey presses ⌃\\ as the keyboard does. With the completion
// list open it only says to close the list; after Esc it asks the agent
// for alternatives, and each further press shows the next one, wrapping
// around, without another request, and the status bar names the one
// showing as x/y until it goes. Typing over a suggestion keeps the
// alternatives that start the same way. An ask that shows nothing says
// why in the status bar.
func TestGhostAskKey(t *testing.T) {
	var calls atomic.Int32
	var alternatives atomic.Int32
	s, _, _ := newLibraryShell(t, "")
	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}
	onMain(t, func() {
		settings, _ := app.EditorOptions(map[string]any{"completion": map[string]any{"ai": "on_request", "ai_source": "compose"}})
		s.applyGhostOptions(settings)
		s.Editor.SetOptions(settings)
		s.ghost.consent = map[string]bool{ghostSourceAgent: true}
		s.ghost.agent = func(_ context.Context, r compose.GhostRequest, _ bool) compose.GhostResult {
			calls.Add(1)
			alternatives.Store(int32(r.Alternatives))
			switch {
			case strings.HasSuffix(r.Before, "-- none"):
				return compose.GhostResult{}
			case strings.HasSuffix(r.Before, "-- single"):
				return compose.GhostResult{Texts: []string{" only"}}
			case strings.HasSuffix(r.Before, "-- blocked"):
				return compose.GhostResult{Problem: "Log in to the agent", Blocked: true}
			}
			return compose.GhostResult{Texts: []string{"ect_one", "ect_two", "ex"}}
		}
		objc.Msg(s.NSApp, "activateIgnoringOtherApps:", true)
		objc.Msg(s.Window, "makeKeyAndOrderFront:", objc.Nil)
		s.Editor.Focus()
	})
	if !waitFor(5*time.Second, func() bool { return editorTextFocus(t, s) }) {
		t.Fatal("Monaco has no focus")
	}
	eval := ghostPage(t, s)
	press := func(code uint16, flags uint64) {
		onMain(t, func() {
			objc.Msg(s.NSApp, "sendEvent:", systemKey(t, code, flags, true))
			objc.Msg(s.NSApp, "sendEvent:", systemKey(t, code, flags, false))
		})
	}
	typeText := func(text string) {
		for _, ch := range text {
			onMain(t, func() {
				c := string(ch)
				win := objc.Send[int64](s.Window, "windowNumber")
				for _, typ := range []uint64{appkit.EventKeyDown, appkit.EventKeyUp} {
					objc.Msg(s.NSApp, "sendEvent:", appkit.NewKeyEvent(typ, 0, win, c, layoutKey(t, c)))
				}
			})
		}
	}
	var backslash uint16
	var listText string
	onMain(t, func() {
		backslash = layoutKey(t, "\\")
		listText = ghostListText(s.keys.keymap)
	})
	if !strings.HasSuffix(listText, " ⌃\\.") {
		t.Errorf("list hint %q does not name ⌃\\", listText)
	}
	const ctrl, escape = appkit.ModControl, 53
	status := func() (text string) {
		onMain(t, func() { text = s.Bar.Message().Text })
		return text
	}
	ask := func() { press(backslash, ctrl) }
	listOpen := `ed._contextKeyService.getContextKeyValue('suggestWidgetVisible')`

	// The list open: a hint, no request, and the list stays.
	typeText("sel")
	if got := eval(`await waitFor(()=>m.getValue()==='sel' && ` + listOpen + `); return m.getValue()`); got != "sel" {
		t.Fatalf("typing: %q", got)
	}
	ask()
	if !waitFor(4*time.Second, func() bool { return status() == listText }) {
		t.Errorf("⌃\\ with the list open: status %q, want %q", status(), listText)
	}
	if got := eval(`return String(!!` + listOpen + `)`); got != "true" || calls.Load() != 0 {
		t.Fatalf("⌃\\ with the list open: list %s, %d requests", got, calls.Load())
	}

	// Esc, then ⌃\\ asks for alternatives; four more presses go round
	// (two, ex, one, two) without a request.
	press(escape, 0)
	if got := eval(`await waitFor(()=>!` + listOpen + `); return 'closed'`); got != "closed" {
		t.Fatal(got)
	}
	ask()
	if got := eval(`await waitFor(visible); return 'shown'`); got != "shown" {
		t.Fatalf("after Esc: %s", got)
	}
	position := func(want string) {
		t.Helper()
		if !waitFor(4*time.Second, func() bool { return status() == want }) {
			t.Errorf("status %q, want %q", status(), want)
		}
	}
	position(ghostPositionText(1, 3))
	for range 4 {
		ask()
	}
	position(ghostPositionText(2, 3))
	if got := eval(`
		await new Promise(r=>setTimeout(r,500));
		await waitFor(visible);
		key('Tab','Tab',9);
		return m.getValue()
	`); got != "select_two" || calls.Load() != 1 || alternatives.Load() != compose.GhostAlternatives {
		t.Fatalf("rotation: %q, %d requests for %d alternatives", got, calls.Load(), alternatives.Load())
	}
	// Accepted: the position line goes.
	if !waitFor(4*time.Second, func() bool { return status() == "" }) {
		t.Errorf("after Tab: status %q", status())
	}

	// Typing "ec" over "ect_one" keeps ect_two and drops ex.
	eval(`reset('sel'); return ''`)
	ask()
	if got := eval(`
		await waitFor(visible);
		type('e'); type('c');
		await waitFor(visible);
		return m.getValue()
	`); got != "selec" {
		t.Fatalf("typing over: %q", got)
	}
	position(ghostPositionText(1, 2))
	ask()
	ask()
	position(ghostPositionText(1, 2))
	if got := eval(`
		await new Promise(r=>setTimeout(r,500));
		await waitFor(visible);
		key('Tab','Tab',9);
		return m.getValue()
	`); got != "select_one" || calls.Load() != 2 {
		t.Fatalf("rotation after typing: %q, %d requests", got, calls.Load())
	}

	// One suggestion: 1/1, and a second press asks nothing.
	eval(`reset('-- single'); return ''`)
	ask()
	if got := eval(`await waitFor(visible); return 'shown'`); got != "shown" {
		t.Fatal(got)
	}
	position(ghostPositionText(1, 1))
	ask()
	position(ghostPositionText(1, 1))
	if calls.Load() != 3 {
		t.Errorf("second press over one suggestion: %d requests", calls.Load())
	}
	// Esc dismisses it: the position line goes.
	press(escape, 0)
	if !waitFor(4*time.Second, func() bool { return status() == "" }) {
		t.Errorf("after Esc: status %q", status())
	}

	for _, c := range []struct{ text, want string }{
		{"-- none", ghostNoneText},
		{"-- blocked", "Ghost text: Log in to the agent"},
	} {
		eval(`reset('` + c.text + `'); return ''`)
		ask()
		if !waitFor(4*time.Second, func() bool { return status() == c.want }) {
			t.Errorf("%s: status %q, want %q", c.text, status(), c.want)
		}
	}

	// Off hides bqpls' ghost text too, which On Request shows (control).
	const local = `
		reset('SELECT CASE WHEN TRUE THEN 1 ELSE 0');
		type(' ');
		await new Promise(r=>setTimeout(r,1000));
		return String(!!visible())`
	if got := eval(local); got != "true" {
		t.Fatalf("local ghost text under On Request: %s", got)
	}
	onMain(t, func() {
		settings, _ := app.EditorOptions(map[string]any{"completion": map[string]any{"ai": "off"}})
		s.applyGhostOptions(settings)
		s.Editor.SetOptions(settings)
	})
	if got := eval(local); got != "false" {
		t.Fatalf("local ghost text under Off: %s", got)
	}
	ask()
	if !waitFor(4*time.Second, func() bool { return status() == ghostOffText }) {
		t.Errorf("⌃\\ under Off: status %q, want %q", status(), ghostOffText)
	}
}
