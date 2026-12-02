package settings

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/paulourio/bqlang/bqconfig"
)

// The font_family keys name an installed font family for the editor and for
// the results. Unset (or "") keeps the default: Fira Code, which bqui
// embeds, for the editor, and the system's grid fonts for the results. The
// Settings window offers the families the app lists (SetFontFamilies); a
// hand-edited file may name any family, and the app warns about one it
// cannot use.

// maxFontFamilyBytes bounds a font_family value: family names are short.
const maxFontFamilyBytes = 256

// Font family keys.
const (
	EditorFontFamily  = "ui.editor.font_family"
	ResultsFontFamily = "ui.results.font_family"
)

// fontLists holds the app's family lists for the pickers.
var fontLists struct {
	sync.Mutex

	editor, results func() []string
}

// SetFontFamilies gives the font_family pickers their families: editor for
// ui.editor.font_family (bqui offers monospaced ones) and results for
// ui.results.font_family (ones whose digits have one width). A nil list,
// as in tests and the generated doc, offers only the default.
func SetFontFamilies(editor, results func() []string) {
	fontLists.Lock()
	defer fontLists.Unlock()

	fontLists.editor, fontLists.results = editor, results
}

func fontFamilySetting(path, title, desc, defaultTitle string, list func() func() []string) Setting {
	return Setting{
		Path: path, Title: title, Description: desc, Kind: bqconfig.KindEnum,
		Default: "", Combine: bqconfig.CombineNearest,
		UserOnly:     true,
		convert:      asFontFamily,
		docValues:    "the name of an installed font family, such as `\"Menlo\"`",
		defaultTitle: defaultTitle,
		fontList:     list,
		enumFrom: func(own map[string]any) []string {
			current, _ := lookup(own, strings.Split(path, ".")).(string)

			return lockedFontChoices(list, current)
		},
	}
}

// FontChoices is a font_family key's picker entries for the value the
// file holds (nil when unset), from the app's latest lists, so a picker can
// follow a new list without reading the file again; ok is false for other
// keys.
func (s Setting) FontChoices(value any) (choices []string, ok bool) {
	if s.fontList == nil {
		return nil, false
	}

	current, _ := value.(string)

	return lockedFontChoices(s.fontList, current), true
}

func lockedFontChoices(list func() func() []string, current string) []string {
	fontLists.Lock()
	families := list()
	fontLists.Unlock()

	return fontChoices(families, current)
}

// fontChoices is a picker's entries: the default (""), the families, and
// the file's current family when the list lacks it (not installed, or not
// offered), so the picker can show it.
func fontChoices(families func() []string, current string) []string {
	out := []string{""}
	if families != nil {
		out = append(out, families()...)
	}

	if current != "" && !slices.Contains(out, current) {
		out = append(out, current)
	}

	return out
}

func asFontFamily(v any) (any, error) {
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("use a font family's name, not %v", v)
	}

	if len(s) > maxFontFamilyBytes {
		return nil, fmt.Errorf("a font family's name is at most %d bytes", maxFontFamilyBytes)
	}

	if strings.ContainsFunc(s, unicode.IsControl) {
		return nil, fmt.Errorf("a font family's name has no control characters, not %q", s)
	}

	return s, nil
}

// EnumTitle is how the Settings window shows an enum value: the default's
// title for "" when the key has one.
func (s Setting) EnumTitle(v string) string {
	switch {
	case v == "" && s.defaultTitle != "":
		return s.defaultTitle
	case v == "":
		return "(empty)"
	default:
		return v
	}
}
