package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/netbound"
)

// Problem is an error explained for people: a short title, the details,
// and what to do about it.
type Problem struct {
	Title  string
	Detail string
	Hint   string
	// Warning marks problems that are not failures (shown in orange).
	Warning bool
	// Pos is the "at [L:C]" position in the SQL that ran; zero when the
	// message has none.
	Pos SQLPos
	// Object is the table (or, with Table "", the dataset) the error
	// names; zero when it names none.
	Object bq.TableRef
}

// SQLPos is a position BigQuery reports in the SQL it ran: a 1-based line
// and a 1-based GoogleSQL column (one per code point, 8-wide tab stops).
type SQLPos struct{ Line, Column int }

var (
	// requestPrefix is Go's `Get "https://…": ` URL noise.
	requestPrefix = regexp.MustCompile(`(?:Get|Post|Put|Patch|Delete) "https?://[^"]*": `)
	// googleapiPrefix is `googleapi: Error 403: `.
	googleapiPrefix = regexp.MustCompile(`googleapi: Error (\d+): `)
	// atPos is BigQuery's "at [2:7]" error position.
	atPos = regexp.MustCompile(`\bat \[(\d+):(\d+)\]`)
	// namedObject is the object an access or lookup error names, in legacy
	// form ("Table p:d.t", "Dataset p:d").
	namedObject = regexp.MustCompile(`(?:Access Denied|Not found): (Table|View|Dataset|Model|Routine|Function) ([\w.\-:]+)`)
)

const (
	permissionHint = "Ask for access, or pick another billing project in the status bar."
	jobsHint       = "Choose a billing project you can run queries in from the billing project menu in the status bar."
)

// filePermissionHint is the hint for a file the app may not read or
// write.
const filePermissionHint = "Check the file's and its folder's permissions in Finder (Get Info)."

// retriesHint is the way out once the project list's retries gave up.
const retriesHint = "Choose Refresh Project List in the billing project menu to try again, or Enter Project ID…"

const proxyHint = "Check the proxy setting (HTTPS_PROXY) or the network, then try again."

const signInHint = "In Terminal, run:  gcloud auth application-default login\nThen try again. bqui uses Application Default Credentials, or the gcloud CLI if it is installed."

// previewWait is PreviewQueryTimeout in words, such as "10 seconds".
var previewWait = strconv.Itoa(int(PreviewQueryTimeout.Seconds())) + " seconds"

