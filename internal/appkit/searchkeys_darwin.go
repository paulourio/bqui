//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

var (
	searchKeyHandlers objc.Registry[func(string) bool]
	searchKeysClass   = objc.LazyClass("BQUIPickerSearchKeys", "NSObject", []string{"NSSearchFieldDelegate"}, func() []objc.Method {
		return []objc.Method{{Sel: "control:textView:doCommandBySelector:", Fn: func(_ objc.ID, _ objc.SEL, field, _ objc.ID, cmd objc.SEL) bool {
			handle, ok := searchKeyHandlers.Get(field)
			if !ok {
				return false
			}
			switch cmd {
			case objc.Sel("moveUp:"):
				return handle("up")
			case objc.Sel("moveDown:"):
				return handle("down")
			case objc.Sel("insertNewline:"):
				return handle("open")
			case objc.Sel("cancelOperation:"):
				return handle("close")
			}
			return false
		}}}
	})
)

// SearchNavigation intercepts the field editor's navigation commands.
// The caller removes the delegate when its window closes.
func SearchNavigation(field objc.ID, handle func(string) bool) func() {
	delegate := objc.Msg(objc.Msg(searchKeysClass(), "alloc"), "init")
	searchKeyHandlers.Bind(field, handle)
	objc.Msg(field, "setDelegate:", delegate)
	return func() {
		objc.Msg(field, "setDelegate:", objc.Nil)
		searchKeyHandlers.Delete(field)
		objc.Release(delegate)
	}
}
