//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// sampleNote is a one-line note with an info symbol that says a copy or
// export holds only the rows loaded so far: under the results status
// line, and at the top of the JSON tab. It is hidden while empty; the
// newest note replaces the last.
type sampleNote struct {
	View  objc.ID
	label objc.ID
}

// newSampleNote makes a hidden note, inset from its container's edges.
func newSampleNote(inset float64) *sampleNote {
	icon := objc.Msg(objc.Cls("NSImageView"), "imageViewWithImage:", appkit.SymbolImage("info.circle", "Sample"))
	objc.Msg(icon, "setContentTintColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))

	label := appkit.WrappingLabel("", statusFontSize)
	objc.Msg(label, "setTextColor:", objc.Msg(objc.Cls("NSColor"), "secondaryLabelColor"))

	n := &sampleNote{View: appkit.VStack(0, inset, appkit.HStack(4, icon, label)), label: label}
	appkit.SetHidden(n.View, true)

	return n
}

// Set shows text, or hides the note when text is "".
func (n *sampleNote) Set(text string) {
	appkit.SetString(n.label, text)
	appkit.SetHidden(n.View, text == "")
}

// Text is the note shown ("" when hidden).
func (n *sampleNote) Text() string {
	if objc.Send[bool](n.View, "isHidden") {
		return ""
	}

	return appkit.StringValue(n.label)
}

// follow updates the note after a Copy All or an export of loaded rows:
// it shows what of the result they hold while they are a sample, and
// clears once a later one covers every row. what names the copy or file
// and its verb ("Copy All copied", "results.csv holds"). Other copies
// (cov nil) leave the note alone.
func (n *sampleNote) follow(what string, cov *app.Coverage) {
	if cov != nil {
		n.Set(app.SampleNote(what, *cov))
	}
}
