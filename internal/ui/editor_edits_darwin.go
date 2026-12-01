//go:build darwin

package ui

import (
	"encoding/json"
	"time"

	"github.com/paulourio/bqui/internal/editor"
)

// editsTimeout bounds the wait for the page's answer to ApplyEdits.
const editsTimeout = 5 * time.Second

// errNoAnswer is the reason given when the page does not answer.
const errNoAnswer = "the editor did not answer"

// ApplyEdits applies edits to document doc as one undo step, only while
// its text is still at version (Monaco's version id, as RunRequest
// carries it). done runs once on the main thread with the page's answer,
// or with OK false after editsTimeout. Main thread.
func (p *EditorPane) ApplyEdits(doc string, version int, edits []editor.TextEdit, done func(editor.EditsApplied)) {
	p.editsSeq++
	id := p.editsSeq

	if p.editsPending == nil {
		p.editsPending = map[int]func(editor.EditsApplied){}
	}

	p.editsPending[id] = done

	// Every entry leaves the map within editsTimeout: answered or not.
	time.AfterFunc(editsTimeout, func() {
		p.opts.Post(func() { p.editsAnswered(editor.EditsApplied{ID: id, Reason: errNoAnswer}) })
	})

	if err := p.Bridge.SendApp("applyEdits", editor.ApplyEdits{ID: id, Doc: doc, Version: version, Edits: edits}); err != nil {
		p.editsAnswered(editor.EditsApplied{ID: id, Reason: err.Error()})
	}
}

// editsAnswered passes the page's answer (or the timeout's) to the
// ApplyEdits call it belongs to, once.
func (p *EditorPane) editsAnswered(a editor.EditsApplied) {
	done, ok := p.editsPending[a.ID]
	if !ok {
		return
	}

	delete(p.editsPending, a.ID)
	done(a)
}

// onEditsApplied reads the page's answer to ApplyEdits.
func (p *EditorPane) onEditsApplied(params json.RawMessage) {
	var a editor.EditsApplied
	if json.Unmarshal(params, &a) == nil {
		p.editsAnswered(a)
	}
}
