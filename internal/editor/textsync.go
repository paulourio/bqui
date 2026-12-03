package editor

import (
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// MaxReportEdits bounds the edits one delta change report may carry. The
// page falls back to a full report well before this (512 pending edits);
// a report past it is refused and resynced.
const MaxReportEdits = 4096

// TextMirror keeps Go's copy of the shown document's text in step with
// the page's change reports (the app message "changed"). The page sends
// the whole text after Go set it (a document switch, a rename) and
// otherwise only the edits since its last report, tagged with a sync
// epoch and the model version they start from. Anything that does not
// line up asks for a resync, one full report, never a silent mismatch.
//
// A TextMirror is not safe for concurrent use; the editor pane uses it on
// the main thread only.
type TextMirror struct {
	doc     string
	epoch   int64
	version int64
	buf     []byte
	len16   int  // length of buf in UTF-16 code units, as the page counts
	ascii   bool // buf is all ASCII: UTF-16 offsets are byte offsets
	ok      bool // buf holds doc at version; deltas may apply

	// at16 and atByte cache the last offset mapped, in UTF-16 units and
	// bytes, so the edits of one event, which come in descending order,
	// scan only the text between them.
	at16, atByte int
}

// ChangeReport is a change report as the mirror resolved it.
type ChangeReport struct {
	Doc             string
	Line, Character int
	// Text is the document's whole text after the report, or nil for a
	// cursor-only report and for a report that needs a resync.
	Text *string
	// Full is set when the report carried the whole text.
	Full bool
	// Resync is set when the edits did not apply: Go must ask the page
	// for the whole text (app message "resendText").
	Resync bool
}

// changeParams is the page's "changed" message.
type changeParams struct {
	Doc       string      `json:"doc"`
	Line      int         `json:"line"`
	Character int         `json:"character"`
	Sync      *syncParams `json:"sync"`
}

// syncParams is a report's text: the whole Text, or the Edits from model
// version Base that leave Len UTF-16 units.
type syncParams struct {
	Epoch   int64      `json:"epoch"`
	Version int64      `json:"version"`
	Text    *string    `json:"text"`
	Base    *int64     `json:"base"`
	Len     *int       `json:"len"`
	Edits   []textEdit `json:"edits"`
}

// textEdit is one Monaco content change, [rangeOffset, rangeLength,
// text], with offsets in UTF-16 code units of the text before it.
type textEdit struct {
	offset, length int
	text           string
}

func (e *textEdit) UnmarshalJSON(b []byte) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}

	if len(parts) != 3 {
		return fmt.Errorf("edit has %d fields, want 3", len(parts))
	}

	if err := json.Unmarshal(parts[0], &e.offset); err != nil {
		return err
	}

	if err := json.Unmarshal(parts[1], &e.length); err != nil {
		return err
	}

	return json.Unmarshal(parts[2], &e.text)
}

// Reasons a delta report resyncs. Receive wraps them with the details.
var (
	errNoSyncBody = errors.New("sync has neither text nor base and len")
	errNotSynced  = errors.New("no full text since the last mismatch")
	errStale      = errors.New("edits start from another text")
	errTooMany    = errors.New("too many edits")
	errBadRange   = errors.New("edit range outside the text")
	errSurrogate  = errors.New("edit splits a surrogate pair")
	errLength     = errors.New("text length differs from the page's")
)

// Receive applies one "changed" message. A report that cannot apply
// returns Resync set, the cursor filled in, and an error naming why; every
// later delta resyncs too until a full report arrives. A message that is
// not JSON returns only an error.
func (m *TextMirror) Receive(params json.RawMessage) (ChangeReport, error) {
	var p changeParams
	if err := json.Unmarshal(params, &p); err != nil {
		return ChangeReport{}, fmt.Errorf("editor: change report: %w", err)
	}

	r := ChangeReport{Doc: p.Doc, Line: p.Line, Character: p.Character}

	s := p.Sync
	if s == nil {
		return r, nil
	}

	if s.Text != nil {
		m.full(p.Doc, s.Epoch, s.Version, *s.Text)
		r.Text, r.Full = s.Text, true

		return r, nil
	}

	if err := m.delta(p.Doc, s); err != nil {
		m.ok = false
		r.Resync = true

		return r, fmt.Errorf("editor: change report for %q: %w", p.Doc, err)
	}

	text := string(m.buf)
	r.Text = &text

	return r, nil
}

