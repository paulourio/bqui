package app

// JSONLineRunes is the most characters a line of JSON shows, in the JSON
// view and in the inspector, before LineCutNote. Drawing a line lays it
// out whole, about 0.35 ms per KiB on an M4, and a pane shows dozens of
// lines at once, so longer lines are cut rather than drawn.
const JSONLineRunes = 4096

// LineCutNote is the note that follows a line cut short: "… 1 more
// character", "… 5,944 more characters". Characters are Unicode code
// points as shown.
func LineCutNote(more int64) string {
	unit := " more characters"
	if more == 1 {
		unit = " more character"
	}

	return "… " + CountInt(more) + unit
}
