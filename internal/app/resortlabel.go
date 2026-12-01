package app

import "strings"

// ResortLabel reads the comment line of a re-sort job's SQL: "Re-sort of
// <job id> by <column> ▲" (▼ descending). It reads at most 256 bytes;
// ok is false for any other SQL.
func ResortLabel(sql string) (label string, ok bool) {
	head := sql[:min(len(sql), 256)]

	line, _, found := strings.Cut(head, "\n")
	if !found || !strings.HasPrefix(line, resortPrefix) {
		return "", false
	}

	ref, rest, ok1 := strings.Cut(strings.TrimPrefix(line, resortPrefix), " by ")
	col, dir, ok2 := strings.Cut(rest, " ")
	jobID := ref[strings.LastIndex(ref, ".")+1:] // project IDs may hold dots; job IDs do not
	ok3 := strings.Contains(ref, ".")

	if !ok1 || !ok2 || !ok3 || jobID == "" || col == "" || (dir != "ASC" && dir != "DESC") {
		return "", false
	}

	arrow := "▲"
	if dir == "DESC" {
		arrow = "▼"
	}

	return "Re-sort of " + jobID + " by " + col + " " + arrow, true
}
