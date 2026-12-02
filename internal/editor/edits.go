package editor

import "github.com/paulourio/bqlang/lsp"

// TextEdit replaces Range (LSP positions: 0-based lines, UTF-16
// characters) with Text.
type TextEdit struct {
	Range lsp.Range `json:"range"`
	Text  string    `json:"text"`
}

// Candidate is one set of edits and the text it was planned on: Text
// at Range (the run's SQL where the run read it, or the result of an
// earlier edit of it).
type Candidate struct {
	Range lsp.Range  `json:"range"`
	Text  string     `json:"text"`
	Edits []TextEdit `json:"edits"`
}

// ApplyEdits asks the page to apply to document Doc, as one undo step,
// the edits of the first candidate whose text the document holds at its
// range; the page answers with EditsApplied under the same ID. Checking
// the text, not a version, lets an edit follow an undo back to text it
// knows, and refuses text the user changed.
type ApplyEdits struct {
	ID         int         `json:"id"`
	Doc        string      `json:"doc"`
	Candidates []Candidate `json:"candidates"`
}

// EditsApplied is the page's answer to ApplyEdits: OK with the index of
// the candidate applied, or a Reason none was.
type EditsApplied struct {
	ID        int    `json:"id"`
	OK        bool   `json:"ok"`
	Reason    string `json:"reason,omitempty"`
	Candidate int    `json:"candidate"`
}

// Reasons the page gives for not applying edits.
const (
	ReasonOtherDoc = "another query is open"
	ReasonStale    = "it was edited after the run"
	ReasonReadOnly = "the editor is read-only"
)
