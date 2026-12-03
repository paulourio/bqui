//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/objc"
)

// NoteView returns the jobs list's empty-state note (smoke checks).
func (p *HistoryPane) NoteView() objc.ID { return p.note }

// NoteText returns the jobs list's empty-state note and whether it shows
// over the jobs table (smoke checks).
func (p *HistoryPane) NoteText() (string, bool) {
	shown := !objc.Send[bool](p.note, "isHidden") && !objc.Send[bool](p.jobs, "isHidden")

	return appkit.StringValue(p.note), shown
}
