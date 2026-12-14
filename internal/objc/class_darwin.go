//go:build darwin

package objc

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	pobjc "github.com/ebitengine/purego/objc"
)

// Method describes one Go-implemented Objective-C method. Fn must have the
// signature func(self ID, cmd SEL, args...) [result].
//
// Limitation: purego callbacks cannot return floating-point values, so
// methods returning CGFloat/double (e.g. outlineView:heightOfRowByItem:)
// cannot be a Method. Prefer AppKit alternatives (automatic row heights,
// constraints); where there is none, AddForwardedMethod answers through
// forwardInvocation:.
type Method struct {
	Sel string
	Fn  any
}

// Native in a Method's Fn reuses the implementation of an existing
// Objective-C method (instance method Sel of class Class) instead of a Go
// function, so calls never enter Go. A purego callback reflects and
// allocates on every call, which shows for a method AppKit calls for every
// cell it draws. The two methods must have the same signature: a BOOL
// getter that always answers NO can take NSObject's isProxy.
type Native struct {
	Class, Sel string
}

// RegisterClass defines a new Objective-C class. Each method consumes one
// purego callback slot for the life of the process (slots are limited and
// never freed), so classes must be registered once, never per instance. Use
// LazyClass for that.
func RegisterClass(name, super string, protocols []string, methods []Method) (Class, error) {
	protos := make([]*pobjc.Protocol, 0, len(protocols))

	for _, p := range protocols {
		proto := pobjc.GetProtocol(p)
		if proto == nil {
			return 0, fmt.Errorf("objc: unknown protocol %q", p)
		}

		protos = append(protos, proto)
	}

	// Sort the methods before the class exists, so a bad one leaves no
	// half-built class registered under name.
	defs, added, err := classMethods(Cls(super), methods)
	if err != nil {
		return 0, fmt.Errorf("objc: register class %s: %w", name, err)
	}

	cls, err := pobjc.RegisterClass(name, pobjc.GetClass(super), protos, nil, defs)
	if err != nil {
		return 0, fmt.Errorf("objc: register class %s: %w", name, err)
	}

	for _, impl := range added {
		if !cls.AddMethod(Sel(impl.sel), pobjc.IMP(impl.imp), impl.types) {
			return 0, fmt.Errorf("objc: register class %s: class_addMethod %s refused", name, impl.sel)
		}
	}

	return cls, nil
}

// classMethods sorts the methods of a new subclass of super into the Go
// methods purego registers with the class, encoding their Go funcs, and
// the ones added after it with a given type encoding: natives, and Go
// overrides of super's methods. An override takes the inherited method's
// encoding, which NSInvocation and methodSignatureForSelector: read:
// purego's encoding of the Go func lacks the CGPoint or CGRect argument
// that hitTest: or drawRect: has, which a callback cannot take.
func classMethods(super ID, methods []Method) ([]pobjc.MethodDef, []nativeImpl, error) {
	defs := make([]pobjc.MethodDef, 0, len(methods))
	goSels := map[string]bool{}

	var (
		natives []Method
		added   []nativeImpl
	)

	for _, m := range methods {
		if _, ok := m.Fn.(Native); ok {
			natives = append(natives, m)

			continue
		}

		goSels[m.Sel] = true

		types := inheritedTypes(super, m.Sel)
		if types == "" {
			defs = append(defs, pobjc.MethodDef{Cmd: Sel(m.Sel), Fn: m.Fn})

			continue
		}

		if err := checkOverride(m.Sel, m.Fn, types); err != nil {
			return nil, nil, err
		}

		added = append(added, nativeImpl{sel: m.Sel, imp: uintptr(pobjc.NewIMP(m.Fn)), types: types})
	}

	for _, m := range natives {
		if goSels[m.Sel] {
			return nil, nil, fmt.Errorf("%s is both a Go and a native method", m.Sel)
		}

		n, _ := m.Fn.(Native)

		impl, err := resolveNative(super, m.Sel, n)
		if err != nil {
			return nil, nil, err
		}

		added = append(added, impl)
	}

	return defs, added, nil
}

