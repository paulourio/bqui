//go:build darwin

package ui

import (
	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/appkit"
	"github.com/paulourio/bqui/internal/results"
)

// copySeq numbers row copies (main thread only). There is one pasteboard,
// so only the newest copy lands: a slow build that finishes after a newer
// one is dropped.
var copySeq uint64

// buildRowCopy builds a row copy off the main thread (tests wrap it).
var buildRowCopy = app.CopyRow

// copyRowLater copies row in form, laid out at cols columns when indented:
// it builds the text off the main thread (app.CopyRow), then, through
// post, puts it on the pasteboard, or passes the reason it was refused to
// notify (nil: dropped). Main thread only.
func copyRowLater(post func(func()), notify func(string), form app.RowCopy, fields []results.Field, row []any, cols int) {
	copySeq++
	seq := copySeq

	go func() {
		text, msg := buildRowCopy(form, fields, row, cols)

		post(func() {
			if seq != copySeq {
				return
			}

			if text != "" {
				appkit.CopyToPasteboard(text)
			}

			if msg != "" && notify != nil {
				notify(msg)
			}
		})
	}()
}

// notify shows an app message in the status bar (no-op without a window,
// as for panes built on their own in tests).
func (s *Shell) notify(msg string) {
	if s != nil {
		s.status(msg)
	}
}
