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

// The health button names its issue next to the icon; all fine is the
// bare dot. The message icon explains itself on hover.
func TestHealthButtonLabel(t *testing.T) {
	s := newReleaseShell(t)

	onMain(t, func() {
		btn := s.healthBar.button
		title := func() string { return objc.GoString(objc.Msg(btn, "title")) }
		pos := func() int64 { return objc.Send[int64](btn, "imagePosition") }

		bad := app.HealthSnapshot{Services: []app.ServiceHealth{
			{Name: "BigQuery", State: app.HealthOK},
			{Name: "Autocomplete", State: app.HealthDegraded, Detail: "Kiro login expired"},
		}}
		s.healthBar.refresh(bad)

		tip := objc.GoString(objc.Msg(btn, "toolTip"))
		if title() != bad.ShortLabel() || title() != "Autocomplete" || pos() != statusButtonImageLeading || tip == "" {
			t.Errorf("degraded: title %q, image position %d, tooltip %q", title(), pos(), tip)
		}

		if ax := objc.GoString(objc.Msg(btn, "accessibilityLabel")); ax != "Service health: Autocomplete, degraded" {
			t.Errorf("degraded: VoiceOver hears %q, want the service named", ax)
		}

		// Compose has its own segment: the indicator does not name it.
		s.healthBar.refresh(app.HealthSnapshot{Services: []app.ServiceHealth{
			{Name: "BigQuery", State: app.HealthOK}, app.ComposeHealth(false, "", "", 0),
		}})

		if title() != "" || pos() != statusButtonImageOnly {
			t.Errorf("Compose alone: title %q, image position %d", title(), pos())
		}

		s.healthBar.refresh(app.HealthSnapshot{Services: []app.ServiceHealth{{Name: "BigQuery", State: app.HealthOK}}})

		if title() != "" || pos() != statusButtonImageOnly {
			t.Errorf("all OK: title %q, image position %d", title(), pos())
		}

		s.Bar.Post(app.NewStatus(app.StatusWarning, "Compose model: not found"))

		icon := s.Bar.IconView()
		if got := objc.GoString(objc.Msg(icon, "toolTip")); got != "Warning: Compose model: not found" {
			t.Errorf("message icon tooltip %q", got)
		}
	})
}
