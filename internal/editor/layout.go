package editor

import (
	"bytes"
	"strings"

	"github.com/paulourio/bqlang/bqconfig"
	"github.com/paulourio/bqlang/formatter"
)

// Alignment while typing: the page asks where a line should start after
// Enter, after the line's first word, or for the line's alignment stops
// (Backspace, Tab), and Go answers with bqlang's formatter.LineLayout over
// its copy of the text, so the columns follow bqfmt and the project's
// format options. The page sends its change reports first, so the mirror
// holds the text the question is about.

const (
	// maxLayoutHead bounds the bytes of the target line copied for
	// formatter.LineLayout, which reads only the line's first two words.
	maxLayoutHead = 4 << 10

	// MaxDirectiveSourceBytes bounds full-document `-- bqlang:` directive
	// resolution in LayoutWindow and Layout. Above this size, LayoutWindow
	// copies at most maxDirectiveHeaderBytes from the file header plus the
	// 1 MiB layout window instead of tokenizing multi-MiB scripts per key.
	MaxDirectiveSourceBytes = 2 << 20

	// maxDirectiveHeaderBytes bounds the leading prefix inspected for
	// file-header `-- bqlang:` directives when a document exceeds
	// MaxDirectiveSourceBytes.
	maxDirectiveHeaderBytes = 64 << 10

	// maxLayoutTabSize bounds the tab stop width accepted from the page.
	maxLayoutTabSize = 16
)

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
	Line    int        `json:"line"`    // 0-based, echoed back
	Offset  int        `json:"offset"`  // UTF-16 offset of the line's start
	Mode    LayoutMode `json:"mode"`    // "enter", "word" or "stops"
	TabSize int        `json:"tabSize"` // visual tab width (>1 expands preceding-line tabs)
}

// LayoutReply is Go's "lineLayout" answer. Move tells the page to set the
// line's indentation to Column; Stops are the columns Backspace and Tab
// move between, ascending. OK is false when bqlang has no opinion (inside
// a string or comment, an unmodeled statement, disabled by a format
// directive, or past its bound) or the mirror does not hold the text asked
// about; Why then says which.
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
// to the end of the target line's first maxLayoutHead bytes. It is a copy
// (or an immutable string slice), so it can be laid out off the main
// thread while the mirror changes.
type LayoutWindow struct {
	Text string
	// Line is the byte offset of the target line in Text.
	Line int
	// Cut is set when Text starts after the start of the document: the
	// statement start must then be found inside it (statementStart).
	Cut bool
	// TabSize expands tabs on preceding lines in Text to visual tab stops
	// before calling formatter.LineLayout (<= 1 leaves Text as-is).
	TabSize int

	// Source holds the document text (at most MaxDirectiveSourceBytes) when
	// the mirror contains a "bqlang:" directive marker, so file-wide and
	// statement-scoped `-- bqlang:` directives can be resolved off the main
	// thread. Empty when no directive marker is present or when the document
	// exceeds MaxDirectiveSourceBytes.
	Source string
	// SourceLine is the byte offset of the target line in Source.
	SourceLine int
	// Header holds up to maxDirectiveHeaderBytes from the top of the
	// document when len(doc) > MaxDirectiveSourceBytes and that prefix
	// contains a "bqlang:" marker.
	Header string
	// OverDirectiveBound reports that the document exceeded
	// MaxDirectiveSourceBytes, so directive resolution is bounded to Header
	// and Text instead of the full document.
	OverDirectiveBound bool
	// DirectivesChecked is set by TextMirror.LayoutWindow so Layout skips
	// rescanning Text when Source is empty and !OverDirectiveBound.
	DirectivesChecked bool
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
	overBound := len(m.buf) > MaxDirectiveSourceBytes
	hasDir := m.hasDirective()

	if !overBound && hasDir && m.snap == "" {
		m.snap = string(m.buf)
	}

	var text string
	if m.snap != "" {
		text = m.snap[from:end]
	} else {
		text = string(m.buf[from:end])
	}

	w := LayoutWindow{
		Text:               text,
		Line:               start - from,
		Cut:                from > 0,
		OverDirectiveBound: overBound,
		DirectivesChecked:  true,
	}

	switch {
	case !hasDir:
	case !overBound:
		w.Source = m.snap
		w.SourceLine = start
	default:
		w.Header = m.directiveHeader(from)
	}

	return w, ""
}

