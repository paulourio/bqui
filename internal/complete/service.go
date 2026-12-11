// Package complete coordinates AI inline completions across the app's editors.
package complete

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"time"

	"github.com/paulourio/bqui/internal/kiroapi"
)

// Service owns the login, the last twenty answers and the retry policy for one launch.
type Service struct {
	slot    chan struct{}
	load    func(context.Context) (kiroapi.Token, error)
	send    func(context.Context, kiroapi.Token, kiroapi.Request) ([]kiroapi.Suggestion, error)
	token   kiroapi.Token
	cache   []entry
	blocked string
	backoff time.Duration
	retryAt time.Time
}

type entry struct {
	key    [4][sha256.Size]byte
	answer []kiroapi.Suggestion
}

// Result is the outcome of one completion request.
type Result struct {
	// Suggestions are the service's suggestions, none when it had
	// nothing or the request failed.
	Suggestions []kiroapi.Suggestion
	// Problem says why a request failed, for the status bar: "" after an
	// answer, an empty answer or a cancel.
	Problem string
	// Blocked is set when Problem disables the provider for this launch.
	Blocked bool
}

// New uses the login and completion endpoint configured by Kiro.
func New() *Service {
	return &Service{
		slot: make(chan struct{}, 1),
		load: func(ctx context.Context) (kiroapi.Token, error) {
			sources, err := kiroapi.DefaultSources()
			if err != nil {
				return kiroapi.Token{}, err
			}
			return kiroapi.LoadToken(ctx, sources)
		},
		send: kiroapi.NewClient().Complete,
	}
}

// Complete waits for the previous request to release the client or for ctx
// to expire. A failure that disables the provider for this launch is
// Blocked; any other failure says what went wrong in Problem, for an
// explicit request's status bar line.
func (s *Service) Complete(ctx context.Context, req kiroapi.Request, explicit bool) Result {
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-ctx.Done():
		return Result{}
	}
	if ctx.Err() != nil {
		return Result{}
	}

	if s.blocked != "" {
		return Result{Problem: s.blocked, Blocked: true}
	}
	key := requestKey(req)
	for _, e := range s.cache {
		if e.key == key {
			return Result{Suggestions: e.answer}
		}
	}
	if !explicit && time.Now().Before(s.retryAt) {
		return Result{}
	}

	start := time.Now()
	answer, err := s.request(ctx, req)
	if errors.Is(ctx.Err(), context.Canceled) {
		return Result{}
	}
	if err != nil {
		problem := ""
		switch {
		case kiroapi.IsKind(err, kiroapi.KindAuth):
			s.blocked = "Kiro login rejected"
		case kiroapi.IsKind(err, kiroapi.KindQuota):
			s.blocked = "Kiro completion quota used up for this month"
		case kiroapi.IsKind(err, kiroapi.KindProtocol):
			s.blocked = "Kiro completion API changed"
		case kiroapi.IsKind(err, kiroapi.KindServer), kiroapi.IsKind(err, kiroapi.KindThrottled), errors.Is(err, context.DeadlineExceeded):
			s.backoff = min(time.Minute, max(time.Second, 2*s.backoff))
			s.retryAt = time.Now().Add(s.backoff)
		}
		if s.blocked == "" {
			problem = failureText(err)
		}
		// A provider error message may quote the request: log its kind only.
		kind, status := 0, 0
		if e, ok := errors.AsType[*kiroapi.Error](err); ok {
			kind, status = int(e.Kind), e.Status
		}
		slog.Info("AI completion failed", "kind", kind, "status", status, "elapsed", time.Since(start).Round(time.Millisecond),
			"problem", cmp.Or(s.blocked, problem))
		if s.blocked != "" {
			return Result{Problem: s.blocked, Blocked: true}
		}
		return Result{Problem: problem}
	}
	s.backoff, s.retryAt = 0, time.Time{}
	if len(s.cache) == 20 {
		s.cache = s.cache[1:]
	}
	s.cache = append(s.cache, entry{key, answer})
	return Result{Suggestions: answer}
}

// failureText names a failure that leaves the provider on.
func failureText(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "Kiro had no suggestion within " + kiroapi.DefaultTimeout.String()
	case kiroapi.IsKind(err, kiroapi.KindThrottled):
		return "Kiro is throttling completions; try again shortly"
	case kiroapi.IsKind(err, kiroapi.KindTooLarge):
		return "Kiro's suggestion was too long"
	case kiroapi.IsKind(err, kiroapi.KindClient):
		return "Kiro rejected the request"
	default:
		return "Kiro's completion service failed"
	}
}

func (s *Service) request(ctx context.Context, req kiroapi.Request) ([]kiroapi.Suggestion, error) {
	for attempt := 0; ; attempt++ {
		if !s.token.Usable(time.Now(), 5*time.Minute) {
			tok, err := s.load(ctx)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			switch {
			case errors.Is(err, kiroapi.ErrNoLogin):
				s.blocked = "Sign in to Kiro to use AI completion"
			case err != nil:
				s.blocked = "Could not read Kiro login"
			case !tok.Usable(time.Now(), 0):
				s.blocked = "Kiro login expired: run kiro-cli login"
			}
			if s.blocked != "" {
				return nil, errors.New(s.blocked)
			}
			s.token = tok
		}
		answer, err := s.send(ctx, s.token, req)
		if !kiroapi.IsKind(err, kiroapi.KindAuth) || attempt == 1 || ctx.Err() != nil {
			return answer, err
		}
		s.token = kiroapi.Token{}
	}
}

func requestKey(r kiroapi.Request) [4][sha256.Size]byte {
	return [4][sha256.Size]byte{
		sha256.Sum256([]byte(r.Before)), sha256.Sum256([]byte(r.After)),
		sha256.Sum256([]byte(r.Tables)), sha256.Sum256([]byte(r.Filename)),
	}
}
