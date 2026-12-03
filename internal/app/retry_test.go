package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/bq"
	"github.com/paulourio/bqui/internal/netbound"
)

// msPolicy is a 3-try policy in milliseconds, for tests.
func msPolicy(first time.Duration) RetryPolicy {
	return RetryPolicy{Tries: 3, First: first, Factor: 2, Max: 4 * first, Timeout: time.Second}
}

var errFlaky = &googleapi.Error{Code: http.StatusServiceUnavailable, Message: "backend unavailable"}

// flaky fails its first fails calls with err, then succeeds.
type flaky struct {
	fails int
	err   error
	calls atomic.Int32
}

func (f *flaky) try(context.Context) error {
	if int(f.calls.Add(1)) <= f.fails {
		return f.err
	}

	return nil
}

// states renders reports as "run n" and "wait n".
type states []string

func (s *states) report(st RetryState) {
	switch {
	case st.Running:
		*s = append(*s, fmt.Sprintf("run %d/%d", st.Try, st.Tries))
	case st.Waiting:
		*s = append(*s, fmt.Sprintf("wait %d/%d", st.Try, st.Tries))
	default:
		*s = append(*s, fmt.Sprintf("other %+v", st))
	}
}

func TestRetryWaits(t *testing.T) {
	p := RetryPolicy{First: 5 * time.Second, Factor: 3, Max: time.Minute}

	var got []time.Duration
	for n := 1; n <= 5; n++ {
		got = append(got, p.Wait(n))
	}

	want := []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second, time.Minute, time.Minute}
	if !slices.Equal(got, want) {
		t.Errorf("waits %v, want %v", got, want)
	}

	if w := ProjectListRetry.Wait(1000); w != ProjectListRetry.Max {
		t.Errorf("wait after 1000 failures %s, want the cap %s", w, ProjectListRetry.Max)
	}
}

// TestRetrySucceedsJustUnderCap is the control for the cap: a call that
// fails one try fewer than the cap succeeds.
func TestRetrySucceedsJustUnderCap(t *testing.T) {
	f := &flaky{fails: 2, err: errFlaky}

	var got states

	if err := Retry(t.Context(), msPolicy(time.Millisecond), nil, f.try, got.report); err != nil {
		t.Fatalf("Retry: %v", err)
	}

	if n := f.calls.Load(); n != 3 {
		t.Errorf("%d calls, want 3", n)
	}

	if want := (states{"run 1/3", "wait 1/3", "run 2/3", "wait 2/3", "run 3/3"}); !slices.Equal(got, want) {
		t.Errorf("reports %v, want %v", got, want)
	}
}

func TestRetryGivesUpAtCap(t *testing.T) {
	f := &flaky{fails: 1 << 30, err: errFlaky}

	err := Retry(t.Context(), msPolicy(time.Millisecond), nil, f.try, func(RetryState) {})

	re, ok := errors.AsType[*RetriesError](err)
	if !ok || re.Tries != 3 {
		t.Fatalf("Retry: %v, want a RetriesError after 3 tries", err)
	}

	if n := f.calls.Load(); n != 3 {
		t.Errorf("%d calls, want 3", n)
	}

	if !strings.Contains(err.Error(), "gave up after 3 tries") || !errors.Is(err, errFlaky) {
		t.Errorf("error %q does not name the cap or keep the last failure", err)
	}
}

func TestRetryNotRetryable(t *testing.T) {
	denied := &googleapi.Error{Code: http.StatusForbidden, Message: "denied"}
	f := &flaky{fails: 1 << 30, err: denied}

	err := Retry(t.Context(), msPolicy(time.Millisecond), nil, f.try, func(RetryState) {})
	if !errors.Is(err, denied) {
		t.Fatalf("Retry: %v, want the 403", err)
	}

	if _, ok := errors.AsType[*RetriesError](err); ok {
		t.Errorf("a 403 gave up as if retried: %v", err)
	}

	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
}