func (m *TextMirror) hasDirective() bool {
	if !m.dirKnown {
		if m.snap != "" {
			m.hasDir = bqconfig.ContainsDirectiveMarker(m.snap)
		} else {
			m.hasDir = containsDirectiveBytes(m.buf)
		}

		m.dirKnown = true
	}

	return m.hasDir
}

func (m *TextMirror) directiveHeader(limit int) string {
	n := min(len(m.buf), min(limit, maxDirectiveHeaderBytes))
	if n <= 0 {
		return ""
	}

	if nl := bytes.LastIndexByte(m.buf[:n], '\n'); nl >= 0 {
		n = nl + 1
	}

	if !containsDirectiveBytes(m.buf[:n]) {
		return ""
	}

	if m.snap != "" {
		return m.snap[:n]
	}

	return string(m.buf[:n])
}

// Layout answers a request about w's target line with formatter.LineLayout
// under opts (nil: bqfmt's defaults), overlaid with any in-file
// `-- bqlang:` format directives. It reads only w, so it runs on any
// goroutine.
func Layout(w LayoutWindow, mode LayoutMode, opts *formatter.PrintOptions) LayoutReply {
	stmt := 0
	if w.Cut {
		var ok bool
		if stmt, ok = statementStart(w.Text, w.Line); !ok {
			return LayoutReply{Why: "no statement start within the last 1 MiB"}
		}
	}

	effOpts, skipped := resolveLayoutOptions(w, stmt, opts)
	if skipped {
		return LayoutReply{Why: "format skipped"}
	}

	layText, layStmt, layLine := w.Text, stmt, w.Line
	if w.TabSize > 1 {
		var ok bool
		layText, layStmt, layLine, ok = expandLayoutTabs(w.Text, stmt, w.Line, min(w.TabSize, maxLayoutTabSize))
		if !ok {
			return LayoutReply{Why: "no statement start within the last 1 MiB"}
		}
	}

	l, ok := formatter.LineLayout(layText, layStmt, layLine, effOpts)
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
		empty, ok := formatter.LineLayout(layText[:layLine], layStmt, layLine, effOpts)
		r.Move = !ok || empty.Column != l.Column
	case LayoutStops:
	}

	return r
}

func resolveLayoutOptions(w LayoutWindow, stmt int, fallback *formatter.PrintOptions) (opts *formatter.PrintOptions, skipped bool) {
	if w.Source != "" {
		if len(w.Source) <= MaxDirectiveSourceBytes {
			return resolveOverlayAt(baseConfigFor(fallback), w.Source, w.SourceLine, fallback)
		}

		return resolveBoundedWindow(w, stmt, fallback)
	}

	if w.Header != "" || w.OverDirectiveBound {
		return resolveBoundedWindow(w, stmt, fallback)
	}

	if w.DirectivesChecked || !bqconfig.ContainsDirectiveMarker(w.Text) {
		return fallback, false
	}

	return resolveOverlayAt(baseConfigFor(fallback), w.Text, w.Line, fallback)
}

