package editor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/paulourio/bqlang/bqconfig"
)

// MaxReportEdits bounds the edits one delta change report may carry. The
// page falls back to a full report well before this (512 pending edits);
// a report past it is refused and resynced.
const MaxReportEdits = 4096

// deltaWorkFloor is the least work, in bytes scanned and moved, that one
// delta report may cost before it is refused and resynced; the budget is
// the larger of this and four times the text. Edits near the top of a
// large text each move its tail, so edits × size is bounded here: past
// the budget the page's whole text is the cheaper path.
//
// The page bounds the same work in UTF-16 units (MAX_PENDING_WORK in
// bqui-editor.js) while this counts bytes, up to three per unit, so on
// non-ASCII text Go may refuse a report the page thought small. That
// costs a resync round trip, never text; measure change_resync on a large
// CJK document before tuning either side.
const deltaWorkFloor = 32 << 20

// shrinkAbove is the buffer capacity past which a full report that needs
// less than a quarter of it allocates a smaller buffer.
const shrinkAbove = 1 << 20

// TextMirror keeps Go's copy of the shown document's text in step with
// the page's change reports (the app message "changed"). The page sends
// the whole text after Go set it (a document switch, a rename) and
// otherwise only the edits since its last report, tagged with a sync
// epoch, the model version they start from, the UTF-16 length and a
// checksum of the text they leave. A report that does not line up, or
// whose result does not match the checksum, asks for a resync (one full
// report) before its text is used.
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

	// work counts the bytes one delta report has scanned and moved, up to
	// budget; workFloor replaces deltaWorkFloor when set (tests).
	work, budget, workFloor int

	// snap caches string(buf) at version when already materialized, and
	// hasDir/dirKnown cache whether buf contains a "bqlang:" marker so
	// LayoutWindow neither rescans nor copies multi-MiB buffers per key.
	snap             string
	hasDir, dirKnown bool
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

// changeParams is the page's "changed" message. Sync is decoded apart,
// so a report whose edits do not decode still names its document.
type changeParams struct {
	Doc       string          `json:"doc"`
	Line      int             `json:"line"`
	Character int             `json:"character"`
	Sync      json.RawMessage `json:"sync"`
}

// syncParams is a report's text: the whole Text, or the Edits from model
// version Base that leave Len UTF-16 units whose TextSum is Sum. Late
// marks the whole text of a document the page no longer shows, sent to
// answer a resync for it: it goes on to the workspace but does not
// replace the mirror, which follows the shown document.
type syncParams struct {
	Epoch   int64      `json:"epoch"`
	Version int64      `json:"version"`
	Text    *string    `json:"text"`
	Late    bool       `json:"late"`
	Base    *int64     `json:"base"`
	Len     *int       `json:"len"`
	Sum     *uint32    `json:"sum"`
	Edits   []textEdit `json:"edits"`
}

// textEdit is one Monaco content change, [rangeOffset, rangeLength,
// text], with offsets in UTF-16 code units of the text before it.
type textEdit struct {
	offset, length int
	text           string
}

// UnmarshalJSON decodes [offset, length, text] in one pass: the decoder
// fills the pointers the array holds, and the fourth slot catches a
// longer array.
func (e *textEdit) UnmarshalJSON(b []byte) error {
	var extra json.RawMessage

	parts := [4]any{&e.offset, &e.length, &e.text, &extra}
	if err := json.Unmarshal(b, &parts); err != nil {
		return err
	}

	if parts[2] == nil || extra != nil {
		return errors.New("edit is not [offset, length, text]")
	}

	return nil
}

// Reasons a delta report resyncs. Receive wraps them with the details.
var (
	errDecode     = errors.New("sync does not decode")
	errNoSyncBody = errors.New("sync has neither text nor base, len and sum")
	errNotSynced  = errors.New("no full text since the last mismatch")
	errStale      = errors.New("edits start from another text")
	errTooMany    = errors.New("too many edits")
	errBadRange   = errors.New("edit range outside the text")
	errSurrogate  = errors.New("edit splits a surrogate pair")
	errLength     = errors.New("text length differs from the page's")
	errChecksum   = errors.New("text checksum differs from the page's")
	errBudget     = errors.New("edits cost more than the whole text")
)

// Receive applies one "changed" message. A report that cannot apply
// returns Resync set, the cursor filled in, and an error naming why; every
// later delta resyncs too until a full report arrives. A message whose
// envelope does not decode returns only an error: its document is
// unknown, so no resync can be asked for, but the mirror is marked out
// of step, so the next delta asks.
func (m *TextMirror) Receive(params json.RawMessage) (ChangeReport, error) {
	var p changeParams
	if err := json.Unmarshal(params, &p); err != nil {
		m.ok = false

		return ChangeReport{}, fmt.Errorf("editor: change report: %w", err)
	}

	r := ChangeReport{Doc: p.Doc, Line: p.Line, Character: p.Character}

	if len(p.Sync) == 0 || string(p.Sync) == "null" {
		return r, nil
	}

	var s syncParams

	err := json.Unmarshal(p.Sync, &s)

	switch {
	case err != nil:
		err = fmt.Errorf("%w: %w", errDecode, err)
	case s.Text != nil:
		if !s.Late {
			m.full(p.Doc, s.Epoch, s.Version, *s.Text)
		}

		r.Text, r.Full = s.Text, true

		return r, nil
	default:
		err = m.delta(p.Doc, &s)
	}

	if err != nil {
		m.ok = false
		r.Resync = true

		return r, fmt.Errorf("editor: change report for %q: %w", p.Doc, err)
	}

	text := string(m.buf)
	m.snap = text
	r.Text = &text

	return r, nil
}

