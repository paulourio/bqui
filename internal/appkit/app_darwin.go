//go:build darwin

package appkit

import (
	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

const activationPolicyRegular int64 = 0

// NSEventModifierFlags used for key equivalents.
const (
	ModShift   uint64 = 1 << 17
	ModControl uint64 = 1 << 18
	ModOption  uint64 = 1 << 19
	ModCommand uint64 = 1 << 20
)

// AppDelegate holds the Go callbacks of the NSApplication delegate.
type AppDelegate struct {
	DidFinishLaunching func()
	// ShouldTerminate, if set, runs when the app is asked to quit; it must
	// call reply exactly once (it may do so later, from the main thread):
	// true lets the quit continue (WillTerminate then runs), false
	// cancels it.
	ShouldTerminate func(reply func(quit bool))
	// CanTerminate, if set, runs first when the app is asked to quit;
	// false cancels the quit (the user kept unsaved edits, say).
	CanTerminate  func() bool
	WillTerminate func()
	// DidBecomeActive runs each time the app comes to the front.
	DidBecomeActive func()
	// DockMenu, if set, returns the items shown when right-clicking the
	// app's Dock icon.
	DockMenu func() []MenuItem
	// ShouldHandleReopen, if set, answers clicking the Dock icon while the
	// app is running; when nil, returns true so AppKit brings existing
	// windows forward.
	ShouldHandleReopen func(hasVisibleWindows bool) bool
	// OpenURLs, if set, receives file paths dropped onto the Dock icon or
	// opened via Finder / `open -a bqui`.
	OpenURLs func(paths []string)
}

// NSApplicationTerminateReply values.
const (
	terminateCancel uint64 = 0
	terminateNow    uint64 = 1
	terminateLater  uint64 = 2
)

var (
	appDelegates     objc.Registry[*AppDelegate]
	appDelegateClass = objc.LazyClass("BQUIAppDelegate", "NSObject", []string{"NSApplicationDelegate"}, func() []objc.Method {
		return []objc.Method{
			{Sel: "applicationDidFinishLaunching:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if d, ok := appDelegates.Get(self); ok && d.DidFinishLaunching != nil {
					d.DidFinishLaunching()
				}
			}},
			{Sel: "applicationShouldTerminate:", Fn: func(self objc.ID, _ objc.SEL, app objc.ID) uint64 {
				d, ok := appDelegates.Get(self)
				if ok && d.CanTerminate != nil && !d.CanTerminate() {
					return terminateCancel
				}

				if !ok || d.ShouldTerminate == nil {
					return terminateNow
				}

				d.ShouldTerminate(func(quit bool) { objc.Msg(app, "replyToApplicationShouldTerminate:", quit) })

				return terminateLater
			}},
			{Sel: "applicationDidBecomeActive:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if d, ok := appDelegates.Get(self); ok && d.DidBecomeActive != nil {
					d.DidBecomeActive()
				}
			}},
			{Sel: "applicationWillTerminate:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				if d, ok := appDelegates.Get(self); ok && d.WillTerminate != nil {
					d.WillTerminate()
				}
			}},
			{Sel: "applicationDockMenu:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) objc.ID {
				d, ok := appDelegates.Get(self)
				if !ok || d.DockMenu == nil {
					return objc.Nil
				}

				items := d.DockMenu()
				if len(items) == 0 {
					return objc.Nil
				}

				return objc.Msg(buildMenu(&Menu{Items: items}), "autorelease")
			}},
			{Sel: "applicationShouldHandleReopen:hasVisibleWindows:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, hasVisible bool) bool {
				if d, ok := appDelegates.Get(self); ok && d.ShouldHandleReopen != nil {
					return d.ShouldHandleReopen(hasVisible)
				}

				return true
			}},
			{Sel: "application:openURLs:", Fn: func(self objc.ID, _ objc.SEL, _, urls objc.ID) {
				d, ok := appDelegates.Get(self)
				if !ok || d.OpenURLs == nil {
					return
				}

				var paths []string
				for _, u := range objc.ArrayItems(urls) {
					if objc.Send[bool](u, "isFileURL") {
						if p := objc.GoString(objc.Msg(u, "path")); p != "" {
							paths = append(paths, p)
						}
					}
				}

				if len(paths) > 0 {
					d.OpenURLs(paths)
				}
			}},
			{Sel: "applicationShouldTerminateAfterLastWindowClosed:", Fn: func(objc.ID, objc.SEL, objc.ID) bool {
				return true
			}},
			{Sel: "applicationSupportsSecureRestorableState:", Fn: func(objc.ID, objc.SEL, objc.ID) bool {
				return true
			}},
		}
	})
)

