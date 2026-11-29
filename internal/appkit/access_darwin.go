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

// SetAccessibilityLabel names a control or text for VoiceOver.
func SetAccessibilityLabel(v objc.ID, label string) {
	objc.Msg(v, "setAccessibilityLabel:", objc.String(label))
}
