// Package complete coordinates AI inline completions across the app's editors.
package complete

import (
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
	send    func(context.Context, kiroapi.Token, kiroapi.Request) (kiroapi.Suggestion, error)
	token   kiroapi.Token
	cache   []entry
	blocked string
	backoff time.Duration
	retryAt time.Time
}

type entry struct {
	key    [4][sha256.Size]byte
	answer kiroapi.Suggestion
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
// to expire. The second result describes a failure
// that disables the provider for this launch and belongs in the status bar.
func (s *Service) Complete(ctx context.Context, req kiroapi.Request, explicit bool) (kiroapi.Suggestion, string) {
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-ctx.Done():
		return kiroapi.Suggestion{}, ""
	}
	if ctx.Err() != nil {
		return kiroapi.Suggestion{}, ""
	}

	if s.blocked != "" {
		return kiroapi.Suggestion{}, s.blocked
	}
	key := requestKey(req)
	for _, e := range s.cache {
		if e.key == key {
			return e.answer, ""
		}
	}
	if !explicit && time.Now().Before(s.retryAt) {
		return kiroapi.Suggestion{}, ""
	}

	answer, err := s.request(ctx, req)
	if errors.Is(ctx.Err(), context.Canceled) {
		return kiroapi.Suggestion{}, ""
	}
	if err != nil {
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
		// A provider error message may quote the request.
		if e, ok := errors.AsType[*kiroapi.Error](err); ok {
			slog.Debug("AI completion failed", "kind", int(e.Kind), "status", e.Status)
		}
		return kiroapi.Suggestion{}, s.blocked
	}
	s.backoff, s.retryAt = 0, time.Time{}
	if len(s.cache) == 20 {
		s.cache = s.cache[1:]
	}
	s.cache = append(s.cache, entry{key, answer})
	return answer, ""
}

func (s *Service) request(ctx context.Context, req kiroapi.Request) (kiroapi.Suggestion, error) {
	for attempt := 0; ; attempt++ {
		if !s.token.Usable(time.Now(), 5*time.Minute) {
			tok, err := s.load(ctx)
			if ctx.Err() != nil {
				return kiroapi.Suggestion{}, ctx.Err()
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
				return kiroapi.Suggestion{}, errors.New(s.blocked)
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
