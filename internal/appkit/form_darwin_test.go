//go:build darwin

package appkit

import (
	"testing"

	"github.com/paulourio/bqui/internal/objc"
)

func TestPopoverShowAtAndTableHeaderRect(t *testing.T) {
	onMain(t, func() {
		tbl := NewTable(&stubTableSrc{rows: 2, cols: map[string][]CellText{}}, TableOptions{})
		win := NewWindow("header-rect-test", MakeRect(0, 0, 400, 200))
		defer objc.Msg(win, "close")

		AddFilling(objc.Msg(win, "contentView"), tbl.Scroll, 0)
		tbl.SetColumns([]TableColumn{
			{ID: "gutter", Width: 40, Fixed: true},
			{ID: "a", Title: "A", Width: 120},
			{ID: "b", Title: "B", Width: 120},
		})
		tbl.Reload()
		objc.Msg(objc.Msg(win, "contentView"), "layoutSubtreeIfNeeded")
		objc.Msg(win, "orderFront:", objc.Nil)

		rect, header, ok := tbl.HeaderRect("b")
		if !ok || header == objc.Nil || rect.Size.Width <= 0 || rect.Size.Height <= 0 {
			t.Fatalf("HeaderRect(b) = (%+v, %#x, %v)", rect, header, ok)
		}

		if _, _, ok := tbl.HeaderRect("missing"); ok {
			t.Error("HeaderRect(missing) = true")
		}

		content := NewView()
		lbl := Label("Anchored", 0)
		AddFilling(content, lbl, 8)

		pop := NewPopover(content, 180, 80, nil)
		defer pop.Release()
		pop.SetAnimates(false)
		pop.ShowAt(rect, header, EdgeMinY)

		if !pop.Shown() {
			t.Fatal("popover not shown after ShowAt")
		}
	})
}

func TestFieldFrameInvalidAndHandlers(t *testing.T) {
	onMain(t, func() {
		win := NewPlainWindow("Field Test", MakeRect(0, 0, 320, 140))
		defer objc.Msg(win, "close")

		ff := NewFieldFrame("(unbounded)", 200)
		AddFilling(objc.Msg(win, "contentView"), ff.Box, 12)
		objc.Msg(win, "orderFront:", objc.Nil)

		var (
			changed []string
			submits int
			cancels int
		)

		SetTextFieldHandlers(ff.Field, TextFieldHandlers{
			OnChange: func(s string) { changed = append(changed, s) },
			OnSubmit: func() { submits++ },
			OnCancel: func() { cancels++ },
		})

		del := objc.Msg(ff.Field, "delegate")
		if del == objc.Nil {
			t.Fatal("delegate not installed")
		}

		FocusTextField(ff.Field, false)
		objc.Msg(ff.Field, "setStringValue:", objc.String("abc"))
		objc.Msg(del, "controlTextDidChange:", objc.Nil)

		if len(changed) != 1 || changed[0] != "abc" {
			t.Errorf("changed = %v, want [abc]", changed)
		}

		if !objc.Send[bool](del, "control:textView:doCommandBySelector:", ff.Field, objc.Nil, objc.Sel("insertNewline:")) || submits != 1 {
			t.Errorf("insertNewline: submits=%d", submits)
		}

		if !objc.Send[bool](del, "control:textView:doCommandBySelector:", ff.Field, objc.Nil, objc.Sel("cancelOperation:")) || cancels != 1 {
			t.Errorf("cancelOperation: cancels=%d", cancels)
		}

		SetFieldInvalid(ff, true)
		if bw := objc.Send[float64](ff.Box, "borderWidth"); bw != fieldBoxBorderWidth {
			t.Errorf("invalid borderWidth = %v, want %v", bw, fieldBoxBorderWidth)
		}

		if fr := objc.Send[uint64](ff.Field, "focusRingType"); fr != focusRingTypeNone {
			t.Errorf("invalid focusRingType = %d, want %d", fr, focusRingTypeNone)
		}

		SetFieldInvalid(ff, false)
		if bw := objc.Send[float64](ff.Box, "borderWidth"); bw != 0 {
			t.Errorf("valid borderWidth = %v, want 0", bw)
		}

		if fr := objc.Send[uint64](ff.Field, "focusRingType"); fr != focusRingTypeDefault {
			t.Errorf("valid focusRingType = %d, want %d", fr, focusRingTypeDefault)
		}
	})
}
