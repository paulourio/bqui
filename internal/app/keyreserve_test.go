package app

import "testing"

// reservedKeys are keys a bqui default must not take: macOS system
// shortcuts, keys of bqui's built-in menu items (which stay outside the
// keymap), and Monaco's macOS defaults. Keys of shortcuts that need no
// Command or Control are left out, since a bqui default cannot use them.
var reservedKeys = map[string]string{
	// macOS.
	"cmd+space":        "Spotlight",
	"ctrl+cmd+space":   "Character Viewer",
	"cmd+tab":          "app switcher",
	"cmd+`":            "next window",
	"cmd+shift+3":      "screenshot",
	"cmd+shift+4":      "screenshot of a part",
	"cmd+shift+5":      "screenshot tools",
	"ctrl+shift+cmd+3": "screenshot to the clipboard",
	"ctrl+shift+cmd+4": "screenshot of a part to the clipboard",
	"ctrl+cmd+q":       "Lock Screen",
	"alt+cmd+escape":   "Force Quit",
	"alt+cmd+d":        "show or hide the Dock",
	"cmd+shift+/":      "Help menu search",
	"alt+cmd+8":        "Accessibility Zoom",
	"alt+cmd+=":        "Accessibility Zoom In",
	"alt+cmd+-":        "Accessibility Zoom Out",
	"alt+cmd+\\":       "Accessibility Zoom smoothing",
	"ctrl+alt+cmd+8":   "Invert Colors",
	"ctrl+up":          "Mission Control",
	"ctrl+down":        "App Exposé",
	"ctrl+left":        "move a space left",
	"ctrl+right":       "move a space right",
	"cmd+h":            "Hide bqui",
	"alt+cmd+h":        "Hide Others",
	"cmd+q":            "Quit",
	"cmd+w":            "Close Window",
	"cmd+m":            "Minimize",
	"ctrl+cmd+f":       "Enter Full Screen",
	// bqui's built-in menu items.
	"cmd+z":       "Undo",
	"cmd+shift+z": "Redo",
	"cmd+x":       "Cut",
	"cmd+c":       "Copy",
	"cmd+v":       "Paste",
	"cmd+a":       "Select All",
	"cmd+f":       "Find…",
	"alt+cmd+f":   "Find and Replace…",
	"cmd+g":       "Find Next",
	"cmd+shift+g": "Find Previous",
	"cmd+shift+p": "Command Palette…",
	"ctrl+cmd+s":  "Show/Hide Sidebar",
	"ctrl+cmd+i":  "Show/Hide Inspector",
	// Monaco on macOS.
	"cmd+/":             "Toggle Line Comment",
	"cmd+d":             "Add Selection to Next Find Match",
	"cmd+k":             "chord prefix (⌘K ⌘C …)",
	"cmd+l":             "Expand Line Selection",
	"cmd+shift+l":       "Select All Occurrences",
	"cmd+f2":            "Change All Occurrences",
	"cmd+]":             "Indent Line",
	"cmd+[":             "Outdent Line",
	"cmd+shift+k":       "Delete Line",
	"cmd+u":             "Cursor Undo",
	"cmd+shift+\\":      "Go to Bracket",
	"alt+cmd+[":         "Fold",
	"alt+cmd+]":         "Unfold",
	"cmd+shift+o":       "Go to Symbol",
	"ctrl+g":            "Go to Line",
	"ctrl+j":            "Join Lines",
	"cmd+shift+space":   "Trigger Parameter Hints",
	"ctrl+space":        "Trigger Suggest",
	"alt+cmd+up":        "Add Cursor Above",
	"alt+cmd+down":      "Add Cursor Below",
	"cmd+.":             "Quick Fix",
	"cmd+i":             "Trigger Suggest",
	"cmd+enter":         "Insert Line Below",
	"cmd+shift+enter":   "Insert Line Above",
	"f1":                "Command Palette",
	"f2":                "Rename Symbol",
	"f3":                "Find Next",
	"f8":                "Go to Next Problem",
	"shift+f8":          "Go to Previous Problem",
	"alt+f12":           "Peek Definition",
	"shift+f12":         "Go to References",
	"f12":               "Go to Definition",
	"ctrl+shift+cmd+up": "Expand Selection",
}

// allowedReserved are the reserved keys bqui takes on purpose, with the
// reason. Each must be a default.
var allowedReserved = map[string]string{
	"cmd+.":           "Stop; Quick Fix stays on the light bulb and the context menu",
	"cmd+i":           "Insert Reference; Trigger Suggest stays on ⌃Space",
	"cmd+enter":       "Run, the usual SQL editor key",
	"cmd+shift+enter": "Run Statement at Cursor",
	"f12":             "Go to Definition runs Monaco's own action",
	"ctrl+j":          "Show Hover; Join Lines stays in the F1 palette",
}

// TestDefaultKeysAvoidOption keeps ⌥ out of bqui's defaults: on layouts
// such as Dvorak, ⌥ with a character key types an accent instead.
func TestDefaultKeysAvoidOption(t *testing.T) {
	for _, d := range defaultsFor(Tabs{Lineage: true}) {
		if mustShortcut(t, d.key).Mods&ModAlt != 0 {
			t.Errorf("default %s (%s) uses ⌥", d.key, d.cmd)
		}
	}
}

// TestDefaultKeysAvoidReserved keeps bqui's defaults off the keys of
// macOS, the built-in menu items and Monaco, except the deliberate ones
// in allowedReserved.
func TestDefaultKeysAvoidReserved(t *testing.T) {
	reserved := map[Shortcut]string{}
	for k, what := range reservedKeys {
		reserved[mustShortcut(t, k)] = what
	}

	allowed := map[Shortcut]bool{}
	for k := range allowedReserved {
		allowed[mustShortcut(t, k)] = true
	}

	defaults := map[Shortcut]bool{}

	for _, d := range defaultsFor(Tabs{Lineage: true}) {
		sc := mustShortcut(t, d.key)
		defaults[sc] = true

		if what, ok := reserved[sc]; ok && !allowed[sc] {
			t.Errorf("default %s (%s) takes %s's key", d.key, d.cmd, what)
		}
	}

	for k := range allowedReserved {
		if !defaults[mustShortcut(t, k)] {
			t.Errorf("allowed key %s is no longer a default; drop it from allowedReserved", k)
		}
	}
}
