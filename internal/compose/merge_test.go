package compose

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// applyHunks rebuilds b from a and the hunks, checking their order.
func applyHunks(t *testing.T, a, b []string, hs []hunk) []string {
	t.Helper()

	var out []string

	at := 0
	for _, h := range hs {
		if h.A0 < at || h.A1 < h.A0 || h.B1 < h.B0 {
			t.Fatalf("bad hunk %+v after line %d", h, at)
		}

		out = append(out, a[at:h.A0]...)
		out = append(out, b[h.B0:h.B1]...)
		at = h.A1
	}

	return append(out, a[at:]...)
}

func randLines(r *rand.Rand, n, alphabet int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("l%d\n", r.IntN(alphabet))
	}

	return out
}

// mutate changes a few random runs of lines.
func mutate(r *rand.Rand, a []string, edits int) []string {
	b := slices.Clone(a)
	for range edits {
		i := r.IntN(len(b) + 1)
		del := min(r.IntN(3), len(b)-i)
		ins := randLines(r, r.IntN(3), 50)
		b = slices.Concat(b[:i], ins, b[i+del:])
	}

	return b
}

func TestDiffLinesProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))

	for range 500 {
		a := randLines(r, r.IntN(60), 8)
		b := mutate(r, a, r.IntN(6))

		hs := diffLines(a, b)
		if got := applyHunks(t, a, b, hs); !slices.Equal(got, b) {
			t.Fatalf("diff does not rebuild b\na %q\nb %q\nhunks %+v", a, b, hs)
		}

		for i := 1; i < len(hs); i++ {
			if hs[i-1].A1 == hs[i].A0 && hs[i-1].B1 == hs[i].B0 {
				t.Fatalf("adjacent hunks not joined: %+v", hs)
			}
		}
	}
}

