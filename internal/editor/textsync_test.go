package editor

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
)

// edit is a test edit: [offset, length, text] in UTF-16 units.
type edit struct {
	off, n int
	text   string
}

func (e edit) MarshalJSON() ([]byte, error) { return json.Marshal([]any{e.off, e.n, e.text}) }

func fullMsg(t *testing.T, doc string, epoch, version int64, text string) json.RawMessage {
	t.Helper()

	return mustJSON(t, map[string]any{
		"doc": doc, "line": 1, "character": 2,
		"sync": map[string]any{"epoch": epoch, "version": version, "text": text},
	})
}

// deltaMsg is a delta report whose page text after the edits is page:
// its length and checksum come from it, as the page computes them.
func deltaMsg(t *testing.T, doc string, epoch, base, version int64, page string, edits ...edit) json.RawMessage {
	t.Helper()

	units := utf16.Encode([]rune(page))

	return deltaRaw(t, doc, epoch, base, version, len(units), pageSum(units), edits...)
}

// deltaRaw is a delta report with the length and checksum given.
func deltaRaw(t *testing.T, doc string, epoch, base, version int64, len16 int, sum uint32, edits ...edit) json.RawMessage {
	t.Helper()

	if edits == nil {
		edits = []edit{}
	}

	return mustJSON(t, map[string]any{
		"doc": doc, "line": 3, "character": 4,
		"sync": map[string]any{
			"epoch": epoch, "base": base, "version": version, "len": len16, "sum": sum, "edits": edits,
		},
	})
}

// pageSum is the page's textSum (bqui-editor.js) over UTF-16 code units:
// FNV-1a 32, with an unpaired surrogate counted as U+FFFD. It is written
// apart from TextSum, as the page's port, so the tests compare the two.
func pageSum(u []uint16) uint32 {
	h := uint32(0x811c9dc5)

	for i, c := range u {
		if c&0xF800 == 0xD800 {
			var paired bool
			if c < 0xDC00 {
				paired = i+1 < len(u) && u[i+1]&0xFC00 == 0xDC00
			} else {
				paired = i > 0 && u[i-1]&0xFC00 == 0xD800
			}

			if !paired {
				c = 0xFFFD
			}
		}

		h = (h ^ uint32(c)) * 0x01000193
	}

	return h
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// mustText receives msg and wants the mirror's text to be want.
func mustText(t *testing.T, m *TextMirror, msg json.RawMessage, want string) ChangeReport {
	t.Helper()

	r, err := m.Receive(msg)
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}

	if r.Resync || r.Text == nil || *r.Text != want {
		t.Fatalf("report %+v, text %q; want %q", r, deref(r.Text), want)
	}

	return r
}

// mustResync receives msg and wants a resync for want, with no text and
// the mirror out of step.
func mustResync(t *testing.T, m *TextMirror, msg json.RawMessage, want error) ChangeReport {
	t.Helper()

	r, err := m.Receive(msg)
	if !errors.Is(err, want) || !r.Resync || r.Text != nil || m.ok {
		t.Fatalf("report %+v, error %v, in step %v; want a resync for %v", r, err, m.ok, want)
	}

	return r
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}

	return *s
}