// inheritedTypes is the type encoding of super's instance method sel, or
// "" when super has none.
func inheritedTypes(super ID, sel string) string {
	if super == Nil {
		return ""
	}

	getMethod, err := Symbol(LibObjC, "class_getInstanceMethod")
	if err != nil {
		return ""
	}

	getTypes, err := Symbol(LibObjC, "method_getTypeEncoding")
	if err != nil {
		return ""
	}

	m, _, _ := purego.SyscallN(getMethod, uintptr(super), uintptr(Sel(sel)))
	if m == 0 {
		return ""
	}

	types, _, _ := purego.SyscallN(getTypes, m)

	return cString(types)
}

// checkOverride reports whether fn can implement sel, whose inherited type
// encoding is types: a func(ID, SEL, ...) whose result matches the
// encoded return type (none for void) and that takes no more arguments
// than sel has. It may take fewer: a trailing CGPoint or CGRect travels in
// float registers that a purego callback does not read.
func checkOverride(sel string, fn any, types string) error {
	t := reflect.TypeOf(fn)
	if t == nil || t.Kind() != reflect.Func || t.NumIn() < 2 ||
		t.In(0) != reflect.TypeFor[ID]() || t.In(1) != reflect.TypeFor[SEL]() {
		return fmt.Errorf("override %s: %T is not a func(ID, SEL, ...)", sel, fn)
	}

	if want := 2 + strings.Count(sel, ":"); t.NumIn() > want {
		return fmt.Errorf("override %s: %T takes %d arguments, the selector %d", sel, fn, t.NumIn(), want)
	}

	ret := strings.TrimLeft(signature(types), "rnNoORV")
	if ret == "" {
		return fmt.Errorf("override %s: empty type encoding", sel)
	}

	codes := "v" // no result
	if t.NumOut() > 1 {
		return fmt.Errorf("override %s: %T returns %d values", sel, fn, t.NumOut())
	}

	if t.NumOut() == 1 {
		switch k := t.Out(0).Kind(); k {
		case reflect.Bool:
			codes = "Bc"
		case reflect.Uintptr, reflect.Pointer, reflect.UnsafePointer:
			codes = "@#:^*"
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			codes = "qQlLiIsScC"
		default:
			return fmt.Errorf("override %s: %T returns a %s, which a callback cannot", sel, fn, k)
		}
	}

	if !strings.ContainsRune(codes, rune(ret[0])) {
		return fmt.Errorf("override %s: %T does not match the inherited return type in %q", sel, fn, types)
	}

	return nil
}

// nativeImpl is a method added after its class is registered: a resolved
// Native (the implementation and type encoding it reuses) or a Go
// override (its callback and the inherited encoding).
type nativeImpl struct {
	sel   string
	imp   uintptr
	types string
}

// resolveNative looks up n's implementation for selector sel of a new
// subclass of super. When super already has sel, n's method must have its
// signature (type encodings equal but for the frame offsets): an IMP
// answering BOOL where AppKit reads a CGFloat would hand it garbage.
func resolveNative(super ID, sel string, n Native) (nativeImpl, error) {
	var fns [3]uintptr

	for i, sym := range []string{"class_getInstanceMethod", "method_getImplementation", "method_getTypeEncoding"} {
		p, err := Symbol(LibObjC, sym)
		if err != nil {
			return nativeImpl{}, err
		}

		fns[i] = p
	}

	method := func(cls ID, sel string) uintptr {
		m, _, _ := purego.SyscallN(fns[0], uintptr(cls), uintptr(Sel(sel)))

		return m
	}
	encoding := func(m uintptr) string {
		types, _, _ := purego.SyscallN(fns[2], m)

		return cString(types)
	}

	src := Cls(n.Class)
	if src == Nil {
		return nativeImpl{}, fmt.Errorf("native %s: no class %s", sel, n.Class)
	}

	m := method(src, n.Sel)
	if m == 0 {
		return nativeImpl{}, fmt.Errorf("native %s: %s has no method %s", sel, n.Class, n.Sel)
	}

	types := encoding(m)

	if super != Nil {
		if inherited := method(super, sel); inherited != 0 {
			if want := encoding(inherited); signature(want) != signature(types) {
				return nativeImpl{}, fmt.Errorf("native %s: %s %s has signature %q, the inherited method %q",
					sel, n.Class, n.Sel, types, want)
			}
		}
	}

	imp, _, _ := purego.SyscallN(fns[1], m)

	return nativeImpl{sel: sel, imp: imp, types: types}, nil
}

// signature is a type encoding without its frame offsets ("B16@0:8" is
// "B@:"), which differ between declarations of one signature.
func signature(types string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}

		return r
	}, types)
}