// Doc is the document the mirror holds ("" before the first report).
func (m *TextMirror) Doc() string { return m.doc }

// Forget drops the mirror's text, so the next delta resyncs (smoke checks
// drive the resync path with it, and a dropped page message).
func (m *TextMirror) Forget() {
	m.ok = false
	m.snap = ""
	m.dirKnown = false
}

func (m *TextMirror) full(doc string, epoch, version int64, text string) {
	m.doc, m.epoch, m.version = doc, epoch, version
	// A buffer grown for a much larger text is let go.
	if cap(m.buf) > shrinkAbove && cap(m.buf) > 4*len(text) {
		m.buf = nil
	}

	m.buf = append(m.buf[:0], text...)
	m.len16, m.ascii = utf16Len(text)
	m.at16, m.atByte = 0, 0
	m.snap = text
	m.dirKnown = false
	m.ok = true
}

func (m *TextMirror) delta(doc string, s *syncParams) error {
	switch {
	case s.Base == nil || s.Len == nil || s.Sum == nil:
		return errNoSyncBody
	case !m.ok:
		return errNotSynced
	case doc != m.doc || s.Epoch != m.epoch || *s.Base != m.version:
		return fmt.Errorf("%w: doc %q epoch %d base %d, the mirror holds %q epoch %d version %d",
			errStale, doc, s.Epoch, *s.Base, m.doc, m.epoch, m.version)
	case len(s.Edits) > MaxReportEdits:
		return fmt.Errorf("%w: %d, the limit is %d", errTooMany, len(s.Edits), MaxReportEdits)
	}

	m.snap = ""
	m.work, m.budget = 0, max(4*len(m.buf), m.workFloor)
	if m.workFloor == 0 {
		m.budget = max(m.budget, deltaWorkFloor)
	}

	for i, e := range s.Edits {
		if err := m.apply(e); err != nil {
			return fmt.Errorf("edit %d [%d, %d]: %w", i, e.offset, e.length, err)
		}
	}

	if m.len16 != *s.Len {
		return fmt.Errorf("%w: %d UTF-16 units, the page has %d", errLength, m.len16, *s.Len)
	}

	if sum := TextSum(m.buf); sum != *s.Sum {
		return fmt.Errorf("%w: %08x, the page has %08x", errChecksum, sum, *s.Sum)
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

	if err := m.spend(len(m.buf) - end + len(e.text)); err != nil {
		return err
	}

	if m.dirKnown && m.hasDir && bytes.IndexByte(m.buf[start:min(len(m.buf), end+6)], ':') >= 0 {
		m.dirKnown = false
	}

	n16, ascii := utf16Len(e.text)
	m.buf = replaceBytes(m.buf, start, end, e.text)
	if m.dirKnown && !m.hasDir {
		lo := max(0, start-6)
		hi := min(len(m.buf), start+len(e.text)+6)
		if containsDirectiveBytes(m.buf[lo:hi]) {
			m.hasDir = true
		}
	}

	m.len16 += n16 - e.length
	m.ascii = m.ascii && ascii
	// The text before the edit is unchanged, so its start stays a valid
	// mapping.
	m.at16, m.atByte = e.offset, start

	return nil
}

// spend counts n bytes of work for the current report, refusing it past
// the budget before the work is done.
func (m *TextMirror) spend(n int) error {
	m.work += n
	if m.work > m.budget {
		return fmt.Errorf("%w: over %d bytes scanned and moved", errBudget, m.budget)
	}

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
		at16, atByte, dist = m.at16, m.atByte, max(d, -d)
	}

	if err := m.spend(dist); err != nil {
		return 0, err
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

// FNV-1a, 32 bits.
const (
	fnvOffset = 0x811c9dc5
	fnvPrime  = 0x01000193
)

// TextSum is the change report checksum: FNV-1a (32 bits) over the text's
// UTF-16 code units, as the page computes it over the model's value
// (bqui-editor.js textSum). The page counts an unpaired surrogate as
// U+FFFD, which is what JSON decoding turns it into here, so a text that
// went through a full report sums the same on both sides.
func TextSum(text []byte) uint32 {
	h := uint32(fnvOffset)

	for i := 0; i < len(text); {
		if c := text[i]; c < utf8.RuneSelf {
			h = (h ^ uint32(c)) * fnvPrime
			i++

			continue
		}

		r, size := utf8.DecodeRune(text[i:])
		i += size

		if r >= 0x10000 {
			hi, lo := utf16.EncodeRune(r)
			h = fnvUnit(fnvUnit(h, hi), lo)

			continue
		}

		h = fnvUnit(h, r)
	}

	return h
}

// fnvUnit mixes one UTF-16 code unit (or BMP rune) u into h.
func fnvUnit(h uint32, u rune) uint32 {
	return (h ^ uint32(u)) * fnvPrime //nolint:gosec // a decoded rune or surrogate half is in [0, 0xFFFF]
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

func containsDirectiveBytes(b []byte) bool {
	if len(b) == 0 {
		return false
	}

	return bqconfig.ContainsDirectiveMarker(unsafe.String(unsafe.SliceData(b), len(b)))
}
