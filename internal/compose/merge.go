package compose

import "strings"

// Change is one piece of the AI's answer placed in the current text:
// current lines [Line, Line+OldLines) become Text. The lines are 0-based
// and counted in the text the editor holds now, before any change of the
// list is made; changes are in order and do not overlap.
type Change struct {
	Line     int `json:"line"`
	OldLines int `json:"oldLines"`
	// Old is the current text the change removes, for the review's red
	// lines and for Discard.
	Old string `json:"old"`
	// Text replaces Old. A change after a last line without a line break
	// starts with one.
	Text string `json:"text"`
}

// ConflictKind says why part of the answer could not be merged.
type ConflictKind int

// Conflict kinds.
const (
	// ConflictEdited: the user changed lines the answer changes too.
	ConflictEdited ConflictKind = iota + 1
	// ConflictDeleted: the user deleted all the lines the answer changes.
	ConflictDeleted
)

// Message is the box's text for the conflict.
func (k ConflictKind) Message() string {
	if k == ConflictDeleted {
		return "The selected text was deleted"
	}

	return "The selection changed while waiting"
}

// Merged is the result of merging an answer with the user's edits.
type Merged struct {
	// Changes are the parts of the answer that apply cleanly.
	Changes []Change
	// Conflict is set when some part did not merge; Forced then holds the
	// changes that "Apply anyway" makes, which replace the user's
	// overlapping edits with the answer.
	Conflict ConflictKind
	Forced   []Change
}

// Merge applies the AI's answer, made against base (the snapshot at Send),
// to current (the text now), keeping the user's edits since Send. The
// answer and the user's edits are each a line diff against base; AI hunks
// that touch no user hunk are moved to where their lines now are. Hunks
// that overlap, or insert at the same line, are a conflict.
func Merge(base, answer, current string) Merged {
	bRaw, aRaw, cRaw := splitLines(base), splitLines(answer), splitLines(current)
	b, a, c := normLines(bRaw), normLines(aRaw), normLines(cRaw)
	ai, user := diffLines(b, a), diffLines(b, c)
	eol := detectEOL(current, base)

	var out Merged

	for _, g := range cluster(ai, user) {
		region, ok := g.place(user, b, a, c, cRaw, eol)
		if !ok {
			continue // the current text already reads as the answer
		}

		if !g.conflict {
			out.Changes = append(out.Changes, region)
			out.Forced = append(out.Forced, region)

			continue
		}

		if out.Conflict != ConflictEdited {
			out.Conflict = g.kind(user, c)
		}

		out.Forced = append(out.Forced, region)
	}

	if out.Conflict == 0 {
		out.Forced = nil
	}

	return out
}

// group is a run of AI hunks, with the user hunks they overlap.
type group struct {
	a0, a1   int // base lines the group spans
	ai       []hunk
	users    []int // indexes into the user hunks
	conflict bool
}

// overlaps reports whether two hunks of the same base touch: their line
// ranges intersect, one inserts strictly inside the other, or both insert
// at the same line. An insertion at the first line of the other hunk goes
// before it and does not touch it.
func overlaps(x, y hunk) bool {
	switch {
	case x.A0 == x.A1 && y.A0 == y.A1:
		return x.A0 == y.A0
	case x.A0 == x.A1:
		return y.A0 < x.A0 && x.A0 < y.A1
	case y.A0 == y.A1:
		return x.A0 < y.A0 && y.A0 < x.A1
	default:
		return x.A0 < y.A1 && y.A0 < x.A1
	}
}

// cluster groups each AI hunk with the user hunks it overlaps, joining AI
// hunks that share a user hunk.
func cluster(ai, user []hunk) []group {
	var out []group

	for _, h := range ai {
		var us []int

		for i, u := range user {
			if overlaps(h, u) {
				us = append(us, i)
			}
		}

		if n := len(out); n > 0 && len(us) > 0 && len(out[n-1].users) > 0 &&
			out[n-1].users[len(out[n-1].users)-1] >= us[0] {
			g := &out[n-1]
			g.ai = append(g.ai, h)
			g.a1 = max(g.a1, h.A1)

			for _, i := range us {
				if i > g.users[len(g.users)-1] {
					g.users = append(g.users, i)
				}
			}

			continue
		}

		out = append(out, group{a0: h.A0, a1: h.A1, ai: []hunk{h}, users: us, conflict: len(us) > 0})
	}

	for i := range out {
		g := &out[i]
		for _, u := range g.users {
			g.a0 = min(g.a0, user[u].A0)
			g.a1 = max(g.a1, user[u].A1)
		}
	}

	return out
}