// AddForwardedMethod gives class cls a method sel whose calls the runtime
// forwards to the class's forwardInvocation: (types is the method's
// Objective-C type encoding, which NSInvocation reads). A Go class answers
// a method that returns a floating-point value this way: a purego callback
// cannot return one, but forwardInvocation: sets it with NSInvocation's
// setReturnValue:. Each call builds an NSInvocation, so keep it to methods
// AppKit calls a bounded number of times.
func AddForwardedMethod(cls Class, sel, types string) error {
	addMethod, err := Symbol(LibObjC, "class_addMethod")
	if err != nil {
		return err
	}

	forward, err := Symbol(LibObjC, "_objc_msgForward")
	if err != nil {
		return err
	}

	b := append([]byte(types), 0)
	// The pointer conversion stays inside the call expression, which keeps
	// b alive and in place (go:uintptrescapes), as in newNSString.
	r, _, _ := purego.SyscallN(addMethod, uintptr(cls), uintptr(Sel(sel)), forward, uintptr(unsafe.Pointer(&b[0])))
	runtime.KeepAlive(b)

	if r&0xff == 0 {
		return fmt.Errorf("objc: class_addMethod %s refused", sel)
	}

	return nil
}

// HasProtocol reports whether the runtime knows protocol name. Protocols are
// only registered when some loaded binary references them.
func HasProtocol(name string) bool {
	return pobjc.GetProtocol(name) != nil
}

// AvailableProtocols filters names down to the protocols the runtime knows.
// Conformance is advisory for the delegate protocols bqui implements: AppKit
// and WebKit dispatch by selector.
func AvailableProtocols(names ...string) []string {
	out := make([]string, 0, len(names))

	for _, n := range names {
		if HasProtocol(n) {
			out = append(out, n)
		}
	}

	return out
}

// LazyClass registers a class on first use and returns it on every call.
// Protocols the runtime does not know at that moment are skipped (see
// AvailableProtocols). Registration failure is a programming error and panics.
func LazyClass(name, super string, protocols []string, methods func() []Method) func() ID {
	var (
		once sync.Once
		cls  Class
	)

	return func() ID {
		once.Do(func() {
			c, err := RegisterClass(name, super, AvailableProtocols(protocols...), methods())
			if err != nil {
				panic(err)
			}

			cls = c
		})

		return ID(cls)
	}
}

// Registry maps Objective-C instances of a Go-backed class to their Go state.
type Registry[T any] struct {
	mu sync.RWMutex
	m  map[ID]T
	// tied holds the live objects Bind tied a dealloc sentinel to, bound
	// or not: one sentinel per object lifetime, whatever Delete and Bind
	// did since. The sentinel removes the object.
	tied     map[ID]struct{}
	released int
}

// Bind associates v with id until id is destroyed: the entry is deleted
// then (Tie), so the Go state lives exactly as long as the object. Binding
// an ID again, also after Delete, replaces its state and ties nothing
// more: the object's first Bind tied the one sentinel it needs.
func (r *Registry[T]) Bind(id ID, v T) {
	r.mu.Lock()
	if r.m == nil {
		r.m = make(map[ID]T)
	}

	if r.tied == nil {
		r.tied = make(map[ID]struct{})
	}

	r.m[id] = v
	_, tied := r.tied[id]
	r.tied[id] = struct{}{}
	r.mu.Unlock()

	if tied {
		return
	}

	Tie(id, func() {
		r.mu.Lock()
		defer r.mu.Unlock()

		delete(r.tied, id)

		if _, ok := r.m[id]; ok {
			delete(r.m, id)
			r.released++
		}
	})
}

// Released is how many entries Bind deleted because their object was
// destroyed (leak checks).
func (r *Registry[T]) Released() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return r.released
}

// take removes and returns the state associated with id.
func (r *Registry[T]) take(id ID) (T, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	v, ok := r.m[id]
	delete(r.m, id)

	return v, ok
}

// Put associates v with id until Delete. Prefer Bind for objects that are
// destroyed while the app runs.
func (r *Registry[T]) Put(id ID, v T) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.m == nil {
		r.m = make(map[ID]T)
	}

	r.m[id] = v
}

// Get returns the state associated with id.
func (r *Registry[T]) Get(id ID) (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	v, ok := r.m[id]

	return v, ok
}

// Delete removes the state associated with id.
func (r *Registry[T]) Delete(id ID) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.m, id)
}

