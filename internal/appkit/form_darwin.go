//go:build darwin

package appkit

import "github.com/paulourio/bqui/internal/objc"

// NewPanelWindow creates a fixed-size titled, closable window (settings).
func NewPanelWindow(title string, frame Rect) objc.ID {
	w := objc.Msg(objc.Msg(objc.Cls("NSWindow"), "alloc"),
		"initWithContentRect:styleMask:backing:defer:", frame, WindowStyleTitled|WindowStyleClosable, backingStoreBuffered, false)
	objc.Msg(w, "setTitle:", objc.String(title))
	objc.Msg(w, "setReleasedWhenClosed:", false)

	return w
}

// TextField creates an editable single-line text field. When width <= 0,
// no fixed width constraint is added so its container controls its width.
func TextField(placeholder string, width float64) objc.ID {
	return textField(objc.Cls("NSTextField"), placeholder, width)
}

func textField(cls objc.ID, placeholder string, width float64) objc.ID {
	f := objc.Msg(cls, "textFieldWithString:", objc.String(""))
	objc.Msg(f, "setPlaceholderString:", objc.String(placeholder))
	FitUIFont(f)
	UseAutoLayout(f)
	if width > 0 {
		Activate(EqualConst(Anchor(f, "widthAnchor"), width))
	}

	return f
}

// StringValue reads a control's stringValue.
func StringValue(control objc.ID) string {
	return objc.GoString(objc.Msg(control, "stringValue"))
}

// Button creates a push button that runs fn.
func Button(title string, fn func()) objc.ID {
	target := objc.NewTarget(func(objc.ID) { fn() })
	b := objc.Msg(objc.Cls("NSButton"), "buttonWithTitle:target:action:",
		objc.String(title), target, objc.Sel(objc.ActionSelector))

	objc.Own(b, target) // the button keeps its target
	FitUIFont(b)

	return b
}

// PopUp creates a pop-up button listing titles, with selected chosen.
// onChange, when set, receives the index the user picks.
func PopUp(titles []string, selected int, onChange func(index int)) objc.ID {
	return newPopUp(objc.Cls("NSPopUpButton"), titles, selected, onChange)
}

func newPopUp(cls objc.ID, titles []string, selected int, onChange func(index int)) objc.ID {
	p := objc.Msg(objc.Msg(objc.Msg(cls, "alloc"), "initWithFrame:pullsDown:", MakeRect(0, 0, 0, 0), false), "autorelease")
	for _, t := range titles {
		objc.Msg(p, "addItemWithTitle:", nsString(t))
	}

	SelectPopUp(p, selected)
	FitUIFont(p)

	if onChange != nil {
		objc.Msg(p, "setTarget:", objc.TargetFor(p, func(objc.ID) { onChange(PopUpIndex(p)) }))
		objc.Msg(p, "setAction:", objc.Sel(objc.ActionSelector))
	}

	UseAutoLayout(p)

	return p
}

// SetPopUpItems replaces a pop-up button's titles and selects selected.
func SetPopUpItems(p objc.ID, titles []string, selected int) {
	objc.Msg(p, "removeAllItems")

	for _, t := range titles {
		objc.Msg(p, "addItemWithTitle:", nsString(t))
	}

	SelectPopUp(p, selected)
}

// SelectPopUp selects the item at index.
func SelectPopUp(p objc.ID, index int) { objc.Msg(p, "selectItemAtIndex:", int64(index)) }

// PopUpIndex is the selected item's index, -1 for none.
func PopUpIndex(p objc.ID) int { return int(objc.Send[int64](p, "indexOfSelectedItem")) }

// Checkbox creates a check box; onChange, when set, receives its state
// when the user clicks it.
func Checkbox(title string, on bool, onChange func(on bool)) objc.ID {
	return checkbox(objc.Cls("NSButton"), title, on, onChange)
}

func checkbox(cls objc.ID, title string, on bool, onChange func(on bool)) objc.ID {
	var b objc.ID

	// The button keeps its target (controls do not retain one).
	t := objc.NewTarget(func(objc.ID) {
		if onChange != nil {
			onChange(Checked(b))
		}
	})
	b = objc.Msg(cls, "checkboxWithTitle:target:action:", objc.String(title),
		t, objc.Sel(objc.ActionSelector))
	objc.Own(b, t)
	FitUIFont(b)
	SetChecked(b, on)

	return b
}

// Radio creates a radio button. Radio buttons that share a superview
// form one group: AppKit turns the others off when one is clicked.
// onChange, when set, runs when the user clicks it.
func Radio(title string, on bool, onChange func()) objc.ID {
	t := objc.NewTarget(func(objc.ID) {
		if onChange != nil {
			onChange()
		}
	})
	b := objc.Msg(objc.Cls("NSButton"), "radioButtonWithTitle:target:action:", objc.String(title),
		t, objc.Sel(objc.ActionSelector))
	objc.Own(b, t) // the button keeps its target
	FitUIFont(b)
	SetChecked(b, on)

	return b
}

// SetEnabled enables or disables a control.
func SetEnabled(control objc.ID, on bool) { objc.Msg(control, "setEnabled:", on) }

// SetChecked sets a check box's state.
func SetChecked(b objc.ID, on bool) {
	state := int64(0)
	if on {
		state = 1 // NSControlStateValueOn
	}

	objc.Msg(b, "setState:", state)
}

// Checked reports whether a check box is on.
func Checked(b objc.ID) bool { return objc.Send[int64](b, "state") == 1 }

// SetDefaultButton makes Return trigger a button.
func SetDefaultButton(button objc.ID) {
	objc.Msg(button, "setKeyEquivalent:", objc.String("\r"))
}

