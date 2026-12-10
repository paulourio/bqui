// Package netbound bounds the connections bqui's HTTPS clients open.
//
// Go's transport waits up to a minute for a proxy's answer to CONNECT,
// a limit no Transport field changes, and keeps a dial going after the
// request that started it has ended, so a later request can use the
// connection. Behind a proxy that accepts and never answers, each failed
// request then leaves a connection open for a minute. Install wraps a
// transport's dialer so that:
//
//   - a proxy that does not answer CONNECT within Limits.Connect has its
//     connection closed, and the request fails with ConnectTimeoutError;
//   - a dial started for a request whose context carries Owned ends,
//     its connection closed, when that context ends while the TCP dial
//     or the CONNECT is still in progress.
//
// Only a plain-HTTP proxy (an http:// proxy URL, the usual HTTPS_PROXY
// setting) is covered. With an https:// proxy URL the transport speaks
// TLS to the proxy first and sends CONNECT inside that TLS session, so
// the guard never sees it: such a CONNECT keeps Go's minute, and only
// Owned's TCP dial bound applies.
//
// Unlike netlog, which runs only in verbose mode, this is always on.
package netbound

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Limits bounds the connections a transport opens.
type Limits struct {
	// Connect bounds a proxy's answer to CONNECT: from the CONNECT
	// request to the first bytes sent through the tunnel. Go's own
	// bound is a minute.
	Connect time.Duration
}

// DefaultConnectLimit is how long a proxy may take to answer CONNECT.
// A proxy dials the server before it answers, so the limit leaves room
// for a slow upstream dial; it is above the 10 s TLS handshake limit and
// well below a project list try (app.ProjectListRetry.Timeout, 30 s).
// Change it here.
const DefaultConnectLimit = 15 * time.Second

// DefaultLimits are the limits bqui installs at launch.
var DefaultLimits = Limits{Connect: DefaultConnectLimit}

// ConnectTimeoutError reports a proxy that did not answer CONNECT within
// Limit. It is a net.Error whose Timeout is true.
type ConnectTimeoutError struct {
	Proxy  string        // the proxy's address
	Target string        // the host:port the tunnel was asked for
	Limit  time.Duration // Limits.Connect
}

func (e *ConnectTimeoutError) Error() string {
	return fmt.Sprintf("proxy %s did not answer CONNECT %s within %s", e.Proxy, e.Target, e.Limit)
}

// Timeout reports true: the error is a time limit.
func (*ConnectTimeoutError) Timeout() bool { return true }

// Temporary reports true: a later try may get through.
func (*ConnectTimeoutError) Temporary() bool { return true }

type ownerKey struct{}

// Owned marks ctx so that a dial started for a request carrying it is
// abandoned, its connection closed, when ctx ends while the TCP dial or
// the proxy CONNECT is still in progress. A connection past those steps
// is left to the transport.
func Owned(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerKey{}, ctx)
}

// owner is the context Owned stored in ctx, or nil. A transport's dial
// context keeps the request's values, though not its cancellation.
func owner(ctx context.Context) context.Context {
	o, _ := ctx.Value(ownerKey{}).(context.Context)

	return o
}

// Install wraps t's DialContext with the limits. Call it once, before
// clients clone t: a clone made earlier keeps the old dialer.
func Install(t *http.Transport, l Limits) error {
	dial := t.DialContext
	if dial == nil {
		return errors.New("netbound: transport has no DialContext")
	}

	if l.Connect <= 0 {
		return fmt.Errorf("netbound: Connect limit must be positive, got %s", l.Connect)
	}

	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		own := owner(ctx)

		c, err := dialOwned(ctx, own, dial, network, addr)
		if err != nil {
			return nil, err
		}

		return &guard{Conn: c, addr: addr, limit: l.Connect, owner: own}, nil
	}

	return nil
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// dialOwned dials, ending the dial when own (if any) ends.
func dialOwned(ctx, own context.Context, dial dialFunc, network, addr string) (net.Conn, error) {
	if own == nil {
		return dial(ctx, network, addr)
	}

	dctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stop := context.AfterFunc(own, cancel)
	defer stop()

	return dial(dctx, network, addr)
}

// Phases of a guarded connection.
const (
	phaseNew         int32 = iota // nothing written yet
	phaseConnect                  // CONNECT sent, no answer yet
	phaseAnswered                 // the proxy's answer has started
	phasePassthrough              // tunnel open, or no CONNECT at all
)

var connectPrefix = []byte("CONNECT ")

// guard closes a connection whose proxy does not answer CONNECT in time,
// or whose owner ends during the CONNECT. The phase ends on the first
// write after the proxy's answer started (the tunnel's ClientHello), not
// on the first read, so a partial answer followed by silence stays
// inside the limit.
type guard struct {
	net.Conn

	addr  string
	limit time.Duration
	owner context.Context

	phase  atomic.Int32
	reason atomic.Pointer[error] // why the guard closed the connection

	mu        sync.Mutex
	closed    bool
	timer     *time.Timer
	stopOwner func() bool
}

func (g *guard) Write(p []byte) (int, error) {
	switch g.phase.Load() {
	case phaseNew:
		g.start(p)
	case phaseAnswered:
		g.phase.Store(phasePassthrough)
		g.stopHooks()
	}

	n, err := g.Conn.Write(p)

	return n, g.why(err)
}

func (g *guard) Read(p []byte) (int, error) {
	n, err := g.Conn.Read(p)
	if n > 0 {
		g.phase.CompareAndSwap(phaseConnect, phaseAnswered)
	}

	return n, g.why(err)
}

func (g *guard) Close() error {
	g.stopHooks()

	return g.Conn.Close()
}

// start begins the CONNECT phase when p is a CONNECT request; anything
// else passes through from now on.
func (g *guard) start(p []byte) {
	var f [][]byte
	if bytes.HasPrefix(p, connectPrefix) {
		f = bytes.Fields(p)
	}

	if len(f) < 2 {
		g.phase.Store(phasePassthrough)

		g.mu.Lock()
		g.owner = nil // keep no request context alive in a pooled connection
		g.mu.Unlock()

		return
	}

	g.phase.Store(phaseConnect)

	timeout := &ConnectTimeoutError{Proxy: g.addr, Target: string(f[1]), Limit: g.limit}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return
	}

	g.timer = time.AfterFunc(g.limit, func() { g.fail(timeout) })

	if own := g.owner; own != nil {
		g.stopOwner = context.AfterFunc(own, func() { g.fail(context.Cause(own)) })
	}
}

// fail closes the connection, keeping err as the reason its reads and
// writes give.
func (g *guard) fail(err error) {
	g.reason.CompareAndSwap(nil, &err)
	_ = g.Conn.Close()
}

func (g *guard) stopHooks() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.closed = true

	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}

	if g.stopOwner != nil {
		g.stopOwner()
		g.stopOwner = nil
	}

	g.owner = nil // keep no request context alive in a pooled connection
}

// why is err, or the reason the guard closed the connection.
func (g *guard) why(err error) error {
	if err == nil {
		return nil
	}

	if r := g.reason.Load(); r != nil {
		return *r
	}

	return err
}