// Explain describes an error for the UI.
func Explain(err error) Problem {
	if err == nil {
		return Problem{}
	}

	if re, ok := errors.AsType[*RetriesError](err); ok {
		p := Explain(re.Last)
		gaveUp := GaveUpText(re.Tries)
		p.Detail = strings.ToUpper(gaveUp[:1]) + gaveUp[1:] + ": " + p.Detail
		p.Hint = retriesHint

		return p
	}

	if ce, ok := errors.AsType[*netbound.ConnectTimeoutError](err); ok {
		return Problem{
			Title:  "The proxy did not answer",
			Detail: "The proxy at " + ce.Proxy + " did not open a connection to " + ce.Target + " within " + ce.Limit.String() + ".",
			Hint:   proxyHint,
		}
	}

	msg := err.Error()
	lower := strings.ToLower(msg)

	switch {
	case errors.Is(err, ErrPreviewTimeout):
		return Problem{
			Title:   "The view's query took more than " + previewWait,
			Detail:  "Previewing a view runs its query. It was still running after " + previewWait + ", so the job was cancelled.",
			Hint:    "Query the view yourself (with filters) to wait longer.",
			Warning: true,
		}
	case errors.Is(err, ErrPreviewFilter):
		return Problem{
			Title:  "The view's tables need a partition filter",
			Detail: strings.TrimPrefix(msg, ErrPreviewFilter.Error()+": "),
			Hint:   "Query the view yourself, with a filter on its partition column.",
		}
	case strings.Contains(lower, "could not find default credentials") ||
		strings.Contains(lower, "gcloud") && strings.Contains(lower, "executable file not found"):
		return Problem{
			Title:  "Not signed in to Google Cloud",
			Detail: "No Application Default Credentials were found, and the gcloud CLI is not installed or not on the PATH.",
			Hint:   signInHint,
		}
	case strings.Contains(lower, "invalid_grant") || strings.Contains(lower, "reauthentication") || strings.Contains(lower, "token has been expired"):
		return Problem{Title: "Google Cloud sign-in expired", Detail: clean(msg), Hint: signInHint}
	}

	if qe, ok := errors.AsType[*bq.QueryError](err); ok {
		return explainQuery(qe)
	}

	// Local file errors and timeouts come before the text matches below,
	// which are for BigQuery's messages: "permission denied" from the
	// file system is not a billing project problem. Only a path error is
	// a file's: EPERM from a connect (a firewall or content filter) or a
	// missing executable is not.
	fileErr := fileCause(err)

	switch {
	case errors.Is(fileErr, fs.ErrPermission):
		return Problem{Title: "Permission denied", Detail: clean(msg), Hint: filePermissionHint}
	case errors.Is(fileErr, fs.ErrNotExist):
		return Problem{Title: "File not found", Detail: clean(msg)}
	case errors.Is(err, context.DeadlineExceeded):
		return Problem{Title: "Timed out", Detail: clean(msg)}
	}

	switch {
	case strings.Contains(lower, "jobs.create") || strings.Contains(lower, "billing"):
		return Problem{Title: "Can't run jobs in this project", Detail: clean(msg), Hint: jobsHint}
	case strings.Contains(lower, "error 403") || strings.Contains(lower, "access denied") || strings.Contains(lower, "permission"):
		return Problem{Title: "Permission denied", Detail: clean(msg), Hint: permissionHint}
	case errors.Is(err, bq.ErrQueryFailed):
		return Problem{Title: "Query failed", Detail: clean(msg)}
	}

	return Problem{Title: GenericProblemTitle, Detail: clean(msg)}
}

// fileCause is the cause of a file operation's error (a path or a rename
// error) in err's chain, nil when there is none.
func fileCause(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err
	}

	if le, ok := errors.AsType[*os.LinkError](err); ok {
		return le.Err
	}

	return nil
}

// GenericProblemTitle titles an error Explain does not recognise.
const GenericProblemTitle = "Something went wrong"

// Summary is one line for the problem: its title, or its detail when the
// title is the generic one.
func (p Problem) Summary() string {
	if p.Title == GenericProblemTitle && p.Detail != "" {
		return p.Detail
	}

	return p.Title
}

// ExplainFailure explains err as the failure of what ("Export failed",
// "Run Again"; "" for none). err keeps its type, so wrapped BigQuery
// errors are recognised. A recognised error's title gets the context
// ("Run Again: Permission denied"); an unrecognised one keeps the generic
// title and its detail reads "what: err", so its Summary is the
// "what: err" line. A nil err gives Problem{Title: what}.
func ExplainFailure(what string, err error) Problem {
	if err == nil {
		return Problem{Title: what}
	}

	p := Explain(err)
	if what == "" {
		return p
	}

	if p.Title == GenericProblemTitle {
		p.Detail = what + ": " + p.Detail
	} else {
		p.Title = what + ": " + p.Title
	}

	return p
}

// queryTitles titles BigQuery's error reasons (other than the ones
// explainQuery handles itself), with an optional hint.
var queryTitles = map[string]Problem{
	"notFound":                 {Title: "Not found", Hint: "Check the name, and that the query runs in the data's location."},
	"duplicate":                {Title: "Already exists"},
	"bytesBilledLimitExceeded": {Title: "Over the bytes-billed limit", Hint: bytesLimitHint},
	"quotaExceeded":            {Title: "Quota exceeded"},
	"rateLimitExceeded":        {Title: "Too many requests", Hint: "Wait a moment and run it again."},
	"resourcesExceeded":        {Title: "Query used too many resources"},
	"responseTooLarge":         {Title: "Result too large", Hint: "Write the result to a table."},
	"timeout":                  {Title: "Query timed out"},
	"stopped":                  {Title: "Query stopped"},
	"backendError":             internalProblem,
	"internalError":            internalProblem,
	"jobBackendError":          internalProblem,
	"jobInternalError":         internalProblem,
	"invalid":                  {Title: "Invalid request"},
	"badRequest":               {Title: "Invalid request"},
}