// Forget drops the mirror's text, so the next delta resyncs (smoke checks
// drive the resync path with it).
func (m *TextMirror) Forget() { m.ok = false }

func (m *TextMirror) full(doc string, epoch, version int64, text string) {
	m.doc, m.epoch, m.version = doc, epoch, version
	m.buf = append(m.buf[:0], text...)
	m.len16, m.ascii = utf16Len(text)
	m.at16, m.atByte = 0, 0
	m.ok = true
}

func (m *TextMirror) delta(doc string, s *syncParams) error {
	switch {
	case s.Base == nil || s.Len == nil:
		return errNoSyncBody
	case !m.ok:
		return errNotSynced
	case doc != m.doc || s.Epoch != m.epoch || *s.Base != m.version:
		return fmt.Errorf("%w: doc %q epoch %d base %d, the mirror holds %q epoch %d version %d",
			errStale, doc, s.Epoch, *s.Base, m.doc, m.epoch, m.version)
	case len(s.Edits) > MaxReportEdits:
		return fmt.Errorf("%w: %d, the limit is %d", errTooMany, len(s.Edits), MaxReportEdits)
	}

	for i, e := range s.Edits {
		if err := m.apply(e); err != nil {
			return fmt.Errorf("edit %d [%d, %d]: %w", i, e.offset, e.length, err)
		}
	}

	if m.len16 != *s.Len {
		return fmt.Errorf("%w: %d UTF-16 units, the page has %d", errLength, m.len16, *s.Len)
	}

	m.version = s.Version

	return nil
}

func (m *TextMirror) apply(e textEdit) error {
	if e.offset < 0 || e.length < 0 || e.offset > m.len16 || e.length > m.len16-e.offset {
		return fmt.Errorf("%w (%d units)", errBadRange, m.len16)
	}

	start, err := m.byteAt(e.offset)
	if err != nil {
		return err
	}

	end, err := m.byteAt(e.offset + e.length)
	if err != nil {
		return err
	}

	n16, ascii := utf16Len(e.text)
	m.buf = replaceBytes(m.buf, start, end, e.text)
	m.len16 += n16 - e.length
	m.ascii = m.ascii && ascii
	// The text before the edit is unchanged, so its start stays a valid
	// mapping.
	m.at16, m.atByte = e.offset, start

	return nil
}

// replaceBytes replaces buf[start:end] with text in place, growing buf
// only when it lacks the capacity.
func replaceBytes(buf []byte, start, end int, text string) []byte {
	oldLen := len(buf)
	newLen := oldLen - (end - start) + len(text)

	if newLen > oldLen {
		buf = append(buf, make([]byte, newLen-oldLen)...)
	}

	copy(buf[start+len(text):], buf[end:oldLen])
	copy(buf[start:], text)

	return buf[:newLen]
}

// byteAt maps a UTF-16 offset into buf (0 ≤ off ≤ len16) to a byte
// offset. It scans from the nearest known point: the start, the end or
// the last offset mapped.
func (m *TextMirror) byteAt(off int) (int, error) {
	if m.ascii {
		return off, nil
	}

	at16, atByte, dist := 0, 0, off
	if d := m.len16 - off; d < dist {
		at16, atByte, dist = m.len16, len(m.buf), d
	}

	if d := off - m.at16; max(d, -d) < dist {
		at16, atByte = m.at16, m.atByte
	}

	for at16 < off {
		r, size := utf8.DecodeRune(m.buf[atByte:])
		atByte += size
		at16 += runeLen16(r)
	}

	for at16 > off {
		r, size := utf8.DecodeLastRune(m.buf[:atByte])
		atByte -= size
		at16 -= runeLen16(r)
	}

	if at16 != off {
		return 0, fmt.Errorf("%w at %d", errSurrogate, off)
	}

	m.at16, m.atByte = at16, atByte

	return atByte, nil
}

// utf16Len returns the UTF-16 length of text and whether it is all ASCII.
// The mirror's text comes from JSON strings, so it is valid UTF-8.
func utf16Len(text string) (n int, ascii bool) {
	ascii = true

	for i := 0; i < len(text); {
		if text[i] < utf8.RuneSelf {
			n++
			i++

			continue
		}

		ascii = false
		r, size := utf8.DecodeRuneInString(text[i:])
		n += runeLen16(r)
		i += size
	}

	return n, ascii
}

func runeLen16(r rune) int {
	if r >= 0x10000 {
		return 2
	}

	return 1
}
