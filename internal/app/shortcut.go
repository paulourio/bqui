package app

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Mod is a set of keyboard modifiers.
type Mod uint8

// Modifiers, in the order macOS shows them (⌃⌥⇧⌘).
const (
	ModCtrl Mod = 1 << iota
	ModAlt
	ModShift
	ModCmd
)

// AppKit's NSEventModifierFlags bits for the modifiers.
const (
	appkitShift   uint64 = 1 << 17
	appkitControl uint64 = 1 << 18
	appkitOption  uint64 = 1 << 19
	appkitCommand uint64 = 1 << 20
)

// ModsFromFlags converts NSEvent modifier flags to Mod, ignoring Caps Lock,
// the numeric pad and function flags.
func ModsFromFlags(flags uint64) Mod {
	var m Mod

	for _, p := range []struct {
		flag uint64
		mod  Mod
	}{{appkitControl, ModCtrl}, {appkitOption, ModAlt}, {appkitShift, ModShift}, {appkitCommand, ModCmd}} {
		if flags&p.flag != 0 {
			m |= p.mod
		}
	}

	return m
}

// AppKitMask returns m as an NSEventModifierFlags mask (for menu items).
func (m Mod) AppKitMask() uint64 {
	var f uint64

	for _, p := range []struct {
		mod  Mod
		flag uint64
	}{{ModCtrl, appkitControl}, {ModAlt, appkitOption}, {ModShift, appkitShift}, {ModCmd, appkitCommand}} {
		if m&p.mod != 0 {
			f |= p.flag
		}
	}

	return f
}

// Shortcut is one key with its modifiers. Key is canonical: a lowercase
// letter, a digit, another single printable character such as "." or "[",
// or a named key (see namedKeys).
type Shortcut struct {
	Key  string
	Mods Mod
}

// namedKey describes a key that has a name in keybindings.json.
type namedKey struct {
	name   string
	glyph  string // shown in menus and tooltips
	menu   string // AppKit key-equivalent characters
	monaco string // monaco.KeyCode name
}

// AppKit's function-key characters (NSUpArrowFunctionKey and friends).
const (
	fnUp       = '\uF700'
	fnDown     = '\uF701'
	fnLeft     = '\uF702'
	fnRight    = '\uF703'
	fnF1       = '\uF704'
	fnDelete   = '\uF728'
	fnHome     = '\uF729'
	fnEnd      = '\uF72B'
	fnPageUp   = '\uF72C'
	fnPageDown = '\uF72D'

	maxFKey = 19
)

var namedKeys = []namedKey{
	{"enter", "↩", "\r", "Enter"},
	{"escape", "⎋", "\x1b", "Escape"},
	{"tab", "⇥", "\t", "Tab"},
	{"space", "Space", " ", "Space"},
	{"backspace", "⌫", "\x08", "Backspace"},
	{"delete", "⌦", string(fnDelete), "Delete"},
	{"up", "↑", string(fnUp), "UpArrow"},
	{"down", "↓", string(fnDown), "DownArrow"},
	{"left", "←", string(fnLeft), "LeftArrow"},
	{"right", "→", string(fnRight), "RightArrow"},
	{"home", "↖", string(fnHome), "Home"},
	{"end", "↘", string(fnEnd), "End"},
	{"pageup", "⇞", string(fnPageUp), "PageUp"},
	{"pagedown", "⇟", string(fnPageDown), "PageDown"},
}

// keyAliases maps other spellings to canonical key names.
var keyAliases = map[string]string{
	"return": "enter", "esc": "escape", "del": "delete",
	"uparrow": "up", "downarrow": "down", "leftarrow": "left", "rightarrow": "right",
}

// modNames maps modifier spellings to modifiers.
var modNames = map[string]Mod{
	"cmd": ModCmd, "meta": ModCmd, "command": ModCmd,
	"ctrl": ModCtrl, "control": ModCtrl,
	"alt": ModAlt, "option": ModAlt, "opt": ModAlt,
	"shift": ModShift,
}

// monacoPunct maps punctuation to monaco.KeyCode names (US layout, as
// Monaco's own keybindings use).
var monacoPunct = map[string]string{
	";": "Semicolon", "=": "Equal", ",": "Comma", "-": "Minus", ".": "Period",
	"/": "Slash", "`": "Backquote", "[": "BracketLeft", "\\": "Backslash",
	"]": "BracketRight", "'": "Quote",
}

func findNamed(key string) (namedKey, bool) {
	for _, n := range namedKeys {
		if n.name == key {
			return n, true
		}
	}

	return namedKey{}, false
}

// fKey returns n for "fn" with 1 ≤ n ≤ 19.
func fKey(key string) (int, bool) {
	rest, ok := strings.CutPrefix(key, "f")
	if !ok || rest == "" || rest[0] == '0' {
		return 0, false
	}

	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 || n > maxFKey {
		return 0, false
	}

	return n, true
}