func TestTextMirrorDeltas(t *testing.T) {
	cases := []struct {
		name  string
		start string
		// reports, each the edits of one report and the text after it.
		reports [][]edit
		want    []string
	}{
		{"insert", "SELECT 1", [][]edit{{{8, 0, " AS x"}}}, []string{"SELECT 1 AS x"}},
		{"delete", "SELECT 12", [][]edit{{{7, 1, ""}}}, []string{"SELECT 2"}},
		{"replace", "SELECT a FROM t", [][]edit{{{7, 1, "b, c"}}}, []string{"SELECT b, c FROM t"}},
		{"at start and end", "b", [][]edit{{{1, 0, "c"}, {0, 0, "a"}}}, []string{"abc"}},
		// Monaco's multi-cursor event: descending offsets, each valid in
		// the text the earlier ones left.
		{
			"multi-cursor", "a\nb\nc",
			[][]edit{{{4, 0, "-- "}, {2, 0, "-- "}, {0, 0, "-- "}}},
			[]string{"-- a\n-- b\n-- c"},
		},
		{"two events", "x", [][]edit{{{1, 0, "y"}, {0, 1, "z"}}}, []string{"zy"}},
		{
			"several reports", "",
			[][]edit{{{0, 0, "ab"}}, {{1, 0, "X"}}, {{0, 3, ""}}},
			[]string{"ab", "aXb", ""},
		},
		{
			"bmp non-ascii", "café 日本",
			[][]edit{{{3, 1, "e"}, {5, 0, "x"}}, {{6, 2, "語"}}},
			[]string{"cafe x日本", "cafe x語"},
		},
		{
			"insert surrogate pair", "ab",
			[][]edit{{{1, 0, "😀"}}, {{3, 0, "c"}}},
			[]string{"a😀b", "a😀cb"},
		},
		{"delete surrogate pair", "a😀b", [][]edit{{{1, 2, ""}}}, []string{"ab"}},
		{
			"after surrogate pairs", "😀😀x",
			[][]edit{{{4, 1, "y"}}, {{2, 0, "é"}}},
			[]string{"😀😀y", "😀é😀y"},
		},
		{
			"crlf", "SELECT 1\r\nFROM t",
			[][]edit{{{10, 0, "\r\n"}}, {{8, 2, ""}}},
			[]string{"SELECT 1\r\n\r\nFROM t", "SELECT 1\r\nFROM t"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var m TextMirror

			r := mustText(t, &m, fullMsg(t, "q1", 1, 1, tc.start), tc.start)
			if !r.Full || r.Doc != "q1" || r.Line != 1 || r.Character != 2 {
				t.Fatalf("full report %+v", r)
			}

			version := int64(1)
			for i, edits := range tc.reports {
				r := mustText(t, &m, deltaMsg(t, "q1", 1, version, version+1, tc.want[i], edits...), tc.want[i])
				if r.Full || r.Line != 3 || r.Character != 4 {
					t.Fatalf("delta report %+v", r)
				}

				version++
			}
		})
	}
}

func TestTextMirrorCursorOnly(t *testing.T) {
	var m TextMirror

	mustText(t, &m, fullMsg(t, "q1", 1, 1, "x"), "x")

	for _, msg := range []string{`{"doc":"q2","line":5,"character":6}`, `{"doc":"q2","line":5,"character":6,"sync":null}`} {
		r, err := m.Receive(json.RawMessage(msg))
		if err != nil || r.Text != nil || r.Resync || r.Full || r.Doc != "q2" || r.Line != 5 || r.Character != 6 {
			t.Fatalf("cursor-only report %s: %+v, %v", msg, r, err)
		}
	}

	// The mirror still holds q1.
	mustText(t, &m, deltaMsg(t, "q1", 1, 1, 2, "xy", edit{1, 0, "y"}), "xy")
}

func TestTextMirrorResync(t *testing.T) {
	base := func(t *testing.T) *TextMirror {
		t.Helper()

		m := &TextMirror{}
		mustText(t, m, fullMsg(t, "q1", 2, 5, "a😀b"), "a😀b")

		return m
	}

	cases := []struct {
		name string
		msg  func(t *testing.T, m *TextMirror) json.RawMessage
		want error
	}{
		{"wrong base", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 4, 6, "xa😀b", edit{0, 0, "x"})
		}, errStale},
		{"wrong doc", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q2", 2, 5, 6, "xa😀b", edit{0, 0, "x"})
		}, errStale},
		{"old epoch after a new full report", func(t *testing.T, m *TextMirror) json.RawMessage {
			mustText(t, m, fullMsg(t, "q1", 3, 1, "a😀b"), "a😀b")

			return deltaMsg(t, "q1", 2, 1, 2, "xa😀b", edit{0, 0, "x"})
		}, errStale},
		{"offset past the end", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, "a😀bx", edit{5, 0, "x"})
		}, errBadRange},
		{"length past the end", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, "a😀", edit{3, 2, ""})
		}, errBadRange},
		{"negative offset", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, "xa😀b", edit{-1, 0, "x"})
		}, errBadRange},
		{"offset inside a surrogate pair", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, "xa😀b", edit{2, 0, "x"})
		}, errSurrogate},
		{"end inside a surrogate pair", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, "abc", edit{0, 2, ""})
		}, errSurrogate},
		{"len mismatch", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaRaw(t, "q1", 2, 5, 6, 6, pageSum(utf16.Encode([]rune("xa😀b"))), edit{0, 0, "x"})
		}, errLength},
		{"checksum mismatch", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, "ya😀b", edit{0, 0, "x"})
		}, errChecksum},
		{"too many edits", func(t *testing.T, _ *TextMirror) json.RawMessage {
			edits := make([]edit, MaxReportEdits+1)
			for i := range edits {
				edits[i] = edit{0, 0, ""}
			}

			return deltaMsg(t, "q1", 2, 5, 6, "a😀b", edits...)
		}, errTooMany},
		{"no base", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"version":6,"len":4,"sum":1,"edits":[]}}`)
		}, errNoSyncBody},
		{"no checksum", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"base":5,"version":6,"len":4,"edits":[]}}`)
		}, errNoSyncBody},
		// Edits that do not decode name their document and resync.
		{"edit text not a string", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"base":5,"version":6,"len":5,"sum":1,"edits":[[3,0,1]]}}`)
		}, errDecode},
		{"edit with two fields", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"base":5,"version":6,"len":4,"sum":1,"edits":[[0,0]]}}`)
		}, errDecode},
		{"edit with four fields", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"base":5,"version":6,"len":4,"sum":1,"edits":[[0,0,"",1]]}}`)
		}, errDecode},
		{"offset not an integer", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"base":5,"version":6,"len":4,"sum":1,"edits":[["a",0,""]]}}`)
		}, errDecode},
		{"sync not an object", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":[1]}`)
		}, errDecode},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base(t)

			r := mustResync(t, m, tc.msg(t, m), tc.want)
			if r.Doc == "" || r.Line != 3 && r.Line != 0 {
				t.Fatalf("resync report %+v: want the document named", r)
			}

			// Later good-looking deltas resync until a full report.
			mustResync(t, m, deltaMsg(t, r.Doc, 2, 5, 6, "xa😀b", edit{0, 0, "x"}), errNotSynced)

			mustText(t, m, fullMsg(t, "q1", 4, 1, "new"), "new")
			mustText(t, m, deltaMsg(t, "q1", 4, 1, 2, "new!", edit{3, 0, "!"}), "new!")
		})
	}
}

