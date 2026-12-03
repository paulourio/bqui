//go:build darwin

package ui

import (
	"slices"
	"testing"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// shownTexts lists the text of the visible labels and buttons under root.
func shownTexts(root objc.ID) []string {
	if root == objc.Nil || objc.Send[bool](root, "isHidden") {
		return nil
	}

	var out []string

	switch {
	case objc.Send[bool](root, "isKindOfClass:", objc.Cls("NSTextField")):
		out = append(out, appkit.StringValue(root))
	case objc.Send[bool](root, "isKindOfClass:", objc.Cls("NSButton")):
		out = append(out, objc.GoString(objc.Msg(root, "title")))
	}

	for _, v := range objc.ArrayItems(objc.Msg(root, "subviews")) {
		out = append(out, shownTexts(v)...)
	}

	return out
}

// The cost segment shows only while there is an estimate: no lone "—".
func TestStatusBarCostHiddenWhenEmpty(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		cost := s.Bar.CostView()
		if appkit.IsVisible(cost) {
			t.Errorf("the cost segment shows %q before any estimate", appkit.StringValue(cost))
		}

		s.Bar.SetCost(app.CostDisplay{Text: "Est. 1 GiB"})

		if !appkit.IsVisible(cost) || appkit.StringValue(cost) != "Est. 1 GiB" {
			t.Errorf("with an estimate: shown %v, text %q", appkit.IsVisible(cost), appkit.StringValue(cost))
		}

		s.Bar.SetCost(app.CostDisplay{})

		if appkit.IsVisible(cost) {
			t.Error("the cost segment stayed after the estimate went")
		}

		if texts := shownTexts(s.Bar.TrailingView()); slices.Contains(texts, "—") {
			t.Errorf("trailing segments %q still show a placeholder", texts)
		}
	})
}
