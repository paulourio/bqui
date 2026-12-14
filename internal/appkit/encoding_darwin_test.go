//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

// AppKit reads an override's type encoding through
// methodSignatureForSelector: (NSInvocation, accessibility, undo). The Go
// overrides used to register purego's encoding of the Go func: hitTest:
// without its CGPoint, mouseDown: returning an object.
func TestOverridesKeepAppKitSignatures(t *testing.T) {
	onMain(t, func() {
		for _, tc := range []struct {
			class     objc.ID
			sel, ret  string
			arguments uint64
		}{
			{gridHeaderClass(), "mouseDown:", "v", 3},
			{boxOverlayClass(), "hitTest:", "@", 3},
			{selectionRowViewClass(), "drawSelectionInRect:", "v", 3},
		} {
			sig := objc.Msg(tc.class, "instanceMethodSignatureForSelector:", objc.ID(objc.Sel(tc.sel)))
			if sig == objc.Nil {
				t.Errorf("%s: no method signature", tc.sel)

				continue
			}

			// methodReturnType is a C string; NSString copies it.
			ret := objc.GoString(objc.Msg(objc.Cls("NSString"), "stringWithUTF8String:", objc.Msg(sig, "methodReturnType")))
			if n := objc.Send[uint64](sig, "numberOfArguments"); n != tc.arguments || ret != tc.ret {
				t.Errorf("%s: %d arguments, returns %q; want %d, %q", tc.sel, n, ret, tc.arguments, tc.ret)
			}
		}
	})
}

// Strings with invalid UTF-8 reach selectors that take no nil: text
// measuring, outline body spans with a tooltip and a link, file URLs,
// column titles, tab bars, controls, windows and toolbars. None raises,
// and file URLs of empty or NUL-holding paths are nil.
func TestInvalidUTF8StringsDoNotRaise(t *testing.T) {
	onMain(t, func() {
		bad := "col\xffname"

		// 1. measureStringWithFont: [[NSAttributedString alloc] initWithString:nil attributes:...]
		sz := measureStringWithFont(bad, objc.Nil)
		if sz.Width <= 0 {
			t.Errorf("measureStringWithFont(%q) width = %v, want > 0", bad, sz.Width)
		}

		// 2. Outline body span attributes: valid Text with invalid-UTF8 ToolTip/Link
		// passes value=Nil into [NSMutableAttributedString addAttribute:value:range:].
		attr, _, _ := bodyAttributed([]Span{{
			Text:    "READ $1",
			ToolTip: "bad\xfftip",
			Link:    "var:\xff1",
		}}, uiSystemFont(), 0)
		if attr == objc.Nil {
			t.Fatal("bodyAttributed returned Nil")
		}

		// 3. fileURL(bad) -> +[NSURL fileURLWithPath:nsString(bad)], and fileURL("")
		// or embedded-NUL paths return Nil without crashing OpenFileWith or RevealInFinder.
		if u := fileURL(bad); u == objc.Nil {
			t.Errorf("fileURL(%q) returned Nil", bad)
		}
		if u := fileURL(""); u != objc.Nil {
			t.Errorf("fileURL(\"\") = %#x, want Nil", u)
		}
		if u := fileURL("\x00foo"); u != objc.Nil {
			t.Errorf("fileURL(\"\\x00foo\") = %#x, want Nil", u)
		}
		if _, _, ok := OpenFileWith("", ""); ok {
			t.Error("OpenFileWith(\"\", \"\") = true, want false")
		}
		RevealInFinder("")

		// 4. Table column header title: [NSCell setStringValue:nsString(bad)].
		tbl := NewTable(emptyTableSource{}, TableOptions{})
		tbl.SetColumns([]TableColumn{{ID: "c0", Title: bad, Width: 100}})

		// 5. TabBar.restyle: [[NSAttributedString alloc] initWithString:nsString(bad) attributes:...].
		tb := NewTabBar([]string{bad}, func(int) {})
		_ = tb

		// 6. Controls, windows, and toolbars with invalid UTF-8 strings.
		_ = Button(bad, func() {})
		_ = Checkbox(bad, false, nil)
		_ = Radio(bad, false, nil)

		win := NewWindow(bad, MakeRect(0, 0, 200, 120))
		defer objc.Msg(win, "close")
		SetToolbar(win, bad, []*ToolbarItem{{ID: bad, Kind: ToolbarButton, Label: bad, ToolTip: bad}})

		plain := NewPlainWindow(bad, MakeRect(0, 0, 200, 120))
		defer objc.Msg(plain, "close")
	})
}

type emptyTableSource struct{}

func (emptyTableSource) NumberOfRows() int { return 0 }

func (emptyTableSource) CellText(int, string) CellText { return CellText{} }

func (emptyTableSource) RowSeparator(int) bool { return false }
