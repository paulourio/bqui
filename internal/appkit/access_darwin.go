//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// SetAccessibilityGroup makes a plain view an accessibility group that
// VoiceOver announces by label and UI checks find by identifier.
// SetIdentifier sets only the user interface identifier, not this one.
func SetAccessibilityGroup(v objc.ID, label, identifier string) {
	objc.Msg(v, "setAccessibilityElement:", true)
	objc.Msg(v, "setAccessibilityRole:", objc.String("AXGroup"))
	objc.Msg(v, "setAccessibilityLabel:", objc.String(label))
	objc.Msg(v, "setAccessibilityIdentifier:", objc.String(identifier))
}

// SetAccessibilityLabel names a control or text for VoiceOver. A cell
// based control (a text field, a pop-up button) is represented by its
// cell, so the cell gets the label too.
func SetAccessibilityLabel(v objc.ID, label string) {
	objc.Msg(v, "setAccessibilityLabel:", objc.String(label))

	if objc.RespondsTo(v, "cell") {
		if cell := objc.Msg(v, "cell"); cell != objc.Nil {
			objc.Msg(cell, "setAccessibilityLabel:", objc.String(label))
		}
	}
}