// TestTextMirrorSameLength covers divergences that keep the length:
// only the checksum catches them, and each must resync, never hand on a
// wrong text. The reviewer's probes are the seeds.
func TestTextMirrorSameLength(t *testing.T) {
	cases := []struct {
		name, start string
		edits       []edit
		page        []uint16 // the page's text after its events
	}{
		// One event's changes listed in the wrong order: the page ran
		// [2,0,"y"] then [0,0,"x"] on "ab".
		{"wrong order", "ab", []edit{{0, 0, "x"}, {2, 0, "y"}}, utf16.Encode([]rune("xaby"))},
		// The page missed an event (version 2 replaced a with b) and
		// lists only version 3's insert.
		{"missed event", "SELECT a", []edit{{8, 0, "c"}}, utf16.Encode([]rune("SELECT bc"))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var m TextMirror

			mustText(t, &m, fullMsg(t, "q", 1, 1, tc.start), tc.start)
			mustResync(t, &m, deltaRaw(t, "q", 1, 1, 3, len(tc.page), pageSum(tc.page), tc.edits...), errChecksum)
		})
	}

	// A lone high surrogate, then a lone low one typed after it: the page
	// pairs them into 😀, JSON gave Go U+FFFD twice.
	t.Run("lone surrogates pair up", func(t *testing.T) {
		var m TextMirror

		if _, err := m.Receive(json.RawMessage(`{"doc":"q","sync":{"epoch":1,"version":1,"text":"\ud83d"}}`)); err != nil {
			t.Fatal(err)
		}

		page := []uint16{0xD83D, 0xDE00}
		msg := json.RawMessage(`{"doc":"q","sync":{"epoch":1,"base":1,"version":2,"len":2,"sum":` +
			string(mustJSON(t, pageSum(page))) + `,"edits":[[1,0,"\ude00"]]}}`)
		mustResync(t, &m, msg, errChecksum)

		// The resync's full text then sums the same on both sides.
		full := string(utf16.Decode(page))
		mustText(t, &m, fullMsg(t, "q", 2, 2, full), full)
		mustText(t, &m, deltaMsg(t, "q", 2, 2, 3, full+"x", edit{2, 0, "x"}), full+"x")
	})
}

