package app

import (
	"context"
	"slices"

	bigquery "google.golang.org/api/bigquery/v2"

	"github.com/paulourio/bqui/internal/bq"
)

// A long script adds child jobs for minutes (a 150-iteration loop makes
// some 300, about 3 a second; live check 2026-12-06), so listing all of
// them again on every refresh would take longer than the refresh itself.
// A script runs its statements one after another: once a child job is
// finished, every older child is too. So a refresh reads the listing,
// newest first, only down to the newest child the previous listing knew
// as finished, and keeps the older ones from it.

// finishedState reports a statement that no longer changes.
func finishedState(state string) bool {
	switch state {
	case StatementDone, StatementFailed, StatementCancelled:
		return true
	}

	return false
}

// RefreshScript lists parent's statements again: incrementally on prev,
// a listing of the same parent, else in full (LoadScript).
func RefreshScript(ctx context.Context, be JobsBackend, prev Script, parent bq.JobRef, final bool, total int64) (Script, error) {
	if prev.Parent != parent || len(prev.Statements) == 0 {
		return LoadScript(ctx, be, parent, final, total)
	}

	known := make(map[string]int, len(prev.Statements)) // finished job → index in prev
	for i, st := range prev.Statements {
		if finishedState(st.State) {
			known[st.Ref.JobID] = i
		}
	}

	var (
		newer []Statement // newest first
		stop  = -1        // the newest known finished child, in prev
	)

	cut, err := eachChild(ctx, be, parent, func(c *bigquery.JobListJobs) bool {
		st := StatementFromList(c)
		if i, ok := known[st.Ref.JobID]; ok {
			stop = i

			return true
		}

		newer = append(newer, st)

		return false
	})
	if err != nil {
		return Script{}, err
	}

	if stop < 0 { // nothing known was reached: the listing is whole
		s := Script{Parent: parent, Total: total, Final: final, Cut: cut, Statements: newer}
		slices.Reverse(s.Statements)
		numberStatements(&s)

		return s, nil
	}

	slices.Reverse(newer)

	// The kept statements keep their numbers; the new ones follow them
	// (the parent's child count, read when the listing started, may lag
	// behind it, so it is not used to number past a cut).
	next := prev.Statements[stop].Number + 1
	for i := range newer {
		newer[i].Number = next + i
	}

	s := Script{Parent: parent, Total: total, Final: final, Cut: prev.Cut}
	s.Statements = append(slices.Clone(prev.Statements[:stop+1]), newer...)

	if over := len(s.Statements) - MaxChildJobs; over > 0 {
		s.Statements, s.Cut = s.Statements[over:], true
	}

	return s, nil
}

// numberStatements numbers a whole listing's statements in execution
// order: from 1, or from the end of the total when the oldest were cut
// (a total that lags behind the listing gives no better start than 1).
func numberStatements(s *Script) {
	first := 1
	if n := int64(len(s.Statements)); s.Cut && s.Total > n {
		first = int(s.Total-n) + 1
	}

	for i := range s.Statements {
		s.Statements[i].Number = first + i
	}
}
