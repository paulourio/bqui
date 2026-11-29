//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestMenuItemImage checks that Symbol puts an image on the built item,
// Mirror keeps it, and items without a Symbol (or with an unknown one)
// get none.
func TestMenuItemImage(t *testing.T) {
	onMain(t, func() {
		for _, c := range []struct {
			name string
			it   MenuItem
			want bool
		}{
			{"symbol", MenuItem{Title: "Copy", Symbol: "doc.on.doc", Run: func() {}}, true},
			{"mirrored", MenuItem{Title: "Insert", Symbol: "text.insert", Mirror: true, Run: func() {}}, true},
			{"submenu", MenuItem{Title: "Theme", Symbol: "paintpalette", Submenu: &Menu{Title: "Theme"}}, true},
			{"none", MenuItem{Title: "Plain", Run: func() {}}, false},
			{"unknown", MenuItem{Title: "Typo", Symbol: "bqui.no.such.symbol", Run: func() {}}, false},
		} {
			mi := buildItem(c.it)
			img := objc.Msg(mi, "image")

			if got := img != objc.Nil; got != c.want {
				t.Errorf("%s: has image %v, want %v", c.name, got, c.want)
			}

			if img != objc.Nil && !objc.Send[bool](img, "isTemplate") {
				t.Errorf("%s: image is not a template, so it will not follow the menu's text color", c.name)
			}
		}
	})
}
