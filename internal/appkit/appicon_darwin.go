//go:build darwin

package appkit

import (
	"unsafe"

	"github.com/paulourio/bqui/internal/objc"
)

// Bundled reports whether the executable runs inside an app bundle whose
// Info.plist macOS read. An executable installed with go install has
// none, so its main bundle has no identifier.
func Bundled() bool {
	return objc.Msg(objc.Msg(objc.Cls("NSBundle"), "mainBundle"), "bundleIdentifier") != objc.Nil
}

// SetIconOutsideBundle sets icns (the bytes of an .icns file) as app's
// Dock and Command-Tab icon when the executable runs outside an app
// bundle: there macOS finds no icon and shows a generic one. Inside a
// bundle it does nothing, since macOS takes the icon from Info.plist.
// It reports whether it set the icon; false outside a bundle means
// AppKit could not read icns.
func SetIconOutsideBundle(app objc.ID, icns []byte) bool {
	if Bundled() {
		return false
	}

	img := imageFromData(icns)
	if img == objc.Nil {
		return false
	}

	objc.Msg(app, "setApplicationIconImage:", img)
	objc.Release(img) // NSApp keeps its own snapshot

	return true
}

// imageFromData returns a new (+1) NSImage read from b, or Nil when
// AppKit cannot read it.
func imageFromData(b []byte) objc.ID {
	if len(b) == 0 {
		return objc.Nil
	}

	// dataWithBytes:length: copies the bytes.
	data := objc.Msg(objc.Cls("NSData"), "dataWithBytes:length:", unsafe.Pointer(&b[0]), uint64(len(b)))

	return objc.Msg(objc.Msg(objc.Cls("NSImage"), "alloc"), "initWithData:", data)
}