func TestDiffLinesMinimal(t *testing.T) {
	a := splitLines("a\nb\nc\nd\n")
	b := splitLines("a\nB\nc\nd\ne\n")

	want := []hunk{{1, 2, 1, 2}, {4, 4, 4, 5}}
	if got := diffLines(a, b); !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// Past MaxDiffDistance the diff is one coarse hunk, still correct.
func TestDiffLinesDistanceBound(t *testing.T) {
	for _, n := range []int{MaxDiffDistance / 2, MaxDiffDistance/2 + 1} {
		a := make([]string, n)
		b := make([]string, n)

		for i := range n {
			a[i] = fmt.Sprintf("a%d\n", i)
			b[i] = fmt.Sprintf("b%d\n", i)
		}

		// Shared anchors at both ends, so trimming leaves the middle.
		a = slices.Concat([]string{"x\n"}, a, []string{"y\n"})
		b = slices.Concat([]string{"x\n"}, b, []string{"y\n"})

		hs := diffLines(a, b)
		if got := applyHunks(t, a, b, hs); !slices.Equal(got, b) {
			t.Fatalf("n=%d: diff does not rebuild b", n)
		}

		if len(hs) != 1 || hs[0] != (hunk{1, n + 1, 1, n + 1}) {
			t.Errorf("n=%d: hunks %+v", n, hs)
		}
	}
}

// A 16 MiB query (the store's limit) with edits on both sides merges in
// bounded time: trimming handles nearby edits, and the distance bound
// caps edits scattered over the whole text.
func TestMergeLarge(t *testing.T) {
	const lines = 16 << 20 / 40

	b := make([]string, lines)
	for i := range b {
		b[i] = fmt.Sprintf("SELECT %031d\n", i)
	}

	ai := slices.Clone(b)
	ai[lines/2] = "SELECT 'ai'\n"

	user := slices.Clone(b)
	user[10] = "SELECT 'me'\n"

	start := time.Now()
	m := Merge(strings.Join(b, ""), strings.Join(ai, ""), strings.Join(user, ""))

	if m.Conflict != 0 || len(m.Changes) != 1 || m.Changes[0].Line != lines/2 {
		t.Fatalf("merge %+v", m.Changes)
	}

	// Scattered edits: every 100th line, so the distance is past the bound.
	for i := 0; i < lines; i += 100 {
		user[i] = fmt.Sprintf("-- me %d\n", i)
	}

	m = Merge(strings.Join(b, ""), strings.Join(ai, ""), strings.Join(user, ""))
	if m.Conflict == 0 {
		t.Error("a coarse user hunk over the answer should conflict")
	}

	t.Logf("%d lines: %s", lines, time.Since(start).Round(time.Millisecond))
}

func TestSplitLines(t *testing.T) {
	for in, want := range map[string][]string{
		"":     nil,
		"a":    {"a"},
		"a\n":  {"a\n"},
		"a\nb": {"a\n", "b"},
		"\n\n": {"\n", "\n"},
	} {
		if got := splitLines(in); !slices.Equal(got, want) {
			t.Errorf("splitLines(%q) = %q", in, got)
		}
	}
}

const base = `SELECT user_id, COUNT(*) AS n
FROM events
WHERE d >= '2026-01-01'
GROUP BY user_id;

SELECT 2;
`

func TestMerge(t *testing.T) {
	tests := []struct {
		name            string
		answer, current string
		want            string // Apply(current, Changes)
		conflict        ConflictKind
		forced          string // Apply(current, Forced), when conflicting
	}{
		{
			name:    "no user edits",
			answer:  strings.Replace(base, "GROUP BY user_id;", "GROUP BY user_id\nHAVING n > 10;", 1),
			current: base,
			want:    strings.Replace(base, "GROUP BY user_id;", "GROUP BY user_id\nHAVING n > 10;", 1),
		},
		{
			name:    "user edited another statement and added lines above",
			answer:  strings.Replace(base, "GROUP BY user_id;", "GROUP BY user_id\nHAVING n > 10;", 1),
			current: "-- note\n-- more\n" + strings.Replace(base, "SELECT 2;", "SELECT 3;", 1),
			want: "-- note\n-- more\n" + strings.Replace(strings.Replace(base, "SELECT 2;", "SELECT 3;", 1),
				"GROUP BY user_id;", "GROUP BY user_id\nHAVING n > 10;", 1),
		},
		{
			name:    "user inserted a line right before the changed line",
			answer:  strings.Replace(base, "FROM events", "FROM `p.d.events`", 1),
			current: strings.Replace(base, "FROM events", "-- source\nFROM events", 1),
			want:    strings.Replace(base, "FROM events", "-- source\nFROM `p.d.events`", 1),
		},
		{
			name:     "user typed inside the target",
			answer:   strings.Replace(base, "COUNT(*) AS n", "COUNT(DISTINCT s) AS n", 1),
			current:  strings.Replace(base, "COUNT(*) AS n", "COUNT(*) AS cnt", 1),
			want:     strings.Replace(base, "COUNT(*) AS n", "COUNT(*) AS cnt", 1),
			conflict: ConflictEdited,
			forced:   strings.Replace(base, "COUNT(*) AS n", "COUNT(DISTINCT s) AS n", 1),
		},
		{
			name:     "user deleted the whole target",
			answer:   strings.Replace(base, "SELECT 2;", "SELECT 2 AS two;", 1),
			current:  strings.Replace(base, "SELECT 2;\n", "", 1),
			want:     strings.Replace(base, "SELECT 2;\n", "", 1),
			conflict: ConflictDeleted,
			forced:   strings.Replace(base, "SELECT 2;", "SELECT 2 AS two;", 1),
		},
		{
			name:     "both inserted at the same line",
			answer:   strings.Replace(base, "\nSELECT 2;", "\n-- ai\nSELECT 2;", 1),
			current:  strings.Replace(base, "\nSELECT 2;", "\n-- me\nSELECT 2;", 1),
			want:     strings.Replace(base, "\nSELECT 2;", "\n-- me\nSELECT 2;", 1),
			conflict: ConflictEdited,
			forced:   strings.Replace(base, "\nSELECT 2;", "\n-- ai\nSELECT 2;", 1),
		},
		{
			name: "whole-query answer keeps the user's edits that do not overlap",
			answer: "WITH t AS (SELECT 1)\n" + strings.Replace(strings.Replace(base, "SELECT 2;", "SELECT 2 AS two;", 1),
				"WHERE d >= '2026-01-01'", "WHERE d >= '2026-02-01'", 1),
			current: strings.Replace(base, "GROUP BY user_id;", "GROUP BY 1;", 1),
			want: "WITH t AS (SELECT 1)\n" + strings.Replace(strings.Replace(strings.Replace(base, "SELECT 2;", "SELECT 2 AS two;", 1),
				"WHERE d >= '2026-01-01'", "WHERE d >= '2026-02-01'", 1), "GROUP BY user_id;", "GROUP BY 1;", 1),
		},
		{
			name:    "the user already made the same change",
			answer:  strings.Replace(base, "SELECT 2;", "SELECT 3;", 1),
			current: strings.Replace(base, "SELECT 2;", "SELECT 3;", 1),
			want:    strings.Replace(base, "SELECT 2;", "SELECT 3;", 1),
		},
		{
			name:    "last line without a newline",
			answer:  "SELECT 1\nFROM t",
			current: "-- x\nSELECT 1\nFROM s",
			want:    "-- x\nSELECT 1\nFROM t",
		},
		{
			name:     "last line without a newline, edited by both",
			answer:   "SELECT 1\nFROM t",
			current:  "SELECT 1\nFROM s2",
			want:     "SELECT 1\nFROM s2",
			conflict: ConflictEdited,
			forced:   "SELECT 1\nFROM t",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := base
			if strings.HasPrefix(tt.name, "last line without a newline") {
				b = "SELECT 1\nFROM s"
			}

			m := Merge(b, tt.answer, tt.current)

			if got := Apply(tt.current, m.Changes); got != tt.want {
				t.Errorf("changes give\n%s\nwant\n%s", got, tt.want)
			}

			if m.Conflict != tt.conflict {
				t.Fatalf("conflict %v, want %v", m.Conflict, tt.conflict)
			}

			if tt.conflict != 0 {
				if got := Apply(tt.current, m.Forced); got != tt.forced {
					t.Errorf("forced gives\n%s\nwant\n%s", got, tt.forced)
				}
			} else if m.Forced != nil {
				t.Errorf("forced changes without a conflict: %+v", m.Forced)
			}

			for _, ch := range m.Changes {
				if old := strings.Join(splitLines(tt.current)[ch.Line:ch.Line+ch.OldLines], ""); old != ch.Old {
					t.Errorf("change %+v: Old does not match the current text %q", ch, old)
				}
			}
		})
	}
}

