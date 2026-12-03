package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"google.golang.org/api/googleapi"
)

// RetryPolicy bounds a retried call.
type RetryPolicy struct {
	Tries   int           // total tries, the cap: at least 1
	First   time.Duration // wait before the second try: not negative
	Factor  int           // each later wait is Factor times the last (below 1 counts as 1)
	Max     time.Duration // longest wait: at least First
	Timeout time.Duration // each try: positive
}

// ErrRetryPolicy reports a RetryPolicy that Retry refuses.
var ErrRetryPolicy = errors.New("invalid retry policy")

// The launch project list's retry policy. These are defaults chosen for
// the corporate-proxy case, not measured optima: change them here.
//   - projectListTries tries in all, so a failure the network recovers
//     from within about a minute still fills the billing menu;
//   - waits of 5 s, 15 s and 45 s between them (first wait, times 3);
//   - projectListTryTimeout per try, above netbound's 15 s CONNECT limit
//     and the 10 s TLS handshake limit, so those fail a try on their own.
//
// The worst case is 4 × 30 s + 65 s of waits, about 3 minutes.
const (
	projectListTries      = 4
	projectListFirstWait  = 5 * time.Second
	projectListWaitFactor = 3
	projectListMaxWait    = time.Minute
	projectListTryTimeout = 30 * time.Second
)

// ProjectListRetry is how the launch project list is retried.
var ProjectListRetry = RetryPolicy{
	Tries:   projectListTries,
	First:   projectListFirstWait,
	Factor:  projectListWaitFactor,
	Max:     projectListMaxWait,
	Timeout: projectListTryTimeout,
}

// WithDefaults fills each field of p that is zero or negative from d.
func (p RetryPolicy) WithDefaults(d RetryPolicy) RetryPolicy {
	if p.Tries <= 0 {
		p.Tries = d.Tries
	}

	if p.First <= 0 {
		p.First = d.First
	}

	if p.Factor <= 0 {
		p.Factor = d.Factor
	}

	if p.Max <= 0 {
		p.Max = d.Max
	}

	if p.Timeout <= 0 {
		p.Timeout = d.Timeout
	}

	return p
}

// validate names what makes p unusable, wrapping ErrRetryPolicy.
func (p RetryPolicy) validate() error {
	switch {
	case p.Tries < 1:
		return fmt.Errorf("%w: %d tries, want at least 1", ErrRetryPolicy, p.Tries)
	case p.Timeout <= 0:
		return fmt.Errorf("%w: try timeout %s, want a positive one", ErrRetryPolicy, p.Timeout)
	case p.First < 0 || p.Max < p.First:
		return fmt.Errorf("%w: waits from %s to at most %s", ErrRetryPolicy, p.First, p.Max)
	}

	return nil
}

// Wait is how long to wait after the failed-th failed try: First, then
// Factor times the last wait, at most Max.
func (p RetryPolicy) Wait(failed int) time.Duration {
	w := p.First
	factor := int64(max(p.Factor, 1))

	for range failed - 1 {
		if w >= p.Max || int64(w) > int64(p.Max)/factor { // also keeps w from overflowing
			return p.Max
		}

		w = time.Duration(int64(w) * factor)
	}

	return min(w, p.Max)
}

// RetryState is where a retried call stands.
type RetryState struct {
	Try, Tries int   // the try running or last run (1-based), and the cap
	Running    bool  // a try is running
	Waiting    bool  // waiting before try Try+1
	Err        error // the last failure; a *RetriesError once the cap is hit
}

// RetriesError reports that every try up to the cap failed.
type RetriesError struct {
	Tries int
	Last  error
}

func (e *RetriesError) Error() string {
	return GaveUpText(e.Tries) + ": " + e.Last.Error()
}

func (e *RetriesError) Unwrap() error { return e.Last }

// GaveUpText is "gave up after n tries".
func GaveUpText(n int) string {
	if n == 1 {
		return "gave up after 1 try"
	}

	return "gave up after " + strconv.Itoa(n) + " tries"
}

// Retryable reports whether err may pass on a later try: a per-try
// timeout, a network fault, or a transient server answer (429, 5xx).
// Cancellation, other client errors (4xx), TLS failures no retry fixes
// (permanentTLS) and everything else, missing credentials among them,
// are final.
func Retryable(err error) bool {
	switch {
	case err == nil, errors.Is(err, context.Canceled), permanentTLS(err):
		return false
	case errors.Is(err, context.DeadlineExceeded):
		return true
	}

	if ge, ok := errors.AsType[*googleapi.Error](err); ok {
		return ge.Code == http.StatusTooManyRequests || ge.Code >= http.StatusInternalServerError
	}

	if ne, ok := errors.AsType[net.Error](err); ok && ne.Timeout() {
		return true
	}

	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}

	_, ok := errors.AsType[*net.DNSError](err)

	return ok
}

// permanentTLS reports a TLS failure that trying again does not fix, with
// the server or through a proxy: a certificate the Mac does not trust (a
// TLS-intercepting proxy whose root is not installed, say), or an alert
// the far end sent, such as a protocol version it refuses.
func permanentTLS(err error) bool {
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return true
	}

	if _, ok := errors.AsType[tls.AlertError](err); ok {
		return true
	}

	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return true
	}

	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return true
	}

	if _, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		return true
	}

	// crypto/tls reports a received alert as an OpError "remote error",
	// which may sit under another OpError ("proxyconnect").
	for e := err; e != nil; e = errors.Unwrap(e) {
		if oe, ok := e.(*net.OpError); ok && oe.Op == "remote error" { //nolint:errorlint // walks every link, not only the first OpError
			return true
		}
	}

	return false
}

// Retry runs try, each time under p.Timeout, until it succeeds, fails
// with an error that is not Retryable, or has run p.Tries times; then it
// returns nil, that error, or a *RetriesError. It waits p.Wait between
// tries. When ctx ends it returns at once with ctx's error. Closing stop
// (nil: never) ends a wait, returning the last try's error, but lets a
// running try finish; a try that then fails is not retried.
//
// report runs on the calling goroutine each time a try starts and each
// time a wait starts; the outcome is the return value. A policy without
// a positive timeout, a try, or sensible waits is refused with an error
// wrapping ErrRetryPolicy, before any try.
func Retry(ctx context.Context, p RetryPolicy, stop <-chan struct{}, try func(context.Context) error, report func(RetryState)) error {
	if err := p.validate(); err != nil {
		return err
	}

	tries := p.Tries

	var last error

	for n := 1; ; n++ {
		report(RetryState{Try: n, Tries: tries, Running: true, Err: last})

		err := runTry(ctx, p.Timeout, try)
		if err == nil {
			return nil
		}

		switch {
		case ctx.Err() != nil, !Retryable(err), stopped(stop):
			return err
		case n >= tries:
			return &RetriesError{Tries: tries, Last: err}
		}

		last = err
		report(RetryState{Try: n, Tries: tries, Waiting: true, Err: err})

		t := time.NewTimer(p.Wait(n))

		select {
		case <-ctx.Done():
			t.Stop()

			return ctx.Err()
		case <-stop:
			t.Stop()

			return err
		case <-t.C:
		}
	}
}

func runTry(ctx context.Context, timeout time.Duration, try func(context.Context) error) error {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return try(tctx)
}

func stopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}
