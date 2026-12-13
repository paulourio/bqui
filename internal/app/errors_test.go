package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/bq"
)

func TestExplain(t *testing.T) {
	noCreds := errors.New(`bq: list projects: Get "https://bigquery.googleapis.com/bigquery/v2/projects?alt=json": bq: token: adc (find default credentials: google: could not find default credentials. See https://cloud.google.com/docs/authentication/external/set-up-adc for more information) and gcloud print-access-token failed: exec: "gcloud": executable file not found in $PATH`)

	cases := []struct {
		err          error
		title, inDet string
		hint         bool
	}{
		{noCreds, "Not signed in to Google Cloud", "gcloud CLI", true},
		{fmt.Errorf("%w: Unrecognized name: x", bq.ErrQueryFailed), "Query failed", "Unrecognized name: x", false},
		{errors.New(`googleapi: Error 403: Access Denied: Project bigquery-public-data: User does not have bigquery.jobs.create permission in project bigquery-public-data., accessDenied`), "Can't run jobs in this project", "User does not have bigquery.jobs.create permission", true},
		{errors.New("googleapi: Error 403: Access Denied: Table x: denied, accessDenied"), "Permission denied", "Access Denied: Table x: denied", true},
		{errors.New("disk on fire"), "Something went wrong", "disk on fire", false},
	}

	for _, c := range cases {
		p := Explain(c.err)
		if p.Title != c.title || !strings.Contains(p.Detail, c.inDet) || (p.Hint != "") != c.hint {
			t.Errorf("Explain(%v) = %+v", c.err, p)
		}

		if strings.Contains(p.Detail, "googleapi:") || strings.Contains(p.Detail, "accessDenied") {
			t.Errorf("detail not cleaned: %q", p.Detail)
		}
	}
}

