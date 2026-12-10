//go:build darwin

package appkit

import (
	"sync"

	"github.com/paulourio/bqui/internal/objc"
)

type searchKeyHandler struct {
	delegate objc.ID
	handle   func(string) bool
}

var (
	searchKeyHandlers objc.Registry[searchKeyHandler]
	searchKeysClass   = objc.LazyClass("BQUIPickerSearchKeys", "NSObject", []string{"NSSearchFieldDelegate"}, func() []objc.Method {
		return []objc.Method{{Sel: "control:textView:doCommandBySelector:", Fn: func(_ objc.ID, _ objc.SEL, field, _ objc.ID, cmd objc.SEL) bool {
			entry, ok := searchKeyHandlers.Get(field)
			if !ok {
				return false
			}
			switch cmd {
			case objc.Sel("moveUp:"):
				return entry.handle("up")
			case objc.Sel("moveDown:"):
				return entry.handle("down")
			case objc.Sel("insertNewline:"):
				return entry.handle("open")
			case objc.Sel("cancelOperation:"):
				return entry.handle("close")
			}
			return false
		}}}
	})
)

// SearchNavigation intercepts the field editor's navigation commands.
// field owns the delegate; the returned unbind function is idempotent.
func SearchNavigation(field objc.ID, handle func(string) bool) func() {
	if field == objc.Nil {
		return func() {}
	}

	delegate := objc.Msg(objc.Msg(searchKeysClass(), "alloc"), "init")
	searchKeyHandlers.Bind(field, searchKeyHandler{delegate: delegate, handle: handle})
	objc.Msg(field, "setDelegate:", objc.Own(field, delegate))

	var once sync.Once

	return func() {
		once.Do(func() {
			if entry, ok := searchKeyHandlers.Get(field); ok && entry.delegate == delegate {
				objc.Msg(field, "setDelegate:", objc.Nil)
				searchKeyHandlers.Delete(field)
				objc.Disown(field, delegate)
			}
		})
	}
}