func resolveBoundedWindow(w LayoutWindow, stmt int, fallback *formatter.PrintOptions) (opts *formatter.PrintOptions, skipped bool) {
	hasHeader := w.Header != "" && bqconfig.ContainsDirectiveMarker(w.Header)
	winText := w.Text[stmt:]
	hasWin := bqconfig.ContainsDirectiveMarker(winText)

	if !hasHeader && !hasWin {
		return fallback, false
	}

	cfg := baseConfigFor(fallback)

	if hasHeader {
		const probeTail = "\nSELECT 1;\nSELECT 2;\n"
		probe := w.Header + probeTail
		hdrOv := cfg.ResolveDirectives(probe)
		if hdrOv != nil {
			if hdrOv.IsFormatSkippedAt(len(w.Header) + len("\nSELECT 1;\n")) {
				return nil, true
			}

			if hdrOv.File != nil {
				cfg = hdrOv.File
			}
		}
	}

	if !hasWin {
		if cfg != nil && cfg.PrintOptions != nil {
			return cfg.PrintOptions, false
		}

		return fallback, false
	}

	return resolveOverlayAt(cfg, winText, w.Line-stmt, fallback)
}

func resolveOverlayAt(cfg *bqconfig.LoadedConfig, src string, lineOff int, fallback *formatter.PrintOptions) (opts *formatter.PrintOptions, skipped bool) {
	ov := cfg.ResolveDirectives(src)
	if ov == nil {
		return fallback, false
	}

	if ov.IsFormatSkippedAt(lineOff) {
		return nil, true
	}

	if eff := ov.ForOffset(lineOff); eff != nil && eff.PrintOptions != nil {
		return eff.PrintOptions, false
	}

	return fallback, false
}

func baseConfigFor(opts *formatter.PrintOptions) *bqconfig.LoadedConfig {
	if opts == nil {
		return nil
	}

	return &bqconfig.LoadedConfig{PrintOptions: opts}
}

// expandLayoutTabs expands '\t' bytes on preceding lines in text[stmt:line]
// to visual tabSize stops so formatter.LineLayout computes visual columns
// matching Monaco's rendering while leaving TextMirror untouched.
func expandLayoutTabs(text string, stmt, line, tabSize int) (out string, outStmt, outLine int, ok bool) {
	prefix := text[stmt:line]
	expLen, hasTab := expandedPrefixLen(prefix, tabSize)
	if !hasTab {
		return text, stmt, line, true
	}

	if expLen > formatter.MaxLineLayoutBytes {
		trimmed, ok := trimExpandedPrefix(prefix, tabSize)
		if !ok {
			return "", 0, 0, false
		}

		prefix = trimmed
		expLen, _ = expandedPrefixLen(prefix, tabSize)
	}

	tail := text[line:]
	buf := make([]byte, 0, expLen+len(tail))
	col := 0

	for i := range len(prefix) {
		switch b := prefix[i]; b {
		case '\n', '\r':
			col = 0
			buf = append(buf, b)
		case '\t':
			pad := tabSize - (col % tabSize)
			col += pad
			for range pad {
				buf = append(buf, ' ')
			}
		default:
			if b&0xC0 != 0x80 {
				col++
			}
			buf = append(buf, b)
		}
	}

	buf = append(buf, tail...)

	return string(buf), 0, expLen, true
}

func expandedPrefixLen(prefix string, tabSize int) (expLen int, hasTab bool) {
	col := 0

	for i := range len(prefix) {
		switch b := prefix[i]; b {
		case '\n', '\r':
			col = 0
			expLen++
		case '\t':
			hasTab = true
			pad := tabSize - (col % tabSize)
			col += pad
			expLen += pad
		default:
			if b&0xC0 != 0x80 {
				col++
			}
			expLen++
		}
	}

	return expLen, hasTab
}

func trimExpandedPrefix(prefix string, tabSize int) (string, bool) {
	for p := len(prefix); p > 1; {
		prev := strings.LastIndexByte(prefix[:p-1], '\n') + 1
		if p < len(prefix) && !isLineSpace(prefix[p]) && endsStatement(prefix[prev:p]) {
			cand := prefix[p:]
			n, _ := expandedPrefixLen(cand, tabSize)
			if n <= formatter.MaxLineLayoutBytes {
				return cand, true
			}

			return "", false
		}

		p = prev
	}

	return "", false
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
