//go:build darwin

package objc

import (
	"github.com/ebitengine/purego"
)

// associationRetain is OBJC_ASSOCIATION_RETAIN_NONATOMIC: the owner retains
// the associated value and releases it when the owner is destroyed.
const associationRetain = 1

// setAssociatedObject is objc_setAssociatedObject. The key is compared by
// address only; bqui uses the associated value's own address, which stays
// unique while the association keeps the value alive.
var setAssociatedObject func(object ID, key uintptr, value ID, policy uintptr)

func init() {
	h, err := purego.Dlopen(LibObjC, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}

	purego.RegisterLibFunc(&setAssociatedObject, h, "objc_setAssociatedObject")
}

// Own hands the caller's reference to obj over to owner: owner keeps obj
// alive until owner itself is destroyed. It suits objects that AppKit
// references weakly, such as the target of a control or menu item, the
// delegate of a view, or a notification observer. It returns obj.
func Own(owner, obj ID) ID {
	if owner == Nil || obj == Nil {
		return obj
	}

	setAssociatedObject(owner, uintptr(obj), obj, associationRetain)
	Release(obj)

	return obj
}

// Disown ends Own(owner, obj) early: owner stops keeping obj alive, and
// obj goes when the current autorelease pool drains unless something else
// keeps it (so an action may disown its own target). For objects that
// AppKit keeps past their use, such as the items of a replaced main menu.
// obj must be an object owner owns through Own.
func Disown(owner, obj ID) {
	if owner == Nil || obj == Nil {
		return
	}

	Autorelease(Retain(obj))
	setAssociatedObject(owner, uintptr(obj), Nil, associationRetain)
}

var (
	finalizers    Registry[func()]
	sentinelClass = LazyClass("BQUIDeallocSentinel", "NSObject", nil, func() []Method {
		return []Method{{Sel: "dealloc", Fn: func(self ID, cmd SEL) {
			if fn, ok := finalizers.take(self); ok {
				fn()
			}

			SendSuperOf[ID](self, Cls("NSObject"), cmd)
		}}}
	})
)

// Tie runs fn when owner is destroyed, on the thread that releases owner
// last (the main thread for AppKit views, windows and menu items). fn must
// not message owner, which is being torn down. All sentinels share one
// class, so Tie costs no purego callback slot.
func Tie(owner ID, fn func()) {
	if owner == Nil {
		return
	}

	s := Msg(Msg(sentinelClass(), "alloc"), "init")
	finalizers.Put(s, fn)
	Own(owner, s)
}

// FinalizerCount is how many Tie callbacks are pending (leak checks).
func FinalizerCount() int { return finalizers.Len() }