// Len is how many instances have state (tests: leak checks).
func (r *Registry[T]) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return len(r.m)
}

// Values returns a snapshot of every instance's state, in no order
// (leak checks: what the live entries are).
func (r *Registry[T]) Values() []T {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]T, 0, len(r.m))
	for _, v := range r.m {
		out = append(out, v)
	}

	return out
}

// ActionSelector is the selector sent to targets created by NewTarget.
const ActionSelector = "invoke:"

var (
	targets     Registry[func(sender ID)]
	targetClass = LazyClass("BQUIActionTarget", "NSObject", nil, func() []Method {
		return []Method{{Sel: ActionSelector, Fn: invokeTarget}, {Sel: "validateMenuItem:", Fn: validateItem}}
	})
)

// MenuItemGate decides, when set, whether a menu item whose target was
// made here is enabled (AppKit's validateMenuItem:): one check for every
// item, without a validating object per item. The process has one
// NSApp, so one gate: whoever set it last (ui.NewApp; tests build several
// Apps, and the gate holds its App weakly). Main thread.
var MenuItemGate func(item ID) bool

func validateItem(_ ID, _ SEL, item ID) bool {
	return MenuItemGate == nil || MenuItemGate(item)
}

// invokeTarget runs the Go action of target self. The action may free the
// control that owns self, and with it self and sender (a menu rebuilt from
// its own item): both stay alive until the current autorelease pool drains.
func invokeTarget(self ID, _ SEL, sender ID) {
	fn, ok := targets.Get(self)
	if !ok {
		return
	}

	Autorelease(Retain(self))
	Autorelease(Retain(sender))
	fn(sender)
}

// modalTargetClass is targetClass that also answers worksWhenModal with
// YES, so AppKit keeps its menu items enabled while a modal window runs.
var modalTargetClass = LazyClass("BQUIModalActionTarget", "NSObject", nil, func() []Method {
	return []Method{
		{Sel: ActionSelector, Fn: invokeTarget},
		{Sel: "worksWhenModal", Fn: func(ID, SEL) bool { return true }},
		{Sel: "validateMenuItem:", Fn: validateItem},
	}
})

// NewModalTarget is NewTarget for menu items that must work while a modal
// window (an alert, a prompt) runs.
func NewModalTarget(fn func(sender ID)) ID {
	t := Msg(Msg(modalTargetClass(), "alloc"), "init")
	targets.Bind(t, fn)

	return t
}

// NewTarget returns an object, owned by the caller, that calls fn when it
// receives ActionSelector. fn is forgotten when the target is destroyed.
// Controls and menu items do not retain their target: hand it to one with
// Own (or use TargetFor). A target given to performSelector:afterDelay: is
// retained until it fires, so the caller may release it right away.
func NewTarget(fn func(sender ID)) ID {
	t := Msg(Msg(targetClass(), "alloc"), "init")
	targets.Bind(t, fn)

	return t
}

// TargetFor returns a target for fn that owner keeps alive (see Own): set
// it as owner's target, or observe owner's notifications with it.
func TargetFor(owner ID, fn func(sender ID)) ID {
	return Own(owner, NewTarget(fn))
}

// SetTarget replaces the function called by a live target from NewTarget or
// NewModalTarget, keeping its lifetime tie unchanged. It reports false when
// t is not a live target.
func SetTarget(t ID, fn func(sender ID)) bool {
	if _, ok := targets.Get(t); !ok {
		return false
	}

	targets.Put(t, fn)

	return true
}

// TargetCount is how many targets made by NewTarget are alive (tests).
func TargetCount() int { return targets.Len() }

// IsTarget reports whether t is a live target made by NewTarget or
// NewModalTarget.
func IsTarget(t ID) bool {
	_, ok := targets.Get(t)

	return ok
}

// TargetsReleased is how many targets have been destroyed (leak checks).
func TargetsReleased() int { return targets.Released() }

// TargetSites counts the live targets by the Go function each runs, named
// without the module path (leak checks: which closures outlive the
// windows that made them).
func TargetSites() map[string]int {
	out := map[string]int{}

	for _, fn := range targets.Values() {
		name := "?"
		if f := runtime.FuncForPC(reflect.ValueOf(fn).Pointer()); f != nil {
			name = f.Name()
			name = name[strings.LastIndex(name, "/")+1:]
		}

		out[name]++
	}

	return out
}
