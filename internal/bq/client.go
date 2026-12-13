// Package bq is bqui's BigQuery REST facade: authentication, metadata,
// query execution, and jobs. It wraps the generated BigQuery v2 client so
// bqui keeps access to every raw field the console shows (query plans,
// session info, job creation reasons).
package bq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/paulourio/bqlang/catalog"
	"golang.org/x/oauth2"
	bigquery "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// OAuth scopes bqui requests. cloud-platform covers BigQuery jobs and the
// Storage Read API.
const (
	ScopeCloudPlatform = "https://www.googleapis.com/auth/cloud-platform"
	ScopeBigQuery      = "https://www.googleapis.com/auth/bigquery"
)

const (
	tokenTimeout  = 30 * time.Second
	gcloudTimeout = 10 * time.Second
)

// ErrNoProject is returned when no billing project can be determined.
var ErrNoProject = errors.New("bq: no project set (use -project, GOOGLE_CLOUD_PROJECT, or gcloud config set project)")

// Options configures a Client.
type Options struct {
	// Project is the default billing project for jobs.
	Project string
	// Location is the default job location ("" lets BigQuery decide).
	Location string
	// TokenProvider supplies bearer tokens. Nil uses bqlang's ADC→gcloud
	// chain with ScopeCloudPlatform.
	TokenProvider catalog.TokenProvider
	// ClientOptions are appended to the REST client options (tests use
	// option.WithEndpoint, option.WithHTTPClient, option.WithoutAuthentication).
	ClientOptions []option.ClientOption
}

// Client talks to the BigQuery REST v2 API.
type Client struct {
	svc      *bigquery.Service
	raw      *http.Client // same auth as svc, for responses read as raw JSON
	project  string
	location string
	tokens   oauth2.TokenSource
}

// New creates a Client.
func New(ctx context.Context, opts Options) (*Client, error) {
	tp := opts.TokenProvider
	if tp == nil {
		tp = catalog.NewDefaultTokenProvider(ScopeCloudPlatform)
	}

	ts := TokenSource(tp)
	clientOpts := append([]option.ClientOption{option.WithTokenSource(ts)}, opts.ClientOptions...)

	// One client, its response bodies bounded (boundedTransport), serves
	// both the generated service and the raw requests.
	raw, err := newRawHTTPClient(ctx, clientOpts)
	if err != nil {
		return nil, err
	}

	raw.Transport = boundedTransport{base: raw.Transport}

	svc, err := bigquery.NewService(ctx, append(clientOpts, option.WithHTTPClient(raw))...)
	if err != nil {
		return nil, fmt.Errorf("bq: new service: %w", err)
	}

	return &Client{svc: svc, raw: raw, project: opts.Project, location: opts.Location, tokens: ts}, nil
}

// Project returns the default billing project.
func (c *Client) Project() string { return c.project }

// Location returns the default job location.
func (c *Client) Location() string { return c.location }

// Tokens returns the OAuth2 token source, for sibling clients (Storage Read API).
func (c *Client) Tokens() oauth2.TokenSource { return c.tokens }

// Service exposes the generated REST service for calls not wrapped here.
func (c *Client) Service() *bigquery.Service { return c.svc }

func (c *Client) projectOr(p string) (string, error) {
	if p != "" {
		return p, nil
	}

	if c.project != "" {
		return c.project, nil
	}

	return "", ErrNoProject
}

// TokenSource adapts a bqlang TokenProvider to oauth2. The provider caches
// tokens and owns their real expiry (ADC hands one out until 10 s before it
// expires), so every request must come back to it: reusing a token here for
// a minute sent it for up to 50 s past its expiry. Tokens are reported as
// expiring when issued, so the transports' own caches (which keep a token
// they consider valid, and a zero expiry as never expiring) ask again on
// the next request.
func TokenSource(tp catalog.TokenProvider) oauth2.TokenSource {
	return providerSource{tp: tp}
}

type providerSource struct{ tp catalog.TokenProvider }

func (s providerSource) Token() (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tokenTimeout)
	defer cancel()

	tok, err := s.tp(ctx)
	if err != nil {
		return nil, fmt.Errorf("bq: token: %w", err)
	}

	return &oauth2.Token{AccessToken: tok, TokenType: "Bearer", Expiry: time.Now()}, nil
}

// slowToken is how long a token may take before LogTokens reports it.
const slowToken = 100 * time.Millisecond

// LogTokens wraps tp to log, for verbose mode, the first token, every
// token slower than slowToken (a refresh, or the gcloud fallback) and
// every failure. Every request asks for a token, so faster cache hits
// are not logged. The token itself is never logged.
func LogTokens(tp catalog.TokenProvider, log *slog.Logger) catalog.TokenProvider {
	var calls atomic.Int64

	return func(ctx context.Context) (string, error) {
		n := calls.Add(1)
		start := time.Now()
		tok, err := tp(ctx)
		took := time.Since(start).Round(time.Millisecond)

		switch {
		case err != nil:
			log.WarnContext(ctx, "token failed", "call", n, "took", took, "err", err)
		case n == 1 || took >= slowToken:
			log.DebugContext(ctx, "token", "call", n, "took", took)
		}

		return tok, err
	}
}

// DefaultProject returns $GOOGLE_CLOUD_PROJECT, $CLOUDSDK_CORE_PROJECT, or
// the active gcloud configuration's project, in that order.
func DefaultProject(ctx context.Context) string {
	for _, env := range []string{"GOOGLE_CLOUD_PROJECT", "CLOUDSDK_CORE_PROJECT"} {
		if p := os.Getenv(env); p != "" {
			return p
		}
	}

	ctx, cancel := context.WithTimeout(ctx, gcloudTimeout)
	defer cancel()

	// A process gcloud leaves behind may hold its output open: WaitDelay
	// stops waiting for it a second after gcloud exits (or the deadline),
	// and only the head of the output is kept.
	var out headWriter

	cmd := exec.CommandContext(ctx, "gcloud", "config", "get", "project")
	cmd.Stdout, cmd.WaitDelay = &out, gcloudWaitDelay

	if err := cmd.Run(); err != nil && (!errors.Is(err, exec.ErrWaitDelay) || !cmd.ProcessState.Success()) {
		return ""
	}

	return strings.TrimSpace(string(out.buf))
}

// gcloudWaitDelay and gcloudMaxOutput bound reading gcloud's output.
const (
	gcloudWaitDelay = time.Second
	gcloudMaxOutput = 64 << 10
)

// headWriter keeps the first gcloudMaxOutput bytes written to it and
// drops the rest.
type headWriter struct{ buf []byte }

func (w *headWriter) Write(p []byte) (int, error) {
	if room := gcloudMaxOutput - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}

	return len(p), nil
}

// IsNotFound reports whether err is an HTTP 404 from the API, as returned
// by the generated client or converted to a *QueryError.
func IsNotFound(err error) bool {
	if gerr, ok := errors.AsType[*googleapi.Error](err); ok {
		return gerr.Code == http.StatusNotFound
	}

	qe, ok := errors.AsType[*QueryError](err)

	return ok && qe.Status == http.StatusNotFound
}
