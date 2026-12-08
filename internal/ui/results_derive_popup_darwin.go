//go:build darwin

package ui

import (
	"math"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
	"github.com/paulourio/bqui/internal/sqlorder"
)

const (
	derivePopWidth     = 292.0
	derivePopInset     = 14.0
	derivePopTitleSize = 12.0
	derivePopErrorSize = 11.0
	derivePopGap       = 10.0
	derivePopFieldGap  = 4.0
)

// derivePopover collects optional window size and required ORDER BY from
// the user, anchored to the clicked column header. Main thread only.
type derivePopover struct {
	p *ResultsPane

	pop       *appkit.Popover
	root      objc.ID
	rootW     objc.ID
	title     objc.ID
	winLabel  objc.ID
	winField  appkit.FieldFrame
	winErr    objc.ID
	ordLabel  objc.ID
	ordField  appkit.FieldFrame
	ordErr    objc.ID
	cancelBtn objc.ID
	addBtn    objc.ID

	showWindow  bool
	colNames    []string
	validateGen int
	onConfirm   func(winSize int, orderBy []sqlorder.OrderItem)
}

func (dp *derivePopover) ensure() {
	if dp.pop != nil {
		return
	}

	dp.title = appkit.BoldLabel("", derivePopTitleSize)
	dp.winLabel = appkit.Label("Window size", 0)
	dp.winField = appkit.NewFieldFrame("(unbounded)", 0)
	dp.winErr = newPopErrorLabel()

	dp.ordLabel = appkit.Label("Order by", 0)
	dp.ordField = appkit.NewFieldFrame("(order by required)", 0)
	dp.ordErr = newPopErrorLabel()

	appkit.SetTextFieldHandlers(dp.winField.Field, appkit.TextFieldHandlers{
		OnChange: dp.onWinChange,
		OnSubmit: dp.submit,
		OnCancel: dp.close,
	})
	appkit.SetTextFieldHandlers(dp.ordField.Field, appkit.TextFieldHandlers{
		OnChange: dp.onOrdChange,
		OnSubmit: dp.submit,
		OnCancel: dp.close,
	})

	dp.cancelBtn = appkit.Button("Cancel", dp.close)
	dp.addBtn = appkit.Button("Add", dp.submit)
	appkit.SetDefaultButton(dp.addBtn)

	buttons := appkit.HStack(8, appkit.NewView(), dp.cancelBtn, dp.addBtn)
	body := appkit.LeadingStack(derivePopGap,
		dp.title,
		appkit.LeadingStack(derivePopFieldGap, dp.winLabel, dp.winField.Box, dp.winErr),
		appkit.LeadingStack(derivePopFieldGap, dp.ordLabel, dp.ordField.Box, dp.ordErr),
		buttons,
	)

	dp.root = appkit.NewView()
	appkit.AddFilling(dp.root, body, derivePopInset)
	dp.rootW = appkit.EqualConst(appkit.Anchor(dp.root, "widthAnchor"), appkit.UISize(derivePopWidth))
	appkit.Activate(dp.rootW)

	// Stretch input boxes, error labels, and the button row across body width.
	for _, v := range []objc.ID{dp.winField.Box, dp.ordField.Box, dp.winErr, dp.ordErr, buttons} {
		appkit.UseAutoLayout(v)
		appkit.Activate(appkit.Equal(appkit.Anchor(v, "widthAnchor"), appkit.Anchor(body, "widthAnchor"), 0))
	}

	dp.pop = appkit.NewPopover(dp.root, appkit.UISize(derivePopWidth), dp.fittedHeight(), func() {
		dp.validateGen++
	})
	if dp.p != nil && dp.p.noPopoverAnim {
		dp.pop.SetAnimates(false)
	}
}

func newPopErrorLabel() objc.ID {
	l := appkit.WrappingLabel("", derivePopErrorSize)
	objc.Msg(l, "setTextColor:", appkit.SystemColor("systemRedColor"))
	appkit.SetHidden(l, true)

	return l
}

