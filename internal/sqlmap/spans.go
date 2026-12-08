package sqlmap

import (
	"cmp"
	"slices"
	"unicode/utf8"
)

// finish prunes and orders one stage's boxes: a box inside another box
// of the stage goes (the console boxes SUM(word_count), not word_count
// inside it), duplicates go, the rest is sorted by start and cut at
// MaxBoxesPerStage, and UTF-16 offsets are filled in.
func (d *Doc) finish(boxes []Box) StageBoxes {
	boxes = slices.DeleteFunc(boxes, func(b Box) bool { return !d.onRunes(b) })

	slices.SortStableFunc(boxes, func(a, b Box) int {
		if c := cmp.Compare(a.Start, b.Start); c != 0 {
			return c
		}

		if c := cmp.Compare(b.End, a.End); c != 0 { // the larger first
			return c
		}

		return cmp.Compare(b.Kind, a.Kind) // outer clause (e.g. Filter) before inner Column
	})

	out := boxes[:0]

	// Sorted by start, a box lies inside an earlier one exactly when it
	// ends no later than the furthest end so far.
	var reach int32 = -1

	for _, b := range boxes {
		if b.End <= reach {
			continue
		}

		reach = b.End
		out = append(out, b)
	}

	var sb StageBoxes

	if len(out) > MaxBoxesPerStage {
		sb.More = len(out) - MaxBoxesPerStage
		out = out[:MaxBoxesPerStage]
	}

	d.utf16(out)
	sb.Boxes = slices.Clone(out)

	return sb
}

// onRunes reports a box inside the text whose ends sit on rune
// boundaries.
func (d *Doc) onRunes(b Box) bool {
	n := int32(len(d.SQL)) //nolint:gosec // under MaxSQLBytes

	if b.Start < 0 || b.End > n || b.Start >= b.End {
		return false
	}

	return (b.Start == n || utf8.RuneStart(d.SQL[b.Start])) && (b.End == n || utf8.RuneStart(d.SQL[b.End]))
}

// utf16 fills Start16 and End16 of boxes sorted by Start, in one pass
// over the text: every rune counts as its UTF-16 length, an invalid byte
// as one unit.
func (d *Doc) utf16(boxes []Box) {
	type mark struct {
		at  int32
		dst *int32
	}

	marks := make([]mark, 0, 2*len(boxes))
	for i := range boxes {
		marks = append(marks, mark{boxes[i].Start, &boxes[i].Start16}, mark{boxes[i].End, &boxes[i].End16})
	}

	slices.SortFunc(marks, func(a, b mark) int { return cmp.Compare(a.at, b.at) })

	var units int32

	i := 0

	for _, m := range marks {
		for int32(i) < m.at {
			r, size := utf8.DecodeRuneInString(d.SQL[i:])
			i += size

			if r >= 0x10000 {
				units += 2
			} else {
				units++
			}
		}

		*m.dst = units
	}
}
