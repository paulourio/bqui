//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// TestFindMenuItem finds items by the path a user reads: a plain title at
// the top level, "Copy ▸ Row as JSON" inside a submenu. A submenu title
// alone finds the submenu item, a leaf title does not match inside a
// submenu unless named by its path, and separators never match.
func TestFindMenuItem(t *testing.T) {
	ran := ""
	run := func(name string) func() { return func() { ran = name } }
	items := []MenuItem{
		{Title: "Copy Rows", Run: run("rows")},
		{Title: "Copy", Submenu: &Menu{Title: "Copy", Items: []MenuItem{
			{Title: "Row as JSON", Run: run("json")},
			{},
			{Title: "All", Run: run("all")},
		}}},
		{},
		{Title: "Auto-fit Column Widths", Run: run("fit")},
	}

	for _, c := range []struct {
		path, want string
		ok         bool
	}{
		{"Copy Rows", "rows", true},
		{"Copy ▸ Row as JSON", "json", true},
		{"Copy" + MenuPathSep + "All", "all", true},
		{"Copy▸All", "all", true},
		{"Auto-fit Column Widths", "fit", true},
		{"Row as JSON", "", false},     // only inside its submenu
		{"Copy ▸ Missing", "", false},  // no such leaf
		{"Copy Rows ▸ All", "", false}, // not a submenu
		{"", "", false},                // separators never match
		{"Copy ▸ ", "", false},         // nor the submenu's separator
		{"Nothing ▸ Row as JSON", "", false},
	} {
		ran = ""

		it, ok := FindMenuItem(items, c.path)
		if ok && it.Run != nil {
			it.Run()
		}

		if ok != c.ok || ran != c.want {
			t.Errorf("FindMenuItem(%q) = ok %v, ran %q; want %v, %q", c.path, ok, ran, c.ok, c.want)
		}
	}

	if it, ok := FindMenuItem(items, "Copy"); !ok || it.Submenu == nil {
		t.Errorf("FindMenuItem(Copy) = %+v, %v; want the submenu item", it, ok)
	}
}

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
