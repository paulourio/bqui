package acp

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/paulourio/bqui/internal/fakeacp"
)

func TestReproSupervisorStopWhenIdleKillsConcurrentOpen(t *testing.T) {
	f := newFake(t, fakeacp.Script{
		SessionCaps: []string{"delete"},
	})
	sup := NewSupervisor(SupervisorConfig{
		Command:     f.cmd,
		IdleTimeout: StopWhenIdle, // used when [ui.compose] keep_warm = "0s"
	})
	defer sup.Stop()

	for round := range 50 {
		s1, err := sup.Open(t.Context(), SessionParams{Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("round %d initial Open: %v", round, err)
		}

		var (
			wg   sync.WaitGroup
			s2   *Session
			err2 error
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			s1.Close(t.Context())
		}()

		go func() {
			defer wg.Done()

			s2, err2 = sup.Open(t.Context(), SessionParams{Cwd: t.TempDir()})
		}()

		wg.Wait()

		if err2 != nil {
			t.Fatalf("RACE REPRODUCED on round %d: concurrent Open failed while previous session closed: %v", round, err2)
		}

		// Give any racing checkIdle goroutine a moment, then verify s2 is actually usable!
		_, promptErr := s2.Prompt(t.Context(), []ContentBlock{Text("hi")}, PromptOptions{Total: 2 * time.Second})
		s2.Close(t.Context())

		if promptErr != nil {
			t.Fatalf("RACE REPRODUCED on round %d: Open returned session whose Agent was killed by checkIdle: %v", round, promptErr)
		}
	}
}

func TestReproSupervisorStopLeaksProcessOnCancelledOpen(t *testing.T) {
	f := newFake(t, fakeacp.Script{
		HangNewSession: true,
	})
	sup := NewSupervisor(SupervisorConfig{
		Command:      f.cmd,
		StartTimeout: 5 * time.Second,
		IdleTimeout:  10 * time.Minute,
	})

	defer func() {
		sup.mu.Lock()
		a := sup.agent
		sup.mu.Unlock()

		if a != nil {
			a.Close()
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	openDone := make(chan error, 1)

	go func() {
		_, err := sup.Open(ctx, SessionParams{Cwd: t.TempDir()})
		openDone <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for sup.Pid() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	pid := sup.Pid()
	if pid == 0 {
		t.Fatal("agent did not start in time")
	}

	cancel()
	<-openDone

	sup2 := NewSupervisor(SupervisorConfig{
		Command:      f.cmd,
		StartTimeout: 5 * time.Second,
		IdleTimeout:  10 * time.Minute,
	})

	defer func() {
		sup2.mu.Lock()
		a := sup2.agent
		sup2.mu.Unlock()

		if a != nil {
			a.Close()
		}
	}()

	ctx2, cancel2 := context.WithCancel(t.Context())
	done2 := make(chan error, 1)

	go func() {
		_, err := sup2.Open(ctx2, SessionParams{Cwd: t.TempDir()})
		done2 <- err
	}()

	// Call Stop() while Start() is spawning/initializing the child process.
	time.Sleep(2 * time.Millisecond)
	sup2.Stop()

	gotDone2 := false
	deadline = time.Now().Add(3 * time.Second)
	for !gotDone2 && sup2.Pid() == 0 && time.Now().Before(deadline) {
		select {
		case <-done2:
			gotDone2 = true
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}

	cancel2()

	if !gotDone2 {
		select {
		case <-done2:
		case <-time.After(2 * time.Second):
			t.Fatal("Open did not return after cancel2")
		}
	}

	if leakedPid := sup2.Pid(); leakedPid != 0 {
		t.Fatalf("LEAK REPRODUCED: sup2.Stop() already returned and Open() was cancelled, yet agent PID %d is STILL RUNNING in sup2!", leakedPid)
	}
}

func TestReproSupervisorCancelledColdOpenNeverArmsIdle(t *testing.T) {
	f := newFake(t, fakeacp.Script{
		HangNewSession: true,
	})
	sup := NewSupervisor(SupervisorConfig{
		Command:      f.cmd,
		StartTimeout: 5 * time.Second,
		IdleTimeout:  40 * time.Millisecond,
	})
	defer sup.Stop()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		_, err := sup.Open(ctx, SessionParams{Cwd: t.TempDir()})
		done <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for sup.Pid() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if sup.Pid() == 0 {
		t.Fatal("agent did not start")
	}

	cancel()
	<-done

	time.Sleep(300 * time.Millisecond)

	if pid := sup.Pid(); pid != 0 {
		t.Fatalf("IDLE LEAK REPRODUCED: agent PID %d is still alive 300ms after cancelled cold Open (IdleTimeout=40ms; armIdle was never armed)", pid)
	}
}