// TestTextSumMatchesPage checks TextSum against the page's computation
// on texts JSON hands Go unchanged, and on unpaired surrogates, which it
// hands Go as U+FFFD.
func TestTextSumMatchesPage(t *testing.T) {
	for _, s := range []string{"", "SELECT 1", "café 日本", "😀x😀", "\r\n", "�"} {
		if got, want := TextSum([]byte(s)), pageSum(utf16.Encode([]rune(s))); got != want {
			t.Errorf("TextSum(%q) = %08x, the page sums %08x", s, got, want)
		}
	}

	for _, units := range [][]uint16{{0xD83D}, {0xDE00}, {'a', 0xDE00, 0xD83D, 'b'}, {0xD83D, 0xD83D, 0xDE00}} {
		var s string
		if err := json.Unmarshal([]byte(hexEscapes(units)), &s); err != nil {
			t.Fatal(err)
		}

		if got, want := TextSum([]byte(s)), pageSum(units); got != want {
			t.Errorf("units %04x: TextSum = %08x, the page sums %08x", units, got, want)
		}
	}
}

// hexEscapes writes units as a JSON string of \u escapes, as
// JSON.stringify writes lone surrogates.
func hexEscapes(units []uint16) string {
	const hex = "0123456789abcdef"

	var b strings.Builder

	b.WriteByte('"')

	for _, u := range units {
		b.WriteString(`\u`)
		b.WriteByte(hex[u>>12&0xF])
		b.WriteByte(hex[u>>8&0xF])
		b.WriteByte(hex[u>>4&0xF])
		b.WriteByte(hex[u&0xF])
	}

	b.WriteByte('"')

	return b.String()
}

// TestTextMirrorEditBound keeps the control just under the bound:
// MaxReportEdits edits apply.
func TestTextMirrorEditBound(t *testing.T) {
	var m TextMirror

	mustText(t, &m, fullMsg(t, "q1", 1, 1, ""), "")

	edits := make([]edit, MaxReportEdits)
	for i := range edits {
		edits[i] = edit{0, 0, "a"}
	}

	want := strings.Repeat("a", MaxReportEdits)
	mustText(t, &m, deltaMsg(t, "q1", 1, 1, 2, want, edits...), want)
}

// TestTextMirrorWorkBudget crosses the per-report work budget (bytes
// scanned and moved), with a control just under it.
func TestTextMirrorWorkBudget(t *testing.T) {
	const (
		size  = 1000
		floor = 4 * size // the budget is max(4 × text, floor)
	)

	text := strings.Repeat("é", size/2) // non-ASCII: offsets are scanned
	report := func(n int) json.RawMessage {
		// n inserts at the start of a 1,000-byte text: each moves the whole
		// tail (about 1,000 bytes); the scans are free (offset 0).
		edits := make([]edit, n)
		for i := range edits {
			edits[i] = edit{0, 0, "a"}
		}

		page := strings.Repeat("a", n) + text

		return deltaMsg(t, "q", 1, 1, 2, page, edits...)
	}

	// Each insert moves the tail (len(buf) - 0) plus one byte: 1,001,
	// 1,002, … bytes; three fit in 4,000 with room, four do not.
	var m TextMirror

	m.workFloor = floor
	mustText(t, &m, fullMsg(t, "q", 1, 1, text), text)
	mustText(t, &m, report(3), "aaa"+text)

	var over TextMirror

	over.workFloor = floor
	mustText(t, &over, fullMsg(t, "q", 1, 1, text), text)
	mustResync(t, &over, report(4), errBudget)
}

func TestTextMirrorShrinks(t *testing.T) {
	var m TextMirror

	big := strings.Repeat("x", 4<<20)
	mustText(t, &m, fullMsg(t, "q", 1, 1, big), big)
	mustText(t, &m, fullMsg(t, "q", 2, 1, "small"), "small")

	if c := cap(m.buf); c > shrinkAbove {
		t.Errorf("after a small full report the buffer keeps %d bytes", c)
	}

	// Control: a text of over a quarter of the capacity keeps the buffer.
	mustText(t, &m, fullMsg(t, "q", 3, 1, big), big)
	mustText(t, &m, fullMsg(t, "q", 4, 1, big[:2<<20]), big[:2<<20])

	if c := cap(m.buf); c < 4<<20 {
		t.Errorf("a full report of half the capacity reallocated (cap %d)", c)
	}
}

func TestTextMirrorForget(t *testing.T) {
	var m TextMirror

	mustText(t, &m, fullMsg(t, "q1", 1, 1, "x"), "x")
	m.Forget()
	mustResync(t, &m, deltaMsg(t, "q1", 1, 1, 2, "xy", edit{1, 0, "y"}), errNotSynced)
}