// SharedApplication returns NSApp configured as a regular (Dock) application.
func SharedApplication() objc.ID {
	app := objc.Msg(objc.Cls("NSApplication"), "sharedApplication")
	objc.Send[bool](app, "setActivationPolicy:", activationPolicyRegular)
	trimSystemMenuItems()

	return app
}

// trimSystemMenuItems stops AppKit from adding items bqui has no use
// for: Start Dictation and Emoji & Symbols in the Edit menu, and the
// window-tab items in View and Window (bqui opens real windows, not tabs).
// It must run before the main menu is installed.
func trimSystemMenuItems() {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")
	yes := objc.Msg(objc.Cls("NSNumber"), "numberWithBool:", true)

	for _, key := range []string{"NSDisabledDictationMenuItem", "NSDisabledCharacterPaletteMenuItem"} {
		objc.Msg(defaults, "registerDefaults:",
			objc.Msg(objc.Cls("NSDictionary"), "dictionaryWithObject:forKey:", yes, objc.String(key)))
	}

	objc.Msg(objc.Cls("NSWindow"), "setAllowsAutomaticWindowTabbing:", false)
}

// SetDelegate installs d as NSApp's delegate. The delegate lives for the
// whole process.
func SetDelegate(app objc.ID, d *AppDelegate) {
	obj := objc.Msg(objc.Msg(appDelegateClass(), "alloc"), "init")
	appDelegates.Put(obj, d)
	objc.Msg(app, "setDelegate:", obj)
}

// ActivateApp brings app to the foreground, including when a second CLI launch
// opens a new window in the running instance.
func ActivateApp(app objc.ID) {
	objc.Msg(app, "activateIgnoringOtherApps:", true)
}

// Run activates the app and enters the AppKit run loop. It does not return.
func Run(app objc.ID) {
	objc.Msg(app, "activate")
	objc.Msg(app, "run")
}

// Terminate asks NSApp to terminate.
func Terminate(app objc.ID) {
	objc.Msg(app, "terminate:", objc.Nil)
}

// ShiftHeld reports whether Shift is down now (held at launch, it skips
// restoring the saved layout, like other Mac apps).
func ShiftHeld() bool {
	return objc.Send[uint64](objc.Cls("NSEvent"), "modifierFlags")&ModShift != 0
}

// CommandClick reports whether the event being handled is a click with
// Command and no other modifier, such as the click that fired a button's
// action (not a key equivalent, which holds Command too).
func CommandClick() bool {
	event := objc.Msg(SharedApplication(), "currentEvent")
	if event == objc.Nil {
		return false
	}

	kind := objc.Send[uint64](event, "type")

	return (kind == eventLeftMouseDown || kind == eventLeftMouseUp) &&
		objc.Send[uint64](event, "modifierFlags")&modifierMask == ModCommand
}

// After runs fn on the main thread after delay seconds. Unlike objc.Main
// it fires inside modal loops and while the app waits to terminate, and
// even while a main-queue block is running (it is a run-loop timer, not a
// dispatch block).
func After(delay float64, fn func()) {
	// The run loop retains the target until it fires.
	target := objc.NewTarget(func(objc.ID) { fn() })
	modes := objc.Array(objc.String("kCFRunLoopCommonModes"))
	objc.Msg(target, "performSelector:withObject:afterDelay:inModes:", objc.Sel(objc.ActionSelector), objc.Nil, delay, modes)
	objc.Release(target)
}

// RemoveDefault deletes key from the user defaults.
func RemoveDefault(key string) {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")
	objc.Msg(defaults, "removeObjectForKey:", objc.String(key))
}

// SetDefault stores value (an NSString, NSArray…) in the user defaults.
func SetDefault(key string, value objc.ID) {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")
	objc.Msg(defaults, "setObject:forKey:", value, objc.String(key))
}

// HasDefault reports whether the user defaults hold key.
func HasDefault(key string) bool {
	defaults := objc.Msg(objc.Cls("NSUserDefaults"), "standardUserDefaults")

	return objc.Msg(defaults, "objectForKey:", objc.String(key)) != objc.Nil
}

// WindowAutosaveKey is the user-defaults key of an NSWindow frame autosave
// name.
func WindowAutosaveKey(name string) string { return "NSWindow Frame " + name }

// SplitAutosaveKey is the user-defaults key of an NSSplitView autosave name.
func SplitAutosaveKey(name string) string { return "NSSplitView Subview Frames " + name }

var beepFn uintptr

// Beep plays the system alert sound, as a disabled menu item's key does.
func Beep() {
	if beepFn == 0 {
		addr, err := objc.Symbol(objc.AppKit, "NSBeep")
		if err != nil {
			return
		}

		beepFn = addr
	}

	purego.SyscallN(beepFn)
}