// Grid lays out rows of views (label column right-aligned, controls left).
func Grid(rows [][]objc.ID) objc.ID {
	arr := make([]objc.ID, len(rows))
	for i, r := range rows {
		arr[i] = objc.Array(r...)
	}

	g := objc.Msg(objc.Cls("NSGridView"), "gridViewWithViews:", objc.Array(arr...))
	objc.Msg(g, "setRowSpacing:", gridRowSpacing)
	objc.Msg(g, "setColumnSpacing:", gridColumnSpacing)
	objc.Msg(objc.Msg(g, "columnAtIndex:", int64(0)), "setXPlacement:", gridCellPlacementTrailing)
	objc.Msg(g, "setRowAlignment:", gridRowAlignmentFirstBaseline)
	UseAutoLayout(g)

	return g
}

// GridEmptyCell is a placeholder for an empty grid cell.
func GridEmptyCell() objc.ID { return objc.Msg(objc.Cls("NSGridCell"), "emptyContentView") }

const (
	gridRowSpacing                = 10.0
	gridColumnSpacing             = 10.0
	gridCellPlacementTrailing     = int64(3) // NSGridCellPlacementTrailing
	gridRowAlignmentFirstBaseline = int64(2) // NSGridRowAlignmentFirstBaseline

	focusRingTypeDefault = uint64(0)
	focusRingTypeNone    = uint64(1)
	fieldBoxCornerRadius = 6.0
	fieldBoxBorderWidth  = 1.5
)

// TextFieldHandlers receives change, Return, and Escape callbacks from an NSTextField.
type TextFieldHandlers struct {
	OnChange func(text string)
	OnSubmit func()
	OnCancel func()
}

type textFieldEntry struct {
	field    objc.ID
	handlers TextFieldHandlers
}

var (
	textFieldEntries     objc.Registry[textFieldEntry]
	textFieldDelegateCls = objc.LazyClass("BQUITextFieldDelegate", "NSObject", []string{"NSTextFieldDelegate"}, func() []objc.Method {
		return []objc.Method{
			{Sel: "controlTextDidChange:", Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
				defer enterDelegate()()

				if e, ok := textFieldEntries.Get(self); ok && e.handlers.OnChange != nil {
					e.handlers.OnChange(StringValue(e.field))
				}
			}},
			{Sel: "control:textView:doCommandBySelector:", Fn: func(self objc.ID, _ objc.SEL, _, _ objc.ID, sel objc.SEL) bool {
				defer enterDelegate()()

				e, ok := textFieldEntries.Get(self)
				if !ok {
					return false
				}

				switch sel {
				case objc.Sel("insertNewline:"):
					if e.handlers.OnSubmit != nil {
						e.handlers.OnSubmit()

						return true
					}
				case objc.Sel("cancelOperation:"):
					if e.handlers.OnCancel != nil {
						e.handlers.OnCancel()

						return true
					}
				}

				return false
			}},
		}
	})
)

// SetTextFieldHandlers installs a delegate on field for text changes, Return,
// and Escape. field owns the delegate.
func SetTextFieldHandlers(field objc.ID, h TextFieldHandlers) {
	del := objc.Msg(objc.Msg(textFieldDelegateCls(), "alloc"), "init")
	textFieldEntries.Bind(del, textFieldEntry{field: field, handlers: h})
	objc.Msg(field, "setDelegate:", objc.Own(field, del))
}

// FieldFrame wraps an editable NSTextField inside an NSBox so an invalid
// border can be drawn cleanly around the field.
type FieldFrame struct {
	Box   objc.ID
	Field objc.ID
}

// NewFieldFrame creates a single-line editable text field wrapped in a
// custom NSBox for validation highlighting.
func NewFieldFrame(placeholder string, width float64) FieldFrame {
	f := TextField(placeholder, width)

	box := objc.New("NSBox")
	objc.Msg(box, "setBoxType:", boxTypeCustom)
	objc.Msg(box, "setTitlePosition:", bannerNoTitle)
	objc.Msg(box, "setCornerRadius:", fieldBoxCornerRadius)
	objc.Msg(box, "setBorderWidth:", 0.0)
	objc.Msg(box, "setFillColor:", SystemColor("clearColor"))
	objc.Msg(box, "setContentViewMargins:", Size{Width: 0, Height: 0})
	UseAutoLayout(box)

	AddFilling(objc.Msg(box, "contentView"), f, 1)

	return FieldFrame{Box: objc.Msg(box, "autorelease"), Field: f}
}

// SetFieldInvalid toggles the red validation border around f and suppresses the
// system focus ring while invalid so the red border stays visible during typing.
func SetFieldInvalid(f FieldFrame, invalid bool) {
	if invalid {
		objc.Msg(f.Field, "setFocusRingType:", focusRingTypeNone)
		objc.Msg(f.Box, "setBorderColor:", SystemColor("systemRedColor"))
		objc.Msg(f.Box, "setBorderWidth:", fieldBoxBorderWidth)
	} else {
		objc.Msg(f.Box, "setBorderWidth:", 0.0)
		objc.Msg(f.Field, "setFocusRingType:", focusRingTypeDefault)
	}

	objc.Msg(f.Field, "noteFocusRingMaskChanged")
	SetNeedsDisplay(f.Box)
	SetNeedsDisplay(f.Field)
}

// FocusTextField makes field its window's first responder and optionally selects all text.
func FocusTextField(field objc.ID, selectAll bool) {
	win := objc.Msg(field, "window")
	if win == objc.Nil {
		return
	}

	objc.Msg(win, "makeFirstResponder:", field)
	if selectAll {
		objc.Msg(field, "selectText:", objc.Nil)
	}
}