// TestTextMirrorLateFull: the page answers a resync for a document it no
// longer shows with that document's last text, marked late. The text
// goes on, as a full report, but the mirror keeps following the shown
// document.
func TestTextMirrorLateFull(t *testing.T) {
	var m TextMirror

	mustText(t, &m, fullMsg(t, "b", 2, 1, "SELECT b"), "SELECT b")

	late := mustJSON(t, map[string]any{
		"doc": "a", "line": 0, "character": 0,
		"sync": map[string]any{"epoch": 1, "version": 7, "text": "SELECT a -- typed", "late": true},
	})

	r := mustText(t, &m, late, "SELECT a -- typed")
	if !r.Full || r.Doc != "a" {
		t.Fatalf("late report %+v: want a full report for a", r)
	}

	// b's deltas still apply.
	mustText(t, &m, deltaMsg(t, "b", 2, 1, 2, "SELECT b;", edit{8, 0, ";"}), "SELECT b;")
}

// TestTextMirrorMalformed: a report whose envelope does not decode
// returns only an error, but leaves the mirror out of step, so the next
// delta resyncs instead of building on a text that missed that report.
func TestTextMirrorMalformed(t *testing.T) {
	for _, msg := range []string{`{`, `{"doc":1}`, `{"doc":"q1","line":"x"}`} {
		var m TextMirror

		mustText(t, &m, fullMsg(t, "q1", 1, 1, "x"), "x")

		if r, err := m.Receive(json.RawMessage(msg)); err == nil || r.Text != nil || r.Resync {
			t.Errorf("Receive(%s) = %+v, %v; want only an error", msg, r, err)
		}

		mustResync(t, &m, deltaMsg(t, "q1", 1, 1, 2, "xy", edit{1, 0, "y"}), errNotSynced)
	}
}

// fuzzAlphabet holds the texts a fuzzed edit inserts: ASCII, BMP
// non-ASCII, a surrogate pair, CRLF and nothing.
var fuzzAlphabet = []string{"", "a", "SELECT ", "é", "日本", "😀", "\r\n", "\n", "x😀y"}

// Bounds for FuzzTextMirror, so a run stays small in time and memory.
const (
	fuzzMaxStart  = 4 << 10
	fuzzMaxScript = 512
)

// FuzzTextMirror applies random edit scripts to a UTF-16 reference, as
// the page's model holds the text, and to the mirror, in reports of
// random size with the page's length and checksum, and wants the same
// text after each report.
func FuzzTextMirror(f *testing.F) {
	f.Add("SELECT 1", []byte{0, 3, 1, 2, 7, 1, 0, 5, 9, 0, 2, 4})
	f.Add("a😀b日本\r\nc", []byte{2, 2, 5, 1, 1, 0, 0, 3, 6, 6, 2, 7})
	f.Add("", []byte{0, 0, 5, 0, 1, 0, 3, 1})
	f.Add("ab", []byte{0, 0, 1, 1, 255, 0, 1, 0})

	f.Fuzz(func(t *testing.T, start string, script []byte) {
		if len(start) > fuzzMaxStart || len(script) > fuzzMaxScript {
			t.Skip()
		}

		start = strings.ToValidUTF8(start, "�")
		ref := utf16.Encode([]rune(start))

		var m TextMirror

		mustText(t, &m, fullMsg(t, "q", 1, 1, start), start)

		version := int64(1)

		var edits []edit

		for len(script) >= 4 {
			off := splitSafe(ref, int(script[0])*len(ref)/255)
			end := splitSafe(ref, off+int(script[1])%(len(ref)-off+1))
			text := fuzzAlphabet[int(script[2])%len(fuzzAlphabet)]
			send := script[3]%3 == 0
			script = script[4:]

			ins := utf16.Encode([]rune(text))
			ref = append(ref[:off:off], append(ins, ref[end:]...)...)
			edits = append(edits, edit{off, end - off, text})

			if send || len(script) < 4 {
				want := string(utf16.Decode(ref))
				mustText(t, &m, deltaRaw(t, "q", 1, version, version+1, len(ref), pageSum(ref), edits...), want)

				version++
				edits = nil
			}
		}
	})
}

// splitSafe moves off back off the second half of a surrogate pair:
// Monaco's offsets never split one.
func splitSafe(ref []uint16, off int) int {
	if off > 0 && off < len(ref) && utf16.IsSurrogate(rune(ref[off])) && ref[off] >= 0xDC00 {
		return off - 1
	}

	return off
}
