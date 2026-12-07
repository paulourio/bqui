package editor

import (
	"bytes"
	"strings"

	"github.com/paulourio/bqlang/formatter"
)

// Alignment while typing: the page asks where a line should start after
// Enter, after the line's first word, or for the line's alignment stops
// (Backspace, Tab), and Go answers with bqlang's formatter.LineLayout over
// its copy of the text, so the columns follow bqfmt and the project's
// format options. The page sends its change reports first, so the mirror
// holds the text the question is about.

// maxLayoutHead bounds the bytes of the target line copied for
// formatter.LineLayout, which reads only the line's first two words.
const maxLayoutHead = 4 << 10

// LayoutMode says what the page asks about a line.
type LayoutMode string

const (
	// LayoutEnter places a line that Enter just made (or split off).
	LayoutEnter LayoutMode = "enter"
	// LayoutWord places a line whose first word was just typed, only when
	// that word decides its column (FROM, AND, END, ")"): a word that goes
	// where any word would stays where the user put it.
	LayoutWord LayoutMode = "word"
	// LayoutStops only lists the line's alignment stops.
	LayoutStops LayoutMode = "stops"
)

// LayoutRequest is the page's "lineLayout" message.
type LayoutRequest struct {
	ID      int        `json:"id"`
	Doc     string     `json:"doc"`
	Epoch   int64      `json:"epoch"`
	Version int64      `json:"version"`
	Line    int        `json:"line"`   // 0-based, echoed back
	Offset  int        `json:"offset"` // UTF-16 offset of the line's start
	Mode    LayoutMode `json:"mode"`
}

// LayoutReply is Go's "lineLayout" answer. Move tells the page to set the
// line's indentation to Column; Stops are the columns Backspace and Tab
// move between, ascending. OK is false when bqlang has no opinion (inside
// a string or comment, an unmodeled statement, past its bound) or the
// mirror does not hold the text asked about; Why then says which.
type LayoutReply struct {
	ID      int    `json:"id"`
	Doc     string `json:"doc"`
	Version int64  `json:"version"`
	Line    int    `json:"line"`
	OK      bool   `json:"ok"`
	Move    bool   `json:"move"`
	Column  int    `json:"column"`
	Stops   []int  `json:"stops"`
	Why     string `json:"why,omitempty"`
}

// LayoutWindow is the text formatter.LineLayout reads for one line: from a
// line start at most formatter.MaxLineLayoutBytes before the target line
// to the end of the target line's first maxLayoutHead bytes. It is a copy,
// so it can be laid out off the main thread while the mirror changes.
type LayoutWindow struct {
	Text string
	// Line is the byte offset of the target line in Text.
	Line int
	// Cut is set when Text starts after the start of the document: the
	// statement start must then be found inside it (statementStart).
	Cut bool
}

// LayoutWindow copies the text around the line that starts at UTF-16
// offset off16, when the mirror holds doc at exactly that epoch and
// version (the page sent its reports before asking).
func (m *TextMirror) LayoutWindow(doc string, epoch, version int64, off16 int) (LayoutWindow, string) {
	switch {
	case !m.ok:
		return LayoutWindow{}, "the mirror waits for the whole text"
	case doc != m.doc || epoch != m.epoch || version != m.version:
		return LayoutWindow{}, "the mirror holds another version"
	case off16 < 0 || off16 > m.len16:
		return LayoutWindow{}, "offset outside the text"
	}

	// byteAt counts its scan against the delta budget; this is no delta.
	m.work, m.budget = 0, m.len16

	start, err := m.byteAt(off16)
	if err != nil {
		return LayoutWindow{}, err.Error()
	}

	if start > 0 && m.buf[start-1] != '\n' && m.buf[start-1] != '\r' {
		return LayoutWindow{}, "offset is not a line start"
	}

	end := min(len(m.buf), start+maxLayoutHead)
	if i := bytes.IndexByte(m.buf[start:end], '\n'); i >= 0 {
		end = start + i
	}

	from := max(0, start-formatter.MaxLineLayoutBytes)

	return LayoutWindow{Text: string(m.buf[from:end]), Line: start - from, Cut: from > 0}, ""
}

// Layout answers a request about w's target line with formatter.LineLayout
// under opts (nil: bqfmt's defaults). It reads only w, so it runs on any
// goroutine.
func Layout(w LayoutWindow, mode LayoutMode, opts *formatter.PrintOptions) LayoutReply {
	stmt := 0
	if w.Cut {
		var ok bool
		if stmt, ok = statementStart(w.Text, w.Line); !ok {
			return LayoutReply{Why: "no statement start within the last 1 MiB"}
		}
	}

	l, ok := formatter.LineLayout(w.Text, stmt, w.Line, opts)
	if !ok {
		return LayoutReply{Why: "no opinion"}
	}

	r := LayoutReply{OK: true, Column: l.Column, Stops: l.Stops}

	switch mode {
	case LayoutEnter:
		r.Move = true
	case LayoutWord:
		// The column an empty line would get: when the word lands there
		// too, it does not decide the column.
		empty, ok := formatter.LineLayout(w.Text[:w.Line], stmt, w.Line, opts)
		r.Move = !ok || empty.Column != l.Column
	case LayoutStops:
	}

	return r
}

// statementStart picks where LineLayout starts reading in a window cut
// from a longer text: the start of the last line before line that begins
// in column 0 right after a line ending with ";". bqfmt starts top-level
// statements there; statements inside a block are indented, so the block's
// frame stays in view. It reports false when the window holds no such
// line; a ";" in a comment or string can mislead it, which LineLayout then
// answers like any other text.
func statementStart(text string, line int) (int, bool) {
	// The window starts mid-line: only lines after its first newline count.
	first := strings.IndexByte(text[:line], '\n')
	if first < 0 {
		return 0, false
	}

	for p := line; p > first+1; {
		prev := strings.LastIndexByte(text[:p-1], '\n') + 1 // start of the line before p
		if p < line && !isLineSpace(text[p]) && endsStatement(text[prev:p]) {
			return p, true
		}

		p = prev
	}

	return 0, false
}

func isLineSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// endsStatement reports whether a line, with its line end, ends with ";".
func endsStatement(line string) bool {
	for i := len(line) - 1; i >= 0; i-- {
		switch line[i] {
		case ' ', '\t', '\n', '\r':
			continue
		case ';':
			return true
		default:
			return false
		}
	}

	return false
}
