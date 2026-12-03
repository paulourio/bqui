//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// DetailsEmptyText returns the Details tab's "No details to show." note
// and whether it shows in place of the details list (smoke checks).
func (p *InspectorPane) DetailsEmptyText() (string, bool) {
	shown := !objc.Send[bool](p.detailsEmpty, "isHidden") && objc.Send[bool](p.details.Scroll, "isHidden")

	return appkit.StringValue(p.detailsEmpty), shown
}
