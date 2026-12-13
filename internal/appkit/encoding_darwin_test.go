//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// AppKit reads an override's type encoding through
// methodSignatureForSelector: (NSInvocation, accessibility, undo). The Go
// overrides used to register purego's encoding of the Go func: hitTest:
// without its CGPoint, mouseDown: returning an object.
func TestOverridesKeepAppKitSignatures(t *testing.T) {
	onMain(t, func() {
		for _, tc := range []struct {
			class     objc.ID
			sel, ret  string
			arguments uint64
		}{
			{gridHeaderClass(), "mouseDown:", "v", 3},
			{boxOverlayClass(), "hitTest:", "@", 3},
			{selectionRowViewClass(), "drawSelectionInRect:", "v", 3},
		} {
			sig := objc.Msg(tc.class, "instanceMethodSignatureForSelector:", objc.ID(objc.Sel(tc.sel)))
			if sig == objc.Nil {
				t.Errorf("%s: no method signature", tc.sel)

				continue
			}

			// methodReturnType is a C string; NSString copies it.
			ret := objc.GoString(objc.Msg(objc.Cls("NSString"), "stringWithUTF8String:", objc.Msg(sig, "methodReturnType")))
			if n := objc.Send[uint64](sig, "numberOfArguments"); n != tc.arguments || ret != tc.ret {
				t.Errorf("%s: %d arguments, returns %q; want %d, %q", tc.sel, n, ret, tc.arguments, tc.ret)
			}
		}
	})
}