// Errors BigQuery reports for a query are titled by their reason and keep
// the server's message verbatim.
func TestExplainQueryErrors(t *testing.T) {
	cases := []struct {
		qe    bq.QueryError
		title string
		hint  bool
	}{
		{bq.QueryError{Status: 401, Message: "Request had invalid authentication credentials."}, "Google Cloud sign-in expired", true},
		{bq.QueryError{Status: 403, Reason: "authError", Message: "x"}, "Google Cloud sign-in expired", true},
		{bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: Project p: User does not have bigquery.jobs.create permission in project p."}, "Can't run jobs in this project", true},
		{bq.QueryError{Status: 403, Reason: "billingNotEnabled", Message: "Billing has not been enabled for this project."}, "Can't run jobs in this project", true},
		{bq.QueryError{Status: 403, Reason: "accessDenied", Message: "Access Denied: Table p:d.t: User does not have permission to query table p:d.t."}, "Permission denied", true},
		{bq.QueryError{Status: 400, Reason: "invalidQuery", Message: `Syntax error: Unexpected identifier "SELEC" at [2:7]`}, "Syntax error", false},
		{bq.QueryError{Status: 400, Reason: "invalidQuery", Message: "Unrecognized name: x at [1:8]"}, "Invalid query", false},
		{bq.QueryError{Status: 404, Reason: "notFound", Message: "Not found: Table p:d.t was not found in location US"}, "Not found", true},
		{bq.QueryError{Status: 409, Reason: "duplicate", Message: "Already Exists: Table p:d.t"}, "Already exists", false},
		{bq.QueryError{Status: 400, Reason: "bytesBilledLimitExceeded", Message: "Query exceeded limit for bytes billed: 1. 2 or higher required."}, "Over the bytes-billed limit", true},
		{bq.QueryError{Status: 400, Reason: "invalid", Message: "Query exceeded limit for bytes billed: 1. 2 or higher required."}, "Over the bytes-billed limit", true},
		{bq.QueryError{Status: 403, Reason: "quotaExceeded", Message: "Quota exceeded"}, "Quota exceeded", false},
		{bq.QueryError{Status: 403, Reason: "rateLimitExceeded", Message: "Exceeded rate limits"}, "Too many requests", true},
		{bq.QueryError{Status: 400, Reason: "resourcesExceeded", Message: "Resources exceeded"}, "Query used too many resources", false},
		{bq.QueryError{Status: 403, Reason: "responseTooLarge", Message: "Response too large"}, "Result too large", true},
		{bq.QueryError{Reason: "timeout", Message: "Timed out"}, "Query timed out", false},
		{bq.QueryError{Reason: "stopped", Message: "Job execution was cancelled"}, "Query stopped", false},
		{bq.QueryError{Status: 500, Reason: "backendError", Message: "Backend error"}, "BigQuery internal error", true},
		{bq.QueryError{Reason: "jobInternalError", Message: "Internal"}, "BigQuery internal error", true},
		{bq.QueryError{Status: 503, Message: "Service Unavailable"}, "BigQuery internal error", true},
		{bq.QueryError{Status: 400, Reason: "invalid", Message: "Invalid table"}, "Invalid request", false},
		{bq.QueryError{Status: 400, Reason: "badRequest", Message: "Bad"}, "Invalid request", false},
		{bq.QueryError{Status: 400, Reason: "somethingNew", Message: "Odd"}, "Query failed", false},
	}

	for _, c := range cases {
		qe := c.qe
		err := fmt.Errorf("app: run: %w", &qe)

		p := Explain(err)
		if p.Title != c.title || p.Detail != qe.Message || (p.Hint != "") != c.hint {
			t.Errorf("Explain(%+v) = %+v", qe, p)
		}
	}
}

// The googleapi-shaped error a live run used to produce (HTTP 400 of
// jobs.query) is a QueryError now; this is the case that read "Something
// went wrong" before.
func TestExplainSyntaxErrorNotGeneric(t *testing.T) {
	p := Explain(&bq.QueryError{Status: 400, Reason: "invalidQuery", Message: `Syntax error: Expected end of input but got identifier "x" at [2:7]`})
	if p.Title != "Syntax error" || strings.HasPrefix(p.Detail, "query: ") || p.Pos != (SQLPos{2, 7}) {
		t.Errorf("Explain = %+v", p)
	}
}

func TestExplainPosAndObject(t *testing.T) {
	cases := []struct {
		msg string
		pos SQLPos
		obj bq.TableRef
	}{
		{"Syntax error at [3:14]", SQLPos{3, 14}, bq.TableRef{}},
		{"In view p.d.v: Unrecognized name: a at [1:8]; at [12:3]", SQLPos{12, 3}, bq.TableRef{}},
		{"Unrecognized name: a", SQLPos{}, bq.TableRef{}},
		{"bad at [0:3]", SQLPos{}, bq.TableRef{}},
		{"Access Denied: Table p:d.t: User does not have permission to query table p:d.t, or perhaps it does not exist.", SQLPos{}, bq.TableRef{Project: "p", Dataset: "d", Table: "t"}},
		{"Not found: Table my-proj:sales.orders was not found in location US", SQLPos{}, bq.TableRef{Project: "my-proj", Dataset: "sales", Table: "orders"}},
		{"Access Denied: Dataset p:d: Permission bigquery.datasets.get denied on dataset p:d (or it may not exist).", SQLPos{}, bq.TableRef{Project: "p", Dataset: "d"}},
		{"Access Denied: Table example.com:proj:d.t: denied", SQLPos{}, bq.TableRef{Project: "example.com:proj", Dataset: "d", Table: "t"}},
		{"Access Denied: Project p: User does not have bigquery.jobs.create permission in project p.", SQLPos{}, bq.TableRef{}},
		{"Not found: View p:d.v at [4:15]", SQLPos{4, 15}, bq.TableRef{Project: "p", Dataset: "d", Table: "v"}},
	}

	for _, c := range cases {
		p := Explain(&bq.QueryError{Status: 400, Reason: "invalidQuery", Message: c.msg})
		if p.Pos != c.pos || p.Object != c.obj {
			t.Errorf("%q: Pos %+v Object %+v", c.msg, p.Pos, p.Object)
		}
	}
}

// ExplainFailure keeps the error's type: a wrapped BigQuery error keeps
// its specific title, with the context in front, and an unrecognised one
// reads like the "what: err" line it replaces.
func TestExplainFailure(t *testing.T) {
	plain := errors.New("disk full")
	if got, want := ExplainFailure("Export failed", plain).Summary(),
		Explain(errors.New("Export failed: disk full")).Summary(); got != want || got != "Export failed: disk full" {
		t.Errorf("plain: Summary = %q, want %q", got, want)
	}

	syntax := fmt.Errorf("rerun: %w", &bq.QueryError{Reason: "invalidQuery", Message: "Syntax error: Unexpected end of script at [1:7]"})
	if p := ExplainFailure("Run Again", syntax); p.Title != "Run Again: Syntax error" || p.Pos != (SQLPos{Line: 1, Column: 7}) {
		t.Errorf("wrapped QueryError: %+v", p)
	}

	timeout := fmt.Errorf("preview: %w", ErrPreviewTimeout)
	if p := ExplainFailure("Preview", timeout); !p.Warning || !strings.HasPrefix(p.Title, "Preview: The view's query") {
		t.Errorf("timeout: %+v", p)
	}

	denied := errors.New("googleapi: Error 403: Access Denied: Table x: denied, accessDenied")
	if got, want := ExplainFailure("", denied), Explain(denied); got != want {
		t.Errorf("no context: %+v, want %+v", got, want)
	}

	if p := ExplainFailure("Open in Editor: no query library", nil); p != (Problem{Title: "Open in Editor: no query library"}) {
		t.Errorf("nil err: %+v", p)
	}
}

// A local file the app may not write is not a BigQuery permission
// problem: no billing project hint. A timeout says so.
func TestExplainLocalErrors(t *testing.T) {
	denied := &fs.PathError{Op: "open", Path: "/Users/x/bqlang/keybindings.json", Err: fs.ErrPermission}

	p := ExplainFailure("Could not create the keyboard shortcuts file", denied)
	if p.Title != "Could not create the keyboard shortcuts file: Permission denied" ||
		p.Hint == permissionHint || p.Hint == "" || !strings.Contains(p.Detail, "keybindings.json") {
		t.Errorf("file permission: %+v", p)
	}

	gone := &fs.PathError{Op: "open", Path: "/Users/x/q.sql", Err: fs.ErrNotExist}
	if p := Explain(gone); p.Title != "File not found" || p.Hint != "" {
		t.Errorf("missing file: %+v", p)
	}

	late := fmt.Errorf("cancel job_1: %w", context.DeadlineExceeded)
	if p := ExplainFailure("Cancel failed", late); p.Title != "Cancel failed: Timed out" || !strings.Contains(p.Detail, "cancel job_1") {
		t.Errorf("timeout: %+v", p)
	}

	// A rename is a file operation too.
	moved := &os.LinkError{Op: "rename", Old: "/a/q.sql", New: "/b/q.sql", Err: fs.ErrPermission}
	if p := Explain(moved); p.Title != "Permission denied" || p.Hint != filePermissionHint {
		t.Errorf("rename: %+v", p)
	}

	// EPERM from a connect (a firewall or content filter) and a missing
	// executable are not file problems.
	dial := &url.Error{Op: "Post", URL: "https://bigquery.googleapis.com/", Err: &net.OpError{
		Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EPERM),
	}}
	if p := ExplainFailure("Run", dial); p.Hint == filePermissionHint || p.Title == "Run: Permission denied" {
		t.Errorf("connect EPERM: %+v", p)
	}

	noCLI := &exec.Error{Name: "/opt/kiro/bin/kiro-cli", Err: fs.ErrNotExist}
	if p := Explain(noCLI); p.Title == "File not found" {
		t.Errorf("missing executable: %+v", p)
	}

	// BigQuery's own "permission" messages keep their hint.
	bqDenied := errors.New("googleapi: Error 403: Access Denied: Table x: User does not have permission, accessDenied")
	if p := Explain(bqDenied); p.Title != "Permission denied" || p.Hint != permissionHint {
		t.Errorf("BigQuery permission: %+v", p)
	}
}

// The byte-limit hint names the key bqlang reads.
func TestBytesLimitHintNamesTheKey(t *testing.T) {
	p := Explain(&bq.QueryError{
		Status: 400, Reason: "bytesBilledLimitExceeded",
		Message: "Query exceeded limit for bytes billed: 1000000. 10485760 or higher required.",
	})
	if !strings.Contains(p.Hint, "max_bytes_billed") || strings.Contains(p.Hint, "maximum_bytes_billed") {
		t.Errorf("hint %q", p.Hint)
	}

	if _, ok := bqconfig.SettingFor("cost.max_bytes_billed"); !ok {
		t.Error("bqconfig does not know cost.max_bytes_billed")
	}
}
