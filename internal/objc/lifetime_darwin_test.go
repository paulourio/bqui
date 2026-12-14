//go:build darwin

package objc

import "testing"

func TestTieRunsWhenOwnerIsDestroyed(t *testing.T) {
	WithPool(func() {
		base := FinalizerCount()
		owner := New("NSObject")
		runs := 0

		Tie(owner, func() { runs++ })
		Retain(owner)
		Release(owner)

		if runs != 0 {
			t.Fatalf("Tie ran %d times while the owner was alive", runs)
		}

		Release(owner)

		if runs != 1 {
			t.Fatalf("Tie ran %d times after the owner was destroyed, want 1", runs)
		}

		if got := FinalizerCount(); got != base {
			t.Errorf("pending finalizers = %d, want %d", got, base)
		}
	})
}

func TestOwnKeepsObjectUntilOwnerIsDestroyed(t *testing.T) {
	WithPool(func() {
		owner := New("NSObject")
		obj := New("NSObject")
		gone := false

		Tie(obj, func() { gone = true })
		Own(owner, obj)

		if gone {
			t.Fatal("Own released the object while its owner was alive")
		}

		Release(owner)

		if !gone {
			t.Fatal("the object outlived its owner")
		}
	})
}

// TestRegistryBindDeletesWithObject checks Bind against Put: a bound entry
// goes when its object is destroyed, a put entry stays (the old leak).
func TestRegistryBindDeletesWithObject(t *testing.T) {
	WithPool(func() {
		var r Registry[int]

		bound, put := New("NSObject"), New("NSObject")
		r.Bind(bound, 1)
		r.Put(put, 2)
		Release(bound)
		Release(put)

		if _, ok := r.Get(bound); ok {
			t.Error("bound entry outlived its object")
		}

		if _, ok := r.Get(put); !ok {
			t.Error("negative control: put entry should stay until Delete")
		}

		if got := r.Released(); got != 1 {
			t.Errorf("Released = %d, want 1", got)
		}

		r.Delete(put)
	})
}

// Binding an object twice keeps one dealloc sentinel: the second Bind
// replaces the state, and the object's release deletes the entry once and
// leaves no sentinel pending.
func TestRegistryBindTwiceTiesOnce(t *testing.T) {
	WithPool(func() {
		var r Registry[int]

		base := FinalizerCount()
		obj := New("NSObject")

		r.Bind(obj, 1)
		r.Bind(obj, 2)

		if got := FinalizerCount(); got != base+1 {
			t.Errorf("pending finalizers after two Binds = %d, want %d", got, base+1)
		}

		if v, _ := r.Get(obj); v != 2 {
			t.Errorf("state after the second Bind = %d, want 2", v)
		}

		Release(obj)

		if got := r.Released(); got != 1 {
			t.Errorf("Released = %d, want 1", got)
		}

		if got := FinalizerCount(); got != base {
			t.Errorf("pending finalizers after release = %d, want %d", got, base)
		}
	})
}

// Delete and then Bind on a live object (WatchFocus unwatches and watches
// again) keeps the one sentinel the first Bind tied: the release runs one
// finalizer, deletes the entry once and leaves nothing tied. A second
// object bound afterwards gets its own sentinel (control).
func TestRegistryDeleteThenBindTiesOnce(t *testing.T) {
	WithPool(func() {
		var r Registry[int]

		base := FinalizerCount()
		obj := New("NSObject")

		r.Bind(obj, 1)
		r.Delete(obj)
		r.Bind(obj, 2)

		if got := FinalizerCount(); got != base+1 {
			t.Errorf("pending finalizers after Bind, Delete, Bind = %d, want %d", got, base+1)
		}

		Release(obj)

		if got, n := r.Released(), r.Len(); got != 1 || n != 0 {
			t.Errorf("after release: Released = %d, entries %d; want 1 and 0", got, n)
		}

		if got := FinalizerCount(); got != base {
			t.Errorf("pending finalizers after release = %d, want %d", got, base)
		}

		other := New("NSObject")
		r.Bind(other, 3)

		if got := FinalizerCount(); got != base+1 {
			t.Errorf("control: pending finalizers for a new object = %d, want %d", got, base+1)
		}

		Release(other)
	})
}

func TestTargetForLivesWithOwner(t *testing.T) {
	base := TargetCount()

	WithPool(func() {
		owner := New("NSObject")
		var got ID

		target := TargetFor(owner, func(sender ID) { got = sender })
		Msg(target, "performSelector:withObject:", Sel(ActionSelector), owner)

		if got != owner {
			t.Errorf("callback sender = %#x, want %#x", got, owner)
		}

		if n := TargetCount(); n != base+1 {
			t.Errorf("live targets = %d, want %d", n, base+1)
		}

		Release(owner)
	})

	if n := TargetCount(); n != base {
		t.Errorf("live targets after the owner went = %d, want %d", n, base)
	}
}

// TestTargetSurvivesFreeingItsOwner runs an action that destroys the
// target's owner (a menu rebuilt from its own item): the target and the
// sender stay alive until the pool drains, then both go.
func TestTargetSurvivesFreeingItsOwner(t *testing.T) {
	base := TargetCount()

	WithPool(func() {
		owner := New("NSObject")
		ownerGone := false
		Tie(owner, func() { ownerGone = true })

		target := TargetFor(owner, func(sender ID) {
			Release(sender)

			if ownerGone {
				t.Error("the sender was destroyed during its own action")
			}
		})
		Msg(target, "performSelector:withObject:", Sel(ActionSelector), owner)

		if ownerGone {
			t.Error("the owner was destroyed before the pool drained")
		}
	})

	if n := TargetCount(); n != base {
		t.Errorf("live targets = %d, want %d", n, base)
	}
}

// TestNewTargetLeaksUntilReleased is the negative control for the target
// count: a target nobody owns or releases stays counted.
func TestNewTargetLeaksUntilReleased(t *testing.T) {
	base := TargetCount()
	target := NewTarget(func(ID) {})

	if n := TargetCount(); n != base+1 {
		t.Fatalf("live targets = %d, want %d", n, base+1)
	}

	WithPool(func() { Release(target) })

	if n := TargetCount(); n != base {
		t.Errorf("live targets after Release = %d, want %d", n, base)
	}
}
