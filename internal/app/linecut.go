package app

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
