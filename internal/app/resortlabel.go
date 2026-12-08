package app

import (
	"strings"

	"github.com/paulourio/bqui/internal/store"
)

// IsResort reports whether sql is a server sort's query (ResortSQL).
func IsResort(sql string) bool {
	_, ok := ResortLabel(sql)

	return ok
}

// LatestQueryRun is the newest of runs (newest first) that is the query's
// own: a server sort's or derived-column's job is listed with the query it
// transforms, not as a run of the query itself.
func LatestQueryRun(runs []store.Run) (store.Run, bool) {
	for _, r := range runs {
		if !IsResort(r.SQL) && !IsDerive(r.SQL) {
			return r, true
		}
	}

	return store.Run{}, false
}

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
	// Column names may hold spaces; the direction is the last word.
	sp := strings.LastIndexByte(rest, ' ')
	col, dir, ok2 := rest[:max(sp, 0)], rest[sp+1:], sp > 0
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