// toCurrent maps a base line that no user hunk touches to the current
// text, shifting it by the lines the user added or removed before it,
// including lines inserted just before it.
func toCurrent(user []hunk, line int) int {
	shift := 0

	for _, u := range user {
		if u.A1 > line {
			break
		}

		shift += (u.B1 - u.B0) - (u.A1 - u.A0)
	}

	return line + shift
}

// place renders the group as one change of the current text: the group's
// base lines as they are now, replaced by the answer's version of them.
// ok is false for a group whose answer equals the current text.
func (g group) place(user []hunk, b, a, c, cRaw []string, eol string) (Change, bool) {
	// The group's lines in the current text. Base lines before the first
	// and after the last overlapped user hunk are unchanged by the user.
	c0 := toCurrent(user, g.a0)
	c1 := c0 + (g.a1 - g.a0)

	if len(g.users) > 0 {
		first, last := user[g.users[0]], user[g.users[len(g.users)-1]]
		c0 = first.B0 - (first.A0 - g.a0)
		c1 = last.B1 + (g.a1 - last.A1)
	}

	// The answer's lines for the base span: base lines outside the AI
	// hunks, and the hunks' own lines inside them.
	var text strings.Builder

	line := g.a0
	for _, h := range g.ai {
		for ; line < h.A0; line++ {
			text.WriteString(b[line])
		}

		for _, l := range a[h.B0:h.B1] {
			text.WriteString(l)
		}

		line = h.A1
	}

	for ; line < g.a1; line++ {
		text.WriteString(b[line])
	}

	normOld := strings.Join(c[c0:c1], "")
	if normOld == text.String() {
		return Change{}, false
	}

	old := strings.Join(cRaw[c0:c1], "")

	outText := text.String()
	if eol == "\r\n" {
		outText = strings.ReplaceAll(outText, "\n", "\r\n")
	}

	// The lines next to the change keep their own lines: text added after
	// a last line without a line break starts with one, and text that ends
	// without one before more lines gets one.
	if outText != "" {
		if c0 == len(c) && c0 > 0 && !strings.HasSuffix(c[c0-1], "\n") {
			outText = eol + outText
		}

		if c1 < len(c) && !strings.HasSuffix(outText, "\n") {
			outText += eol
		}
	}

	return Change{Line: c0, OldLines: c1 - c0, Old: old, Text: outText}, true
}

func normLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		if strings.ContainsRune(l, '\r') {
			l = strings.ReplaceAll(l, "\r\n", "\n")
			l = strings.ReplaceAll(l, "\r", "\n")
		}

		out[i] = l
	}

	return out
}

func detectEOL(current, base string) string {
	for _, s := range []string{current, base} {
		if strings.Contains(s, "\r\n") {
			return "\r\n"
		}

		if strings.ContainsRune(s, '\n') {
			return "\n"
		}
	}

	return "\n"
}

// kind tells an edit conflict from a deletion of the whole target: the
// user removed every base line the group's answer changes and wrote
// nothing in their place.
func (g group) kind(user []hunk, c []string) ConflictKind {
	for _, u := range g.users {
		if user[u].B1 > user[u].B0 && strings.TrimSpace(strings.Join(c[user[u].B0:user[u].B1], "")) != "" {
			return ConflictEdited
		}
	}

	for _, h := range g.ai {
		covered := false

		for _, u := range g.users {
			if user[u].A0 <= h.A0 && h.A1 <= user[u].A1 {
				covered = true
			}
		}

		if !covered {
			return ConflictEdited
		}
	}

	return ConflictDeleted
}

// Apply makes the changes to text, which must be the current text they
// were computed against.
func Apply(text string, changes []Change) string {
	lines := splitLines(text)

	var b strings.Builder

	line := 0
	for _, ch := range changes {
		for ; line < ch.Line; line++ {
			b.WriteString(lines[line])
		}

		b.WriteString(ch.Text)
		line = ch.Line + ch.OldLines
	}

	for ; line < len(lines); line++ {
		b.WriteString(lines[line])
	}

	return b.String()
}