// A change next to a line without a line break keeps that line whole:
// text added after an unterminated last line starts with a line break,
// and AI text without a final one gets one before the user's next line.
func TestMergeUnterminatedLastLine(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, base, answer, current string
		want                        Change
		apply                       string
	}{
		{
			name: "user edited the last line and dropped its newline", base: "SELECT 1\nFROM t\n",
			answer: "SELECT 1\nFROM t\nWHERE x = 1\n", current: "SELECT 1\nFROM u",
			want: Change{Line: 2, Text: "\nWHERE x = 1\n"}, apply: "SELECT 1\nFROM u\nWHERE x = 1\n",
		},
		{
			name: "user only deleted the final newline", base: "SELECT 1\nFROM t\n",
			answer: "SELECT 1\nFROM t\nWHERE x = 1\n", current: "SELECT 1\nFROM t",
			want: Change{Line: 2, Text: "\nWHERE x = 1\n"}, apply: "SELECT 1\nFROM t\nWHERE x = 1\n",
		},
		{
			name: "CRLF", base: "SELECT 1\r\nFROM t\r\n",
			answer: "SELECT 1\r\nFROM t\r\nWHERE x = 1\r\n", current: "SELECT 1\r\nFROM u",
			want: Change{Line: 2, Text: "\r\nWHERE x = 1\r\n"}, apply: "SELECT 1\r\nFROM u\r\nWHERE x = 1\r\n",
		},
		{
			name: "AI text without a newline before lines the user appended", base: "SELECT 1\nFROM t\n",
			answer: "SELECT 1\nFROM t2", current: "SELECT 1\nFROM t\n-- note\n",
			want: Change{Line: 1, OldLines: 1, Old: "FROM t\n", Text: "FROM t2\n"}, apply: "SELECT 1\nFROM t2\n-- note\n",
		},
		// Controls: a terminated last line, and an unterminated base the
		// user left alone (its last line is replaced).
		{
			name: "terminated last line", base: "SELECT 1\nFROM t\n",
			answer: "SELECT 1\nFROM t\nWHERE x = 1\n", current: "SELECT 1\nFROM u\n",
			want: Change{Line: 2, Text: "WHERE x = 1\n"}, apply: "SELECT 1\nFROM u\nWHERE x = 1\n",
		},
		{
			name: "unterminated base untouched", base: "SELECT 1\nFROM t",
			answer: "SELECT 1\nFROM t\nWHERE x = 1\n", current: "SELECT 1\nFROM t",
			want: Change{Line: 1, OldLines: 1, Old: "FROM t", Text: "FROM t\nWHERE x = 1\n"}, apply: "SELECT 1\nFROM t\nWHERE x = 1\n",
		},
	} {
		m := Merge(tc.base, tc.answer, tc.current)
		if m.Conflict != 0 || len(m.Changes) != 1 || m.Changes[0] != tc.want {
			t.Errorf("%s: conflict %v, changes %+v; want %+v", tc.name, m.Conflict, m.Changes, tc.want)
		}

		if got := Apply(tc.current, m.Changes); got != tc.apply {
			t.Errorf("%s: Apply = %q, want %q", tc.name, got, tc.apply)
		}
	}
}