func (dp *derivePopover) open(colIdx int, title, inferredOrder string, showWindow bool, colNames []string, onConfirm func(winSize int, orderBy []sqlorder.OrderItem)) {
	dp.ensure()
	dp.validateGen++
	dp.showWindow = showWindow
	dp.colNames = colNames
	dp.onConfirm = onConfirm

	appkit.SetString(dp.title, title)

	appkit.SetHidden(dp.winLabel, !showWindow)
	appkit.SetHidden(dp.winField.Box, !showWindow)
	appkit.SetString(dp.winField.Field, "")
	dp.setWinError("")

	appkit.SetString(dp.ordField.Field, inferredOrder)
	dp.setOrdError("")
	appkit.SetEnabled(dp.addBtn, true)

	if showWindow {
		objc.Msg(dp.winField.Field, "setNextKeyView:", dp.ordField.Field)
		objc.Msg(dp.ordField.Field, "setNextKeyView:", dp.addBtn)
		objc.Msg(dp.addBtn, "setNextKeyView:", dp.cancelBtn)
		objc.Msg(dp.cancelBtn, "setNextKeyView:", dp.winField.Field)
	} else {
		objc.Msg(dp.ordField.Field, "setNextKeyView:", dp.addBtn)
		objc.Msg(dp.addBtn, "setNextKeyView:", dp.cancelBtn)
		objc.Msg(dp.cancelBtn, "setNextKeyView:", dp.ordField.Field)
	}

	dp.fitPopover()

	if rect, header, ok := dp.p.Table.HeaderRect(colPrefix + strconv.Itoa(colIdx)); ok {
		dp.pop.ShowAt(rect, header, appkit.EdgeMinY)
	} else {
		dp.pop.Show(dp.p.Table.View, appkit.EdgeMinY)
	}

	if showWindow {
		appkit.FocusTextField(dp.winField.Field, true)
	} else {
		appkit.FocusTextField(dp.ordField.Field, true)
	}
}

func (dp *derivePopover) onWinChange(text string) {
	if !dp.showWindow {
		return
	}

	if _, err := sqlorder.ValidateWindowSize(text); err != nil {
		dp.setWinError(err.Error())
	} else {
		dp.setWinError("")
	}

	dp.fitSize()
}

func (dp *derivePopover) onOrdChange(_ string) {
	dp.setOrdError("")
	dp.fitSize()
}

func sentenceCase(msg string) string {
	if msg == "" || msg[0] < 'a' || msg[0] > 'z' {
		return msg
	}

	return string(msg[0]-('a'-'A')) + msg[1:]
}

func (dp *derivePopover) setWinError(msg string) {
	msg = sentenceCase(msg)
	appkit.SetFieldInvalid(dp.winField, msg != "")
	appkit.SetString(dp.winErr, msg)
	appkit.SetHidden(dp.winErr, msg == "")
}

func (dp *derivePopover) setOrdError(msg string) {
	msg = sentenceCase(msg)
	appkit.SetFieldInvalid(dp.ordField, msg != "")
	appkit.SetString(dp.ordErr, msg)
	appkit.SetHidden(dp.ordErr, msg == "")
}

func (dp *derivePopover) submit() {
	dp.validateGen++

	var winSize int

	if dp.showWindow {
		n, err := sqlorder.ValidateWindowSize(appkit.StringValue(dp.winField.Field))
		if err != nil {
			dp.setWinError(err.Error())
			dp.fitSize()
			appkit.FocusTextField(dp.winField.Field, false)

			return
		}

		winSize = n
	}

	ordText := appkit.StringValue(dp.ordField.Field)
	if strings.TrimSpace(ordText) == "" {
		dp.setOrdError("Order by is required")
		dp.fitSize()
		appkit.FocusTextField(dp.ordField.Field, false)

		return
	}

	appkit.SetEnabled(dp.addBtn, false)

	gen := dp.validateGen
	cols := append([]string(nil), dp.colNames...)
	confirm := dp.onConfirm

	go func() {
		items, err := sqlorder.ParseOrderBy(ordText, cols)

		dp.p.post(func() {
			if dp.pop == nil || !dp.pop.Shown() || dp.validateGen != gen {
				return
			}

			appkit.SetEnabled(dp.addBtn, true)

			if err != nil {
				dp.setOrdError(err.Error())
				dp.fitSize()
				appkit.FocusTextField(dp.ordField.Field, false)

				return
			}

			dp.close()

			if confirm != nil {
				confirm(winSize, items)
			}
		})
	}()
}

func (dp *derivePopover) close() {
	dp.validateGen++
	if dp.pop != nil {
		dp.pop.Close()
	}
}

