package ui

import "strconv"

// stagesNote is the Execution graph's note when its layout left stages
// out: "Showing 2,000 of 2,345 stages". Empty when nothing was left out.
func stagesNote(shown, dropped int) string {
	if dropped <= 0 {
		return ""
	}

	return "Showing " + groupedInt(shown) + " of " + groupedInt(shown+dropped) + " stages"
}

// groupedInt formats n with thousands separators: 2345 → "2,345".
func groupedInt(n int) string {
	s := strconv.Itoa(n)

	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}

	return s
}