// Disjoint edits, separated by at least one untouched line, always merge
// into both.
func TestMergeProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))

	for n := range 400 {
		size := 8 + r.IntN(40)

		b := make([]string, size)
		for i := range b {
			b[i] = fmt.Sprintf("line %d\n", i) // unique lines: one right diff
		}

		cut := 2 + r.IntN(size-4)
		head, sep, tail := b[:cut], b[cut:cut+1], b[cut+1:]
		newHead, newTail := mutateUnique(r, head, "h"), mutateUnique(r, tail, "t")

		// One side changes the head, the other the tail; which is which
		// alternates.
		ai, user := slices.Concat(newHead, sep, tail), slices.Concat(head, sep, newTail)
		if n%2 == 1 {
			ai, user = user, ai
		}

		want := strings.Join(slices.Concat(newHead, sep, newTail), "")

		m := Merge(strings.Join(b, ""), strings.Join(ai, ""), strings.Join(user, ""))
		if m.Conflict != 0 {
			t.Fatalf("case %d: conflict %v", n, m.Conflict)
		}

		if got := Apply(strings.Join(user, ""), m.Changes); got != want {
			t.Fatalf("case %d:\ngot\n%s\nwant\n%s", n, got, want)
		}
	}
}

func mutateUnique(r *rand.Rand, a []string, tag string) []string {
	out := slices.Clone(a)
	i := r.IntN(len(out) + 1)
	del := min(r.IntN(3), len(out)-i)

	var ins []string
	for k := range r.IntN(3) {
		ins = append(ins, fmt.Sprintf("%s %d\n", tag, k))
	}

	return slices.Concat(out[:i], ins, out[i+del:])
}