// TestRetryTryTimeout: each try ends at the policy's timeout.
func TestRetryTryTimeout(t *testing.T) {
	p := RetryPolicy{Tries: 2, First: time.Millisecond, Factor: 1, Max: time.Millisecond, Timeout: 30 * time.Millisecond}
	start := time.Now()

	err := Retry(t.Context(), p, nil, func(ctx context.Context) error {
		<-ctx.Done()

		return ctx.Err()
	}, func(RetryState) {})

	if _, ok := errors.AsType[*RetriesError](err); !ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Retry: %v, want a RetriesError wrapping the deadline", err)
	}

	if took := time.Since(start); took > time.Second {
		t.Errorf("two 30ms tries took %s", took)
	}
}

// TestRetryJustUnderTimeout is the control for the per-try timeout: a
// try that ends well inside it succeeds on the first try.
func TestRetryJustUnderTimeout(t *testing.T) {
	p := RetryPolicy{Tries: 2, First: time.Millisecond, Factor: 1, Max: time.Millisecond, Timeout: 200 * time.Millisecond}

	var calls atomic.Int32

	err := Retry(t.Context(), p, nil, func(ctx context.Context) error {
		calls.Add(1)

		select {
		case <-time.After(20 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, func(RetryState) {})
	if err != nil || calls.Load() != 1 {
		t.Fatalf("Retry: %v after %d calls, want nil after 1", err, calls.Load())
	}
}

// TestRetryPolicyRefused: Retry refuses a policy it cannot honour, before
// any try; WithDefaults fills the fields that are not set.
func TestRetryPolicyRefused(t *testing.T) {
	good := msPolicy(time.Millisecond)

	for _, tc := range []struct {
		name string
		edit func(*RetryPolicy)
	}{
		{"no timeout", func(p *RetryPolicy) { p.Timeout = 0 }},
		{"negative timeout", func(p *RetryPolicy) { p.Timeout = -time.Second }},
		{"no tries", func(p *RetryPolicy) { p.Tries = 0 }},
		{"negative wait", func(p *RetryPolicy) { p.First = -time.Second }},
		{"max under first", func(p *RetryPolicy) { p.Max = p.First / 2 }},
	} {
		p := good
		tc.edit(&p)

		f := &flaky{err: errFlaky}

		err := Retry(t.Context(), p, nil, f.try, func(RetryState) {})
		if !errors.Is(err, ErrRetryPolicy) || f.calls.Load() != 0 {
			t.Errorf("%s: %v after %d calls, want ErrRetryPolicy before any", tc.name, err, f.calls.Load())
		}

		if err := Retry(t.Context(), p.WithDefaults(good), nil, f.try, func(RetryState) {}); err != nil && tc.name != "max under first" {
			t.Errorf("%s: with defaults: %v", tc.name, err)
		}
	}

	if got := (RetryPolicy{Tries: 2}).WithDefaults(ProjectListRetry); got != (RetryPolicy{
		Tries: 2, First: ProjectListRetry.First, Factor: ProjectListRetry.Factor,
		Max: ProjectListRetry.Max, Timeout: ProjectListRetry.Timeout,
	}) {
		t.Errorf("WithDefaults = %+v", got)
	}

	if err := Retry(t.Context(), good, nil, (&flaky{}).try, func(RetryState) {}); err != nil {
		t.Errorf("the valid policy (control): %v", err)
	}
}

func TestRetryCancelDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := &flaky{fails: 1 << 30, err: errFlaky}
	start := time.Now()

	err := Retry(ctx, msPolicy(10*time.Second), nil, f.try, func(st RetryState) {
		if st.Waiting {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Retry: %v, want context.Canceled", err)
	}

	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("a cancelled wait returned after %s", took)
	}

	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
}

func TestRetryStopDuringWait(t *testing.T) {
	stop := make(chan struct{})
	f := &flaky{fails: 1 << 30, err: errFlaky}

	err := Retry(t.Context(), msPolicy(10*time.Second), stop, f.try, func(st RetryState) {
		if st.Waiting {
			close(stop)
		}
	})
	if !errors.Is(err, errFlaky) {
		t.Fatalf("Retry: %v, want the last try's error", err)
	}

	if _, ok := errors.AsType[*RetriesError](err); ok {
		t.Errorf("a stopped retry gave up as if at the cap: %v", err)
	}

	if n := f.calls.Load(); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
}

// TestRetryStopLetsTryFinish: stopping during a try lets it finish; a
// failing try then is not retried.
func TestRetryStopLetsTryFinish(t *testing.T) {
	for _, fails := range []int{0, 1} {
		stop := make(chan struct{})
		f := &flaky{fails: fails, err: errFlaky}

		err := Retry(t.Context(), msPolicy(time.Millisecond), stop, func(ctx context.Context) error {
			close(stop)

			return f.try(ctx)
		}, func(RetryState) {})

		if fails == 0 && err != nil {
			t.Errorf("a try that succeeded after stop: %v", err)
		}

		if fails == 1 && !errors.Is(err, errFlaky) {
			t.Errorf("a try that failed after stop: %v, want its error", err)
		}

		if n := f.calls.Load(); n != 1 {
			t.Errorf("fails %d: %d calls, want 1", fails, n)
		}
	}
}

// tlsHandshakeTimeout is the error a real transport gives when a server
// accepts and never speaks TLS.
func tlsHandshakeTimeout(t *testing.T) error {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		c, acceptErr := ln.Accept()
		if acceptErr == nil {
			defer c.Close()
			_, _ = io.Copy(io.Discard, c)
		}
	}()

	tr := &http.Transport{TLSHandshakeTimeout: 50 * time.Millisecond}
	defer tr.CloseIdleConnections()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+ln.Addr().String(), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	res, err := (&http.Client{Transport: tr}).Do(req)
	if err == nil {
		res.Body.Close()
		t.Fatal("a silent server answered")
	}

	if !strings.Contains(err.Error(), "TLS handshake timeout") {
		t.Fatalf("error %v, want a TLS handshake timeout", err)
	}

	return err
}

func TestRetryable(t *testing.T) {
	timeoutURL := &url.Error{Op: "Get", URL: "https://x", Err: &netbound.ConnectTimeoutError{Limit: time.Second}}

	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"deadline", fmt.Errorf("bq: list projects: %w", context.DeadlineExceeded), true},
		{"canceled", fmt.Errorf("bq: list projects: %w", context.Canceled), false},
		{"url timeout", fmt.Errorf("bq: %w", timeoutURL), true},
		{"TLS handshake timeout", tlsHandshakeTimeout(t), true},
		{"CONNECT timeout", &netbound.ConnectTimeoutError{Limit: time.Second}, true},
		{"reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true},
		{"refused", fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true},
		{"unexpected EOF", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), true},
		{"DNS", &net.DNSError{Err: "no such host", Name: "bigquery.googleapis.com"}, true},
		{"503", fmt.Errorf("bq: %w", &googleapi.Error{Code: 503}), true},
		{"429", &googleapi.Error{Code: 429}, true},
		{"403", &googleapi.Error{Code: 403}, false},
		{"404", &googleapi.Error{Code: 404}, false},
		{"no credentials", errors.New("google: could not find default credentials"), false},
		{"nil", nil, false},
		// Real errors from a transport.
		{"real refused (control)", realRefused(t, false), true},
		{"real proxy refused", realRefused(t, true), true},
		{"real untrusted certificate", realUntrusted(t, false), false},
		{"real untrusted certificate behind a proxy", realUntrusted(t, true), false},
		{"real TLS version alert", realVersionAlert(t), false},
		{"real proxy 407", realProxyAuth(t), false},
	} {
		if got := Retryable(tc.err); got != tc.want {
			t.Errorf("%s: Retryable(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

// projectsServer answers projects.list with statuses in turn (the last
// one from then on); 0 blocks until the request ends.
func projectsServer(t *testing.T, statuses ...int) (*bq.Client, *atomic.Int32) {
	t.Helper()

	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		status := statuses[min(n, len(statuses))-1]

		switch status {
		case 0:
			<-r.Context().Done()

			return
		case http.StatusOK:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"projects":[{"id":"a","projectReference":{"projectId":"a"}},{"id":"b","projectReference":{"projectId":"b"}}]}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"code":`+strconv.Itoa(status)+`,"message":"try later"}}`)
		}
	}))
	t.Cleanup(srv.Close)

	c, err := bq.New(t.Context(), bq.Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/bigquery/v2/"),
			option.WithHTTPClient(srv.Client()),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	return c, &calls
}

// TestRetryListProjectsHTTP retries the real BigQuery client against a
// server: transient answers are retried up to the cap, and a server that
// never answers fails each try at its timeout.
func TestRetryListProjectsHTTP(t *testing.T) {
	list := func(c *bq.Client, n *int) func(context.Context) error {
		return func(ctx context.Context) error {
			ps, err := c.ListProjects(ctx)
			*n = len(ps)

			return err
		}
	}

	t.Run("under cap", func(t *testing.T) {
		c, calls := projectsServer(t, 503, 503, 200)

		var n int
		if err := Retry(t.Context(), msPolicy(time.Millisecond), nil, list(c, &n), func(RetryState) {}); err != nil || n != 2 {
			t.Fatalf("Retry: %d projects, %v; want 2, nil", n, err)
		}

		if got := calls.Load(); got != 3 {
			t.Errorf("%d requests, want 3", got)
		}
	})

	t.Run("at cap", func(t *testing.T) {
		c, calls := projectsServer(t, 503)

		var n int

		err := Retry(t.Context(), msPolicy(time.Millisecond), nil, list(c, &n), func(RetryState) {})
		if _, ok := errors.AsType[*RetriesError](err); !ok {
			t.Fatalf("Retry: %v, want a RetriesError", err)
		}

		if got := calls.Load(); got != 3 {
			t.Errorf("%d requests, want 3", got)
		}
	})

	t.Run("no answer", func(t *testing.T) {
		c, calls := projectsServer(t, 0)
		p := RetryPolicy{Tries: 2, First: time.Millisecond, Factor: 1, Max: time.Millisecond, Timeout: 50 * time.Millisecond}

		var n int

		err := Retry(t.Context(), p, nil, list(c, &n), func(RetryState) {})
		if _, ok := errors.AsType[*RetriesError](err); !ok || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Retry: %v, want a RetriesError wrapping the deadline", err)
		}

		if got := calls.Load(); got != 2 {
			t.Errorf("%d requests, want 2", got)
		}
	})
}

func TestExplainRetries(t *testing.T) {
	err := fmt.Errorf("bq: list projects: %w", &RetriesError{Tries: 4, Last: &googleapi.Error{Code: 503, Message: "backend unavailable"}})

	p := Explain(err)
	if !strings.HasPrefix(p.Detail, "Gave up after 4 tries: ") || !strings.Contains(p.Detail, "backend unavailable") {
		t.Errorf("detail %q does not name the cap and the last failure", p.Detail)
	}

	if !strings.Contains(p.Hint, "Refresh Project List") {
		t.Errorf("hint %q does not name Refresh Project List", p.Hint)
	}
}

func TestExplainConnectTimeout(t *testing.T) {
	err := &url.Error{Op: "Get", URL: "https://bigquery.googleapis.com/x", Err: &netbound.ConnectTimeoutError{
		Proxy: "10.0.0.1:8080", Target: "bigquery.googleapis.com:443", Limit: 15 * time.Second,
	}}

	p := Explain(fmt.Errorf("bq: list projects: %w", err))
	if p.Title != "The proxy did not answer" {
		t.Errorf("title %q", p.Title)
	}

	for _, want := range []string{"10.0.0.1:8080", "bigquery.googleapis.com:443", "15s"} {
		if !strings.Contains(p.Detail, want) {
			t.Errorf("detail %q does not name %s", p.Detail, want)
		}
	}

	if !strings.Contains(p.Hint, "HTTPS_PROXY") {
		t.Errorf("hint %q", p.Hint)
	}
}