var internalProblem = Problem{Title: "BigQuery internal error", Hint: "Try again in a moment."}

const bytesLimitHint = "Raise [cost] max_bytes_billed (in Settings, .bqlang/config.toml or a -- bqlang: directive), or make the query read less."

// explainQuery titles an error BigQuery reported for a query by its
// reason, keeps the server's message as the detail, and pulls out the
// position and the object the message names.
func explainQuery(qe *bq.QueryError) Problem {
	p := problemOfQuery(qe)
	p.Detail = qe.Message
	p.Pos = lastPos(qe.Message)
	p.Object = namedObjectOf(qe.Message)

	return p
}

func problemOfQuery(qe *bq.QueryError) Problem {
	lower := strings.ToLower(qe.Message)

	switch {
	case qe.Status == 401 || qe.Reason == "authError":
		return Problem{Title: "Google Cloud sign-in expired", Hint: signInHint}
	case qe.Reason == "accessDenied" && strings.Contains(lower, "jobs.create") || qe.Reason == "billingNotEnabled":
		return Problem{Title: "Can't run jobs in this project", Hint: jobsHint}
	case qe.Reason == "accessDenied":
		return Problem{Title: "Permission denied", Hint: permissionHint}
	case qe.Reason == "invalidQuery" && strings.HasPrefix(qe.Message, "Syntax error"):
		return Problem{Title: "Syntax error"}
	case qe.Reason == "invalidQuery":
		return Problem{Title: "Invalid query"}
	case strings.Contains(lower, "exceeded limit for bytes billed"):
		return queryTitles["bytesBilledLimitExceeded"]
	case qe.Status >= 500:
		return internalProblem
	}

	if p, ok := queryTitles[qe.Reason]; ok {
		return p
	}

	return Problem{Title: "Query failed"}
}

// lastPos is the last "at [L:C]" in msg (with views involved, the outer
// position comes last); zero when there is none.
func lastPos(msg string) SQLPos {
	m := atPos.FindAllStringSubmatch(msg, -1)
	if len(m) == 0 {
		return SQLPos{}
	}

	line, err1 := strconv.Atoi(m[len(m)-1][1])
	col, err2 := strconv.Atoi(m[len(m)-1][2])

	if err1 != nil || err2 != nil || line < 1 || col < 1 {
		return SQLPos{}
	}

	return SQLPos{Line: line, Column: col}
}

// namedObjectOf is the table or dataset an "Access Denied: Table p:d.t"
// or "Not found: Dataset p:d" message names.
func namedObjectOf(msg string) bq.TableRef {
	m := namedObject.FindStringSubmatch(msg)
	if m == nil {
		return bq.TableRef{}
	}

	name := strings.TrimRight(m[2], ":.")

	if m[1] == "Dataset" {
		ds, err := bq.ParseDatasetRef(name, "")
		if err != nil {
			return bq.TableRef{}
		}

		return bq.TableRef{Project: ds.Project, Dataset: ds.Dataset}
	}

	ref, err := bq.ParseTableRef(name, "")
	if err != nil {
		return bq.TableRef{}
	}

	return ref
}

// clean strips package prefixes, request URLs and API boilerplate.
func clean(msg string) string {
	msg = requestPrefix.ReplaceAllString(msg, "")
	msg = googleapiPrefix.ReplaceAllString(msg, "")

	for _, p := range []string{"bq: query failed: ", "bq: list projects: ", "bq: token: ", "bq: ", "app: "} {
		msg = strings.ReplaceAll(msg, p, "")
	}

	// Drop trailing ", accessDenied"-style reason codes.
	if i := strings.LastIndex(msg, ", "); i > 0 && !strings.ContainsAny(msg[i+2:], " .") {
		msg = msg[:i]
	}

	return strings.TrimSpace(msg)
}
