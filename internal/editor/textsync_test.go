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

func deltaMsg(t *testing.T, doc string, epoch, base, version int64, len16 int, edits ...edit) json.RawMessage {
	t.Helper()

	if edits == nil {
		edits = []edit{}
	}

	return mustJSON(t, map[string]any{
		"doc": doc, "line": 3, "character": 4,
		"sync": map[string]any{"epoch": epoch, "base": base, "version": version, "len": len16, "edits": edits},
	})
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func len16(s string) int { return len(utf16.Encode([]rune(s))) }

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
				r := mustText(t, &m, deltaMsg(t, "q1", 1, version, version+1, len16(tc.want[i]), edits...), tc.want[i])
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

	r, err := m.Receive(json.RawMessage(`{"doc":"q2","line":5,"character":6}`))
	if err != nil || r.Text != nil || r.Resync || r.Full || r.Doc != "q2" || r.Line != 5 || r.Character != 6 {
		t.Fatalf("cursor-only report %+v, %v", r, err)
	}

	// The mirror still holds q1.
	mustText(t, &m, deltaMsg(t, "q1", 1, 1, 2, 2, edit{1, 0, "y"}), "xy")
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
			return deltaMsg(t, "q1", 2, 4, 6, 5, edit{0, 0, "x"})
		}, errStale},
		{"wrong doc", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q2", 2, 5, 6, 5, edit{0, 0, "x"})
		}, errStale},
		{"old epoch after a new full report", func(t *testing.T, m *TextMirror) json.RawMessage {
			mustText(t, m, fullMsg(t, "q1", 3, 1, "a😀b"), "a😀b")

			return deltaMsg(t, "q1", 2, 1, 2, 5, edit{0, 0, "x"})
		}, errStale},
		{"offset past the end", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, 5, edit{5, 0, "x"})
		}, errBadRange},
		{"length past the end", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, 3, edit{3, 2, ""})
		}, errBadRange},
		{"negative offset", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, 5, edit{-1, 0, "x"})
		}, errBadRange},
		{"offset inside a surrogate pair", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, 5, edit{2, 0, "x"})
		}, errSurrogate},
		{"end inside a surrogate pair", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, 3, edit{0, 2, ""})
		}, errSurrogate},
		{"len mismatch", func(t *testing.T, _ *TextMirror) json.RawMessage {
			return deltaMsg(t, "q1", 2, 5, 6, 6, edit{0, 0, "x"})
		}, errLength},
		{"too many edits", func(t *testing.T, _ *TextMirror) json.RawMessage {
			edits := make([]edit, MaxReportEdits+1)
			for i := range edits {
				edits[i] = edit{0, 0, ""}
			}

			return deltaMsg(t, "q1", 2, 5, 6, 4, edits...)
		}, errTooMany},
		{"no base", func(_ *testing.T, _ *TextMirror) json.RawMessage {
			return json.RawMessage(`{"doc":"q1","sync":{"epoch":2,"version":6,"edits":[]}}`)
		}, errNoSyncBody},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base(t)

			r, err := m.Receive(tc.msg(t, m))
			if !errors.Is(err, tc.want) || !r.Resync || r.Text != nil || r.Doc == "" {
				t.Fatalf("report %+v, error %v; want a resync for %v", r, err, tc.want)
			}

			// Later good-looking deltas resync until a full report.
			r, err = m.Receive(deltaMsg(t, r.Doc, 2, 5, 6, 5, edit{0, 0, "x"}))
			if !errors.Is(err, errNotSynced) || !r.Resync {
				t.Fatalf("delta after a mismatch: %+v, %v; want a resync", r, err)
			}

			mustText(t, m, fullMsg(t, "q1", 4, 1, "new"), "new")
			mustText(t, m, deltaMsg(t, "q1", 4, 1, 2, 4, edit{3, 0, "!"}), "new!")
		})
	}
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

	mustText(t, &m, deltaMsg(t, "q1", 1, 1, 2, MaxReportEdits, edits...), strings.Repeat("a", MaxReportEdits))
}

func TestTextMirrorForget(t *testing.T) {
	var m TextMirror

	mustText(t, &m, fullMsg(t, "q1", 1, 1, "x"), "x")
	m.Forget()

	if r, err := m.Receive(deltaMsg(t, "q1", 1, 1, 2, 2, edit{1, 0, "y"})); !r.Resync || !errors.Is(err, errNotSynced) {
		t.Fatalf("delta after Forget: %+v, %v; want a resync", r, err)
	}
}

func TestTextMirrorMalformed(t *testing.T) {
	var m TextMirror

	for _, msg := range []string{
		`{`, `{"doc":"q","sync":{"epoch":1,"base":1,"len":1,"edits":[[0,0]]}}`,
		`{"doc":"q","sync":{"epoch":1,"base":1,"len":1,"edits":[["a",0,""]]}}`,
	} {
		if r, err := m.Receive(json.RawMessage(msg)); err == nil || r.Text != nil {
			t.Errorf("Receive(%s) = %+v, %v; want an error", msg, r, err)
		}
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
// random size, and wants the same text and length after each report.
func FuzzTextMirror(f *testing.F) {
	f.Add("SELECT 1", []byte{0, 3, 1, 2, 7, 1, 0, 5, 9, 0, 2, 4})
	f.Add("a😀b日本\r\nc", []byte{2, 2, 5, 1, 1, 0, 0, 3, 6, 6, 2, 7})
	f.Add("", []byte{0, 0, 5, 0, 1, 0, 3, 1})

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
				mustText(t, &m, deltaMsg(t, "q", 1, version, version+1, len(ref), edits...), want)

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
