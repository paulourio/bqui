package complete

import (
	"context"
	"strconv"
	"testing"

	"github.com/paulourio/bqui/internal/kiroapi"
)

func TestCompletionCacheAndFailures(t *testing.T) {
	var sends, loads int
	var failure error
	s := &Service{
		slot: make(chan struct{}, 1),
		load: func(context.Context) (kiroapi.Token, error) { loads++; return kiroapi.Token{Access: "synthetic"}, nil },
		send: func(_ context.Context, _ kiroapi.Token, r kiroapi.Request) ([]kiroapi.Suggestion, error) {
			sends++
			return []kiroapi.Suggestion{{Text: r.Before}}, failure
		},
	}
	ask := func(prefix string, explicit bool) string {
		t.Helper()
		got := s.Complete(t.Context(), kiroapi.Request{Before: prefix}, explicit)
		if failure == nil && (len(got.Suggestions) != 1 || got.Suggestions[0].Text != prefix) {
			t.Fatalf("answer %+v for %q", got, prefix)
		}
		if got.Blocked {
			return got.Problem
		}
		return ""
	}
	for i := range 20 {
		ask(strconv.Itoa(i), false)
	}
	ask("0", false)
	if sends != 20 || loads != 1 {
		t.Fatalf("at cache bound: %d sends, %d loads", sends, loads)
	}
	ask("20", false)
	ask("0", false)
	if sends != 22 {
		t.Fatalf("after eviction: %d sends", sends)
	}
	failure = &kiroapi.Error{Kind: kiroapi.KindServer}
	if got := s.Complete(t.Context(), kiroapi.Request{Before: "failing"}, true); got.Problem != "Kiro's completion service failed" || got.Blocked {
		t.Fatalf("server failure: %+v", got)
	}
	ask("during backoff", false)
	if sends != 23 {
		t.Fatalf("backoff sent %d requests", sends)
	}
	failure = nil
	ask("explicit", true)
	ask("automatic", false)
	if sends != 25 {
		t.Fatalf("after recovery: %d sends", sends)
	}
	failure = &kiroapi.Error{Kind: kiroapi.KindAuth}
	if reason := ask("login", true); reason != "Kiro login rejected" {
		t.Fatal(reason)
	}
	ask("disabled", true)
	if sends != 27 || loads != 2 {
		t.Fatalf("auth retry: %d sends, %d loads", sends, loads)
	}
}

func TestCompletionCancelLeavesNextRequestAvailable(t *testing.T) {
	started := make(chan struct{})
	s := &Service{slot: make(chan struct{}, 1), token: kiroapi.Token{Access: "synthetic"}}
	s.send = func(ctx context.Context, _ kiroapi.Token, req kiroapi.Request) ([]kiroapi.Suggestion, error) {
		if req.Before == "slow" {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return []kiroapi.Suggestion{{Text: "ok"}}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.Complete(ctx, kiroapi.Request{Before: "slow"}, false) }()
	<-started
	waiting, stopWaiting := context.WithCancel(t.Context())
	stopWaiting()
	if got := s.Complete(waiting, kiroapi.Request{}, true); len(got.Suggestions) != 0 || got.Problem != "" {
		t.Fatal("overlap")
	}
	cancel()
	<-done
	got := s.Complete(t.Context(), kiroapi.Request{}, false)
	if got.Problem != "" || len(got.Suggestions) != 1 || got.Suggestions[0].Text != "ok" {
		t.Fatalf("%+v", got)
	}
}
