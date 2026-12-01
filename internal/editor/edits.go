package editor

import "github.com/paulourio/bqlang/lsp"

// TextEdit replaces Range (LSP positions: 0-based lines, UTF-16
// characters) with Text.
type TextEdit struct {
	Range lsp.Range `json:"range"`
	Text  string    `json:"text"`
}

// ApplyEdits asks the page to apply Edits to document Doc as one undo
// step, only while its text is still at Version (Monaco's version id);
// the page answers with EditsApplied under the same ID.
type ApplyEdits struct {
	ID      int        `json:"id"`
	Doc     string     `json:"doc"`
	Version int        `json:"version"`
	Edits   []TextEdit `json:"edits"`
}

// EditsApplied is the page's answer to ApplyEdits: OK with the text's new
// Version, or a Reason the edits were not applied.
type EditsApplied struct {
	ID      int    `json:"id"`
	OK      bool   `json:"ok"`
	Reason  string `json:"reason,omitempty"`
	Version int    `json:"version"`
}

// Reasons the page gives for not applying edits.
const (
	ReasonOtherDoc = "another query is open"
	ReasonStale    = "it was edited after the run"
	ReasonReadOnly = "the editor is read-only"
)