// fKeyChars holds AppKit's characters for F1…F19, by number.
var fKeyChars = func() (a [maxFKey + 1]string) {
	r := rune(fnF1)
	for i := 1; i <= maxFKey; i++ {
		a[i] = string(r)
		r++
	}

	return a
}()

// errChord is returned for space-separated key sequences.
var errChord = errors.New("chords (key sequences) are not supported")

// ParseShortcut parses a keybindings.json key such as "cmd+shift+f",
// "ctrl+enter" or "f5". Modifiers and names are case-insensitive.
func ParseShortcut(s string) (Shortcut, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return Shortcut{}, errors.New("empty key")
	}

	if strings.ContainsAny(s, " \t") {
		return Shortcut{}, errChord
	}

	var mods []string

	key := s

	switch {
	case s == "+":
	case strings.HasSuffix(s, "++"):
		key = "+"
		mods = strings.Split(strings.TrimSuffix(s, "++"), "+")
	default:
		parts := strings.Split(s, "+")
		key = parts[len(parts)-1]
		mods = parts[:len(parts)-1]
	}

	var sc Shortcut

	for _, m := range mods {
		mod, ok := modNames[m]
		if !ok {
			return Shortcut{}, fmt.Errorf("unknown modifier %q", m)
		}

		sc.Mods |= mod
	}

	k, err := canonicalKey(key)
	if err != nil {
		return Shortcut{}, err
	}

	sc.Key = k

	return sc, nil
}

func canonicalKey(key string) (string, error) {
	if key == "" {
		return "", errors.New("missing key after the modifiers")
	}

	if a, ok := keyAliases[key]; ok {
		key = a
	}

	if _, ok := findNamed(key); ok {
		return key, nil
	}

	if _, ok := fKey(key); ok {
		return key, nil
	}

	r, size := utf8.DecodeRuneInString(key)
	if size == len(key) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) {
		return string(unicode.ToLower(r)), nil
	}

	return "", fmt.Errorf("unknown key %q", key)
}

// String returns the canonical keybindings.json form, such as
// "ctrl+alt+shift+cmd+f".
func (sc Shortcut) String() string {
	var b strings.Builder

	for _, p := range []struct {
		mod  Mod
		name string
	}{{ModCtrl, "ctrl"}, {ModAlt, "alt"}, {ModShift, "shift"}, {ModCmd, "cmd"}} {
		if sc.Mods&p.mod != 0 {
			b.WriteString(p.name + "+")
		}
	}

	b.WriteString(sc.Key)

	return b.String()
}

// Symbols returns the shortcut as macOS shows it, such as "⇧⌘F" or "⌘↩".
func (sc Shortcut) Symbols() string {
	var b strings.Builder

	for _, p := range []struct {
		mod Mod
		sym string
	}{{ModCtrl, "⌃"}, {ModAlt, "⌥"}, {ModShift, "⇧"}, {ModCmd, "⌘"}} {
		if sc.Mods&p.mod != 0 {
			b.WriteString(p.sym)
		}
	}

	if n, ok := findNamed(sc.Key); ok {
		b.WriteString(n.glyph)
	} else {
		b.WriteString(strings.ToUpper(sc.Key)) // letters and F-keys
	}

	return b.String()
}

func isFKey(key string) bool {
	_, ok := fKey(key)

	return ok
}

// MenuKey returns the AppKit key-equivalent characters for the key.
func (sc Shortcut) MenuKey() string {
	if n, ok := findNamed(sc.Key); ok {
		return n.menu
	}

	if n, ok := fKey(sc.Key); ok {
		return fKeyChars[n]
	}

	return sc.Key
}

// MonacoKey returns the monaco.KeyCode name of the key; false when Monaco
// has no code for it (shifted punctuation such as ">", other characters).
func (sc Shortcut) MonacoKey() (string, bool) {
	k := sc.Key

	if n, ok := findNamed(k); ok {
		return n.monaco, true
	}

	if isFKey(k) {
		return strings.ToUpper(k), true
	}

	if len(k) == 1 {
		switch c := k[0]; {
		case c >= 'a' && c <= 'z':
			return "Key" + strings.ToUpper(k), true
		case c >= '0' && c <= '9':
			return "Digit" + k, true
		}
	}

	code, ok := monacoPunct[k]

	return code, ok
}

// Dispatchable reports whether the window sees the key before the focused
// view: with Command or Control, or a function key. Other keys go to the
// focused view directly.
func (sc Shortcut) Dispatchable() bool {
	return sc.Mods&(ModCmd|ModCtrl) != 0 || isFKey(sc.Key)
}