// Arbitrary edits on both sides, some ending without a line break: the
// changes are ordered, do not overlap, match the current text, keep every
// current line outside them a whole line, and with no user edits rebuild
// the answer exactly.
func TestMergeInvariants(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))

	for n := range 2000 {
		b := randLines(r, r.IntN(30), 6)
		ai, user := mutate(r, b, 1+r.IntN(4)), mutate(r, b, r.IntN(4))

		if n%5 == 0 {
			user = b
		} else if n%3 == 0 && len(user) > 0 {
			user[len(user)-1] = strings.TrimSuffix(user[len(user)-1], "\n")
		}

		if n%7 == 0 && len(ai) > 0 {
			ai[len(ai)-1] = strings.TrimSuffix(ai[len(ai)-1], "\n")
		}

		cur := strings.Join(user, "")
		m := Merge(strings.Join(b, ""), strings.Join(ai, ""), cur)

		for _, list := range [][]Change{m.Changes, m.Forced} {
			end := 0

			for _, ch := range list {
				if ch.Line < end || ch.Line+ch.OldLines > len(user) {
					t.Fatalf("case %d: change %+v out of order or range (%d lines)", n, ch, len(user))
				}

				if old := strings.Join(user[ch.Line:ch.Line+ch.OldLines], ""); old != ch.Old {
					t.Fatalf("case %d: Old %q, current %q", n, ch.Old, old)
				}

				end = ch.Line + ch.OldLines
			}
		}

		if n%5 == 0 && (m.Conflict != 0 || Apply(cur, m.Changes) != strings.Join(ai, "")) {
			t.Fatalf("case %d: no user edits, but the merge is not the answer", n)
		}

		if m.Conflict == 0 {
			if i, ok := keepsLines(user, m.Changes); !ok {
				t.Fatalf("case %d: current line %d %q is not a whole line in %q", n, i, user[i], Apply(cur, m.Changes))
			}
		}
	}
}

// keepsLines reports whether every line of cur outside the changes is a
// whole line of Apply(cur, changes), and if not, the first that is not.
func keepsLines(cur []string, changes []Change) (int, bool) {
	out := Apply(strings.Join(cur, ""), changes)
	off, next := 0, 0

	for i := 0; i < len(cur); {
		if next < len(changes) && changes[next].Line == i {
			off += len(changes[next].Text)
			i += changes[next].OldLines
			next++

			continue
		}

		l := cur[i]
		end := off + len(strings.TrimSuffix(l, "\n"))

		if off+len(l) > len(out) || out[off:off+len(l)] != l || (off > 0 && out[off-1] != '\n') || (end < len(out) && out[end] != '\n') {
			return i, false
		}

		off += len(l)
		i++
	}

	return 0, true
}

// An LF answer for a CRLF document merges with a user edit on another
// line without a conflict.
func TestMergeCRLFDocumentWithLFAnswer(t *testing.T) {
	baseCRLF := "SELECT a\r\nFROM t\r\nWHERE x = 1;\r\n\r\nSELECT b\r\nFROM u\r\nWHERE y = 2;\r\n"

	p, err := Build(Request{
		Doc:         baseCRLF,
		Cursor:      len(baseCRLF),
		Instruction: "change y = 2 to y = 3",
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	replyLF := "<replace_document>\nSELECT a\nFROM t\nWHERE x = 1;\n\nSELECT b\nFROM u\nWHERE y = 3;\n</replace_document>"

	rep, err := ParseReply(replyLF, p.Scopes)
	if err != nil {
		t.Fatalf("ParseReply: %v", err)
	}

	ed, ok := p.Place(rep)
	if !ok {
		t.Fatal("Place returned false")
	}

	checked := Check(p, ed, rep.Scope, nil, true)

	currentCRLF := "SELECT a, c\r\nFROM t\r\nWHERE x = 1;\r\n\r\nSELECT b\r\nFROM u\r\nWHERE y = 2;\r\n"

	merged := Merge(p.Snapshot(), p.Apply(checked.Edit), currentCRLF)
	if merged.Conflict != 0 {
		t.Fatalf("a user edit on line 0 conflicted with the answer's edit on line 6 (CRLF base, LF answer): %v: %q", merged.Conflict, merged.Conflict.Message())
	}
}
