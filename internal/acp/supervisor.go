package acp

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// Supervisor defaults from docs/compose.md (Bounds).
const (
	DefaultStartTimeout  = 15 * time.Second
	DefaultIdleTimeout   = 10 * time.Minute
	DefaultMaxFailures   = 3
	DefaultFailureWindow = time.Minute
)

// StopWhenIdle is the SupervisorConfig.IdleTimeout that stops the process as
// soon as its last session closes and no turn runs.
const StopWhenIdle time.Duration = -1

// SupervisorConfig configures a Supervisor. Zero durations and counts take
// the defaults above.
type SupervisorConfig struct {
	Command Command
	Options Options
	// StartTimeout bounds starting the process plus session/new.
	StartTimeout time.Duration
	// IdleTimeout stops the process after this long with no open session
	// and no turn; StopWhenIdle stops it at once.
	IdleTimeout time.Duration
	// MaxFailures failed starts within DefaultFailureWindow make Open fail
	// with KindUnavailable until Reset.
	MaxFailures int
}

// Supervisor keeps at most one warm agent process for one profile.
type Supervisor struct {
	cfg SupervisorConfig

	startMu sync.Mutex // serializes starts

	mu       sync.Mutex
	agent    *Agent
	gen      int // bumped by Stop, so a start racing it is discarded
	failures []time.Time
	lastErr  error
	idle     *time.Timer

	// idleChecks counts checkIdle runs, which tests wait on.
	idleChecks atomic.Int64
}

// NewSupervisor returns a Supervisor; it starts nothing until Open.
func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = DefaultStartTimeout
	}

	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}

	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = DefaultMaxFailures
	}

	return &Supervisor{cfg: cfg}
}

// Open returns a new session, starting the process first when none is
// running. Start plus session/new share StartTimeout. A failed start
// counts toward MaxFailures; a cancelled ctx does not.
func (s *Supervisor) Open(ctx context.Context, p SessionParams) (*Session, error) {
	if err := s.unavailable(); err != nil {
		return nil, err
	}

	s.startMu.Lock()
	defer s.startMu.Unlock()

	sctx, cancel := context.WithTimeout(ctx, s.cfg.StartTimeout)
	defer cancel()

	a, gen, err := s.ensure(sctx)
	if err == nil {
		var sess *Session

		sess, err = a.newSession(sctx, p, true)
		if err == nil {
			return s.adopt(a, gen, sess)
		}
	}

	return nil, s.failed(ctx, a, gen, err)
}

func (s *Supervisor) ensure(ctx context.Context) (*Agent, int, error) {
	s.mu.Lock()
	a, gen := s.agent, s.gen
	if a != nil && a.Alive() {
		a.mu.Lock()
		if !a.closing {
			a.sessions++
			a.mu.Unlock()
			s.mu.Unlock()

			return a, gen, nil
		}
		a.mu.Unlock()
	}
	s.mu.Unlock()

	a, err := Start(ctx, s.cfg.Command, s.cfg.Options)
	if err != nil {
		return nil, gen, err
	}

	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		a.Close()

		return nil, gen, &Error{Kind: KindCanceled, Agent: a.name, Message: "settings changed"}
	}

	a.mu.Lock()
	a.sessions++
	a.onIdle = s.checkIdle
	a.mu.Unlock()
	s.agent = a
	s.mu.Unlock()

	return a, gen, nil
}

// adopt hands out a session unless Stop ran during the start.
func (s *Supervisor) adopt(a *Agent, gen int, sess *Session) (*Session, error) {
	s.mu.Lock()
	stale := gen != s.gen
	s.mu.Unlock()

	if stale {
		a.Close()

		return nil, &Error{Kind: KindCanceled, Agent: a.name, Message: "settings changed"}
	}

	s.armIdle()

	return sess, nil
}

// Pid is the running agent's process ID, which is also its process
// group, or 0 when none runs.
func (s *Supervisor) Pid() int {
	s.mu.Lock()
	a := s.agent
	s.mu.Unlock()

	if a == nil || !a.Alive() {
		return 0
	}

	return a.cmd.Process.Pid
}

