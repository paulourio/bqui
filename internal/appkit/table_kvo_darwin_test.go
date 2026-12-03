//go:build darwin

package appkit

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ebitengine/purego"

	"github.com/paulourio/bqui/internal/objc"
)

// TestGridTableOverridesUnderKVO clicks and scrolls a grid table while KVO
// has isa-swizzled its view to a runtime subclass of BQUIGridTableView.
// The overrides' super calls must reach NSTableView: a call that starts
// from the dynamic class re-enters the override until the stack overflows,
// which crashed a user's app on a plain click in the results grid
// (mouseDown: without OnReclick). Both mouseDown: paths and scrollWheel:
// are covered; a crash fails the whole test binary.
func TestGridTableOverridesUnderKVO(t *testing.T) {
	for _, reclick := range []bool{false, true} {
		var log reclickLog

		onMain(t, func() {
			SharedApplication()

			tbl, win := reclickTable(&log, reclick)
			defer objc.Msg(win, "close")

			obs := objc.Msg(objc.Msg(kvoObserverClass(), "alloc"), "init")
			defer objc.Release(obs)

			key := objc.String("rowHeight")
			objc.Msg(tbl.View, "addObserver:forKeyPath:options:context:", obs, key, uint64(1), uintptr(0))

			defer objc.Msg(tbl.View, "removeObserver:forKeyPath:", obs, key)

			// KVO hides its subclass from -class; the runtime shows it.
			getClass, err := objc.Symbol(objc.LibObjC, "object_getClass")
			if err != nil {
				t.Fatal(err)
			}

			dyn, _, _ := purego.SyscallN(getClass, uintptr(tbl.View))
			if name := objc.GoString(objc.Msg(objc.ID(dyn), "description")); !strings.Contains(name, "KVO") ||
				!strings.Contains(name, "BQUIGridTableView") {
				t.Fatalf("observed table's class = %s, want KVO's subclass of BQUIGridTableView", name)
			}

			selectOnly(tbl, 3)
			ClickRow(tbl, 3, "c", 1, 0)

			if got := tbl.SelectedRows(); !reflect.DeepEqual(got, []int{3}) {
				t.Errorf("reclick %v: selected %v after the click, want [3]", reclick, got)
			}

			if !SendScroll(tbl.View, 1, false, 0) {
				t.Log("CoreGraphics cannot build scroll events here: scrollWheel: not covered")
			}
		})
	}
}