// eventKey canonicalizes the characters of a key event (AppKit's
// charactersIgnoringModifiers, or a menu key equivalent).
func eventKey(chars string) (string, bool) {
	r, size := utf8.DecodeRuneInString(chars)
	if size != len(chars) || r == utf8.RuneError {
		return "", false
	}

	switch r {
	case '\r', '\x03':
		return "enter", true
	case '\x1b':
		return "escape", true
	case '\t', '\x19':
		return "tab", true
	case ' ':
		return "space", true
	case '\x7f', '\x08':
		return "backspace", true
	}

	if r >= fnF1 && r < fnF1+maxFKey {
		return "f" + strconv.Itoa(int(r-fnF1)+1), true
	}

	for _, n := range namedKeys {
		if n.menu == chars {
			return n.name, true
		}
	}

	if !unicode.IsPrint(r) || unicode.IsSpace(r) {
		return "", false
	}

	return string(unicode.ToLower(r)), true
}

// KeyCandidates returns the shortcuts a key event may stand for. chars is
// the event's charactersIgnoringModifiers, which carries Shift ("T", ">");
// unshifted is the same key without Shift (only needed with Shift). A
// shifted letter is the letter with Shift. A shifted punctuation key
// matches either its shifted character or its unshifted key, with Shift.
func KeyCandidates(chars, unshifted string, mods Mod) []Shortcut {
	k, ok := eventKey(chars)
	if !ok {
		return nil
	}

	out := []Shortcut{{Key: k, Mods: mods}}

	if mods&ModShift == 0 {
		return out
	}

	if u, ok := eventKey(unshifted); ok && u != k {
		out = append(out, Shortcut{Key: u, Mods: mods})
	}

	return out
}

// ShortcutFromMenu returns the shortcut of an AppKit menu key equivalent;
// mods 0 means Command, and an uppercase letter implies Shift, as AppKit
// reads them.
func ShortcutFromMenu(key string, mods uint64) (Shortcut, bool) {
	if key == "" {
		return Shortcut{}, false
	}

	if mods == 0 {
		mods = appkitCommand
	}

	m := ModsFromFlags(mods)

	if r, _ := utf8.DecodeRuneInString(key); unicode.IsUpper(r) {
		m |= ModShift
	}

	k, ok := eventKey(key)
	if !ok {
		return Shortcut{}, false
	}

	return Shortcut{Key: k, Mods: m}, true
}

// Context is the set of focus conditions that hold for a key event.
type Context uint8

// Focus conditions, named in keybindings.json "when" clauses by whenKeys.
const (
	CtxEditor    Context = 1 << iota // the SQL editor has focus
	CtxTextInput                     // the editor or a native text field
	CtxList                          // any list, tree or table
	CtxExplorer                      // the explorer tree
	CtxWorkbooks                     // the Workbooks tree
	CtxResults                       // the results grid
)

// whenKeys are the condition names of "when" clauses for bqui commands.
var whenKeys = map[string]Context{
	"editorFocus":     CtxEditor,
	"editorTextFocus": CtxEditor,
	"textInputFocus":  CtxTextInput,
	"listFocus":       CtxList,
	"explorerFocus":   CtxExplorer,
	"workbooksFocus":  CtxWorkbooks,
	"resultsFocus":    CtxResults,
}

// MaxWhenTerms is the most conditions a "when" clause joins.
const MaxWhenTerms = 8

// When is a conjunction of focus conditions, each possibly negated. The
// zero When always holds.
type When struct {
	all, none Context
}

// ParseWhen parses a "when" clause of up to MaxWhenTerms conditions joined
// by "&&", each optionally negated with "!".
func ParseWhen(s string) (When, error) {
	if strings.TrimSpace(s) == "" {
		return When{}, errors.New("empty condition")
	}

	if strings.Contains(s, "||") || strings.ContainsAny(s, "()=<>~") {
		return When{}, fmt.Errorf("condition %q: only && and ! are supported", s)
	}

	terms := strings.Split(s, "&&")
	if len(terms) > MaxWhenTerms {
		return When{}, fmt.Errorf("condition %q: more than %d terms", s, MaxWhenTerms)
	}

	var w When

	for _, t := range terms {
		t = strings.TrimSpace(t)
		name, neg := strings.CutPrefix(t, "!")
		name = strings.TrimSpace(name)

		c, ok := whenKeys[name]
		if !ok {
			return When{}, fmt.Errorf("condition %q: unknown key %q", s, name)
		}

		if neg {
			w.none |= c
		} else {
			w.all |= c
		}
	}

	return w, nil
}

// Eval reports whether the clause holds in ctx.
func (w When) Eval(ctx Context) bool {
	return ctx&w.all == w.all && ctx&w.none == 0
}