// failed classifies a start or session/new failure and records it.
func (s *Supervisor) failed(ctx context.Context, a *Agent, gen int, err error) error {
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Kind: KindDied, Agent: s.agentName(), Err: err}
	}

	switch {
	case ctx.Err() != nil:
		e = &Error{Kind: KindCanceled, Agent: e.Agent, Err: ctx.Err()}
	case e.Kind == KindStartTimeout,
		e.Kind == KindCanceled: // the start deadline, not the caller
		e = &Error{Kind: KindStartTimeout, Agent: e.Agent, Limit: s.cfg.StartTimeout, Err: e.Err}
	}

	if a != nil {
		if e.Kind != KindCanceled && e.Kind != KindAgent && e.Kind != KindModel {
			a.Close() // a timed-out or broken start leaves no process
		} else {
			s.mu.Lock()
			stale := s.gen != gen
			if stale && s.agent == a {
				s.agent = nil
			}
			s.mu.Unlock()

			switch {
			case stale:
				a.Close()
			case s.cfg.IdleTimeout < 0:
				s.checkIdle()
			default:
				s.armIdle()
			}
		}
	}

	// The failure limit stops crash loops. A missing login or binary is
	// a state the user fixes, and the caller paces its own retries.
	if e.Kind != KindCanceled && e.Kind != KindAuth && e.Kind != KindNotFound {
		s.mu.Lock()
		s.failures = append(s.failures, time.Now())
		s.lastErr = e
		s.mu.Unlock()
	}

	return e
}

func (s *Supervisor) agentName() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.agent != nil {
		return s.agent.name
	}

	return ""
}

func (s *Supervisor) unavailable() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cut := time.Now().Add(-DefaultFailureWindow)
	recent := s.failures[:0]

	for _, t := range s.failures {
		if t.After(cut) {
			recent = append(recent, t)
		}
	}

	s.failures = recent

	if len(recent) < s.cfg.MaxFailures {
		return nil
	}

	msg := ""
	if s.lastErr != nil {
		msg = s.lastErr.Error()
	}

	return &Error{Kind: KindUnavailable, Message: msg, Err: s.lastErr}
}

// Reset clears the failure count, for Retry or a settings change.
func (s *Supervisor) Reset() {
	s.mu.Lock()
	s.failures, s.lastErr = nil, nil
	s.mu.Unlock()
}

// Stop stops the process, if any. A start in progress is discarded. The
// next Open starts a new process.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	a := s.agent
	s.agent = nil
	s.gen++

	if s.idle != nil {
		s.idle.Stop()
	}
	s.mu.Unlock()

	if a != nil {
		a.Close()
	}
}

func (s *Supervisor) armIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cfg.IdleTimeout < 0 {
		return // the agent calls checkIdle when its last session closes
	}

	if s.idle == nil {
		s.idle = time.AfterFunc(s.cfg.IdleTimeout, s.checkIdle)

		return
	}

	s.idle.Reset(s.cfg.IdleTimeout)
}

// checkIdle stops an agent unused for IdleTimeout, or re-arms for the
// time left.
func (s *Supervisor) checkIdle() {
	s.idleChecks.Add(1)
	s.mu.Lock()
	a := s.agent
	if a == nil || !a.Alive() {
		s.mu.Unlock()

		return
	}

	a.mu.Lock()
	last, idle := a.lastUse, a.active == 0 && a.sessions == 0 && !a.closing
	left := s.cfg.IdleTimeout - time.Since(last)

	if !idle || left > 0 {
		a.mu.Unlock()

		if s.idle != nil && s.cfg.IdleTimeout >= 0 {
			s.idle.Reset(max(left, time.Second))
		}

		s.mu.Unlock()

		return
	}

	a.closing = true
	s.agent = nil
	a.mu.Unlock()
	s.mu.Unlock()

	a.log.Info("acp agent idle; stopping", "agent", a.name)
	a.Close()
}
