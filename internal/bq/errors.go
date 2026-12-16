package bq

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
)

// maxErrorMessageBytes bounds QueryError.Message; a longer message is cut
// at a rune boundary and ends in "…".
const maxErrorMessageBytes = 8 << 10

// maxJoinedErrors is how many distinct messages of a job's error list
// QueryError.Message joins.
const maxJoinedErrors = 5

// maxWarningMessages bounds the diagnostic messages WarningMessages returns.
const maxWarningMessages = 32

// QueryError is an error BigQuery reported for a query: an HTTP error of
// jobs.query or jobs.getQueryResults, or a finished job's errors. It
// matches ErrQueryFailed with errors.Is.
type QueryError struct {
	Status  int    // HTTP status; 0 for a finished job's error result
	Reason  string // invalidQuery, accessDenied, notFound, ...
	Message string // the server's message (at most maxErrorMessageBytes)
}

func (e *QueryError) Error() string { return "bq: query failed: " + e.Message }

// Is reports ErrQueryFailed as a match.
func (e *QueryError) Is(target error) bool { return target == ErrQueryFailed }

// IsForbidden reports whether err wraps an HTTP 403 error from the Google API
// (for example lacking bigquery.jobs.listAll on a project).
func IsForbidden(err error) bool {
	var g *googleapi.Error

	return errors.As(err, &g) && g.Code == http.StatusForbidden
}

// JobError is the QueryError of a finished job's error result (nil for
// nil).
func JobError(e *bigquery.ErrorProto) error {
	if e == nil {
		return nil
	}

	return &QueryError{Reason: e.Reason, Message: truncateMessage(e.Message)}
}

// queryErrorOf converts a *googleapi.Error in err's chain to a
// *QueryError; ok is false for any other error.
func queryErrorOf(err error) (qe *QueryError, ok bool) {
	var g *googleapi.Error
	if !errors.As(err, &g) {
		return nil, false
	}

	qe = &QueryError{Status: g.Code, Message: g.Message}

	for _, it := range g.Errors {
		if qe.Reason == "" {
			qe.Reason = it.Reason
		}

		if qe.Message == "" {
			qe.Message = it.Message
		}
	}

	if qe.Message == "" {
		qe.Message = strings.TrimSpace(g.Body)
	}

	if qe.Message == "" {
		qe.Message = http.StatusText(g.Code)
	}

	qe.Message = truncateMessage(qe.Message)

	return qe, true
}

// queryErrorFromProtos is the QueryError of a job's error list: the first
// reason given, and up to maxJoinedErrors distinct messages joined by
// "; ". nil when the list holds no non-nil entry.
func queryErrorFromProtos(errs []*bigquery.ErrorProto) error {
	if !slices.ContainsFunc(errs, func(e *bigquery.ErrorProto) bool { return e != nil }) {
		return nil
	}

	qe := &QueryError{}
	msgs := make([]string, 0, min(len(errs), maxJoinedErrors))

	for _, e := range errs {
		if e == nil {
			continue
		}

		if qe.Reason == "" {
			qe.Reason = e.Reason
		}

		if len(msgs) < maxJoinedErrors && e.Message != "" && !slices.Contains(msgs, e.Message) {
			msgs = append(msgs, e.Message)
		}
	}

	qe.Message = truncateMessage(strings.Join(msgs, "; "))

	return qe
}

// WarningMessages extracts bounded, distinct diagnostic strings from a
// successful job's warning list (QueryResult.Warnings).
func WarningMessages(errs []*bigquery.ErrorProto) []string {
	var msgs []string

	for _, e := range errs {
		if e == nil {
			continue
		}

		msg := strings.TrimSpace(e.Message)
		if msg == "" {
			msg = strings.TrimSpace(e.Reason)
		}

		if msg == "" {
			continue
		}

		msg = truncateMessage(msg)
		if !slices.Contains(msgs, msg) {
			msgs = append(msgs, msg)
			if len(msgs) >= maxWarningMessages {
				break
			}
		}
	}

	return msgs
}

// truncateMessage cuts msg to maxErrorMessageBytes at a rune boundary.
func truncateMessage(msg string) string {
	if len(msg) <= maxErrorMessageBytes {
		return msg
	}

	cut := maxErrorMessageBytes - len("…")
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}

	return msg[:cut] + "…"
}