func (dp *derivePopover) release() {
	if dp.pop != nil {
		dp.pop.Release()
		dp.pop = nil
	}
}

func (dp *derivePopover) fitPopover() {
	if dp.pop == nil {
		return
	}

	if got := objc.Send[float64](objc.Msg(dp.title, "font"), "pointSize"); got > 0 {
		if ratio := appkit.UISize(derivePopTitleSize) / got; math.Abs(ratio-1) > 1e-9 {
			appkit.RescaleView(dp.root, ratio)
		}
	}

	objc.Msg(dp.rootW, "setConstant:", appkit.UISize(derivePopWidth))
	dp.fitSize()
}

func (dp *derivePopover) fitSize() {
	if dp.pop == nil {
		return
	}

	objc.Msg(dp.root, "layoutSubtreeIfNeeded")
	dp.pop.SetSize(appkit.UISize(derivePopWidth), dp.fittedHeight())
}

func (dp *derivePopover) fittedHeight() float64 {
	return objc.Send[appkit.Size](dp.root, "fittingSize").Height
}

func (dp *derivePopover) rescaleUI() {
	if dp != nil && dp.pop != nil && dp.pop.Shown() {
		dp.fitPopover()
	}
}

// Test and smoke helpers on ResultsPane.

// DerivePopoverOpen reports whether the Add Column popover is currently shown.
func (p *ResultsPane) DerivePopoverOpen() bool {
	dp := p.derive.pop

	return dp != nil && dp.pop != nil && dp.pop.Shown()
}

// DeriveWindowError returns the visible Window size error message, if any.
func (p *ResultsPane) DeriveWindowError() string {
	dp := p.derive.pop
	if dp == nil || dp.winErr == objc.Nil || objc.Send[bool](dp.winErr, "isHidden") {
		return ""
	}

	return appkit.StringValue(dp.winErr)
}

// DeriveOrderError returns the visible Order by error message, if any.
func (p *ResultsPane) DeriveOrderError() string {
	dp := p.derive.pop
	if dp == nil || dp.ordErr == objc.Nil || objc.Send[bool](dp.ordErr, "isHidden") {
		return ""
	}

	return appkit.StringValue(dp.ordErr)
}

// DeriveWindowBorderWidth returns the Window size field box border width (tests).
func (p *ResultsPane) DeriveWindowBorderWidth() float64 {
	dp := p.derive.pop
	if dp == nil || dp.winField.Box == objc.Nil {
		return 0
	}

	return objc.Send[float64](dp.winField.Box, "borderWidth")
}

// DeriveOrderBorderWidth returns the Order by field box border width (tests).
func (p *ResultsPane) DeriveOrderBorderWidth() float64 {
	dp := p.derive.pop
	if dp == nil || dp.ordField.Box == objc.Nil {
		return 0
	}

	return objc.Send[float64](dp.ordField.Box, "borderWidth")
}

// DerivePopoverFocus reports whether the Window size or Order by field editor is focused.
func (p *ResultsPane) DerivePopoverFocus() (winFocused, ordFocused bool) {
	dp := p.derive.pop
	if dp == nil || dp.pop == nil || !dp.pop.Shown() {
		return false, false
	}

	return fieldHasFocus(dp.winField.Field), fieldHasFocus(dp.ordField.Field)
}

func fieldHasFocus(field objc.ID) bool {
	if field == objc.Nil {
		return false
	}

	win := objc.Msg(field, "window")
	ed := objc.Msg(field, "currentEditor")

	return win != objc.Nil && ed != objc.Nil && objc.Msg(win, "firstResponder") == ed
}

// SetDeriveInputs sets the Window size and Order by text fields as if typed.
func (p *ResultsPane) SetDeriveInputs(win, order string) {
	dp := p.derive.pop
	if dp == nil {
		return
	}

	if dp.showWindow {
		appkit.SetString(dp.winField.Field, win)
		dp.onWinChange(win)
	}

	appkit.SetString(dp.ordField.Field, order)
	dp.onOrdChange(order)
}

// SubmitDerivePopover triggers the popover's Add button action.
func (p *ResultsPane) SubmitDerivePopover() {
	if dp := p.derive.pop; dp != nil {
		dp.submit()
	}
}

// CloseDerivePopover closes the popover if open.
func (p *ResultsPane) CloseDerivePopover() {
	if dp := p.derive.pop; dp != nil {
		dp.close()
	}
}
