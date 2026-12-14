package netbound

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// proxy is how the test proxy treats a CONNECT.
type proxy struct {
	mode  proxyMode
	delay time.Duration // proxyTunnel: wait this long before answering

	connects chan string        // receives each CONNECT target
	closed   chan time.Duration // receives when a client closes, with the time since its CONNECT
}

type proxyMode int

const (
	proxyTunnel   proxyMode = iota // relay to the target
	proxySilent                    // answer 200, then never relay
	proxyNoAnswer                  // never answer the CONNECT
	proxyPartial                   // send the status line only, then nothing
)

// startProxy runs an HTTP CONNECT proxy and returns its URL.
func startProxy(t *testing.T, p *proxy) *url.URL {
	t.Helper()

	p.connects = make(chan string, 16)
	p.closed = make(chan time.Duration, 16)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			go p.serve(c)
		}
	}()

	return &url.URL{Scheme: "http", Host: ln.Addr().String()}
}

func (p *proxy) serve(c net.Conn) {
	defer c.Close()

	br := bufio.NewReader(c)

	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}

	start := time.Now()
	p.connects <- req.Host

	// drain reads until the client closes, and reports it.
	drain := func() {
		_, _ = io.Copy(io.Discard, br)
		p.closed <- time.Since(start)
	}

	switch p.mode {
	case proxyNoAnswer:
		drain()

		return
	case proxySilent:
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		drain()

		return
	case proxyPartial:
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n")
		drain()

		return
	case proxyTunnel:
	}

	time.Sleep(p.delay)

	up, err := net.Dial("tcp", req.Host)
	if err != nil {
		return
	}
	defer up.Close()

	_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")

	go func() { _, _ = io.Copy(up, br) }()

	_, _ = io.Copy(c, up)
}

// target starts a TLS server whose handler waits wait, and returns it
// with a transport that trusts it and goes through proxyURL (nil:
// direct), bounded by l.
func target(t *testing.T, wait time.Duration, proxyURL *url.URL, l Limits) (*httptest.Server, *http.Transport) {
	t.Helper()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(wait)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)

	tr := srv.Client().Transport.(*http.Transport).Clone()
	if proxyURL != nil {
		tr.Proxy = http.ProxyURL(proxyURL)
	}

	if err := Install(tr, l); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(tr.CloseIdleConnections)

	return srv, tr
}

func get(ctx context.Context, tr *http.Transport, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return nil, err
	}

	return (&http.Client{Transport: tr}).Do(req)
}

func getOK(t *testing.T, tr *http.Transport, u string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	res, err := get(ctx, tr, u)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer res.Body.Close()

	if b, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusOK || string(b) != "ok" {
		t.Fatalf("GET: %d %q", res.StatusCode, b)
	}
}

// closedWithin waits for the proxy to see its client close.
func closedWithin(t *testing.T, p *proxy, d time.Duration) {
	t.Helper()

	select {
	case <-p.closed:
	case <-time.After(d):
		t.Fatalf("the proxy saw no close within %s", d)
	}
}

// TestConnectNoAnswer: a proxy that never answers CONNECT is closed at
// the limit, and the request fails with ConnectTimeoutError naming it.
func TestConnectNoAnswer(t *testing.T) {
	p := &proxy{mode: proxyNoAnswer}
	pu := startProxy(t, p)
	srv, tr := target(t, 0, pu, Limits{Connect: 100 * time.Millisecond})

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	start := time.Now()

	res, err := get(ctx, tr, srv.URL)
	if err == nil {
		res.Body.Close()
		t.Fatal("GET succeeded through a proxy that never answers")
	}

	if took := time.Since(start); took > time.Second {
		t.Errorf("GET failed after %s, want about the 100ms limit", took)
	}

	ce, ok := errors.AsType[*ConnectTimeoutError](err)
	if !ok {
		t.Fatalf("error %v (%T) is not a ConnectTimeoutError", err, err)
	}

	if ce.Limit != 100*time.Millisecond || ce.Target != srv.Listener.Addr().String() || ce.Proxy != pu.Host {
		t.Errorf("error = %+v, want limit 100ms, target %s, proxy %s", ce, srv.Listener.Addr(), pu.Host)
	}

	if !strings.Contains(err.Error(), "100ms") {
		t.Errorf("error %q does not name the limit", err)
	}

	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("error %v is not a net.Error timeout", err)
	}

	closedWithin(t, p, time.Second)
}

// TestConnectJustUnderLimit is the control: a proxy that answers inside
// the limit works.
func TestConnectJustUnderLimit(t *testing.T) {
	p := &proxy{mode: proxyTunnel, delay: 100 * time.Millisecond}
	pu := startProxy(t, p)
	srv, tr := target(t, 0, pu, Limits{Connect: 500 * time.Millisecond})

	getOK(t, tr, srv.URL)
}

// TestConnectPartialAnswer: a proxy that starts its answer and then goes
// silent is still closed at the limit; a read alone does not end the
// CONNECT phase.
func TestConnectPartialAnswer(t *testing.T) {
	p := &proxy{mode: proxyPartial}
	pu := startProxy(t, p)
	srv, tr := target(t, 0, pu, Limits{Connect: 100 * time.Millisecond})

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	res, err := get(ctx, tr, srv.URL)
	if err == nil {
		res.Body.Close()
		t.Fatal("GET succeeded through a proxy that never finishes its answer")
	}

	if _, ok := errors.AsType[*ConnectTimeoutError](err); !ok {
		t.Fatalf("error %v (%T) is not a ConnectTimeoutError", err, err)
	}

	closedWithin(t, p, time.Second)
}

// TestTunnelOutlivesLimit is a control: the limit stops once the tunnel
// is open, so a slow server behind the proxy is not cut.
func TestTunnelOutlivesLimit(t *testing.T) {
	p := &proxy{mode: proxyTunnel}
	pu := startProxy(t, p)
	srv, tr := target(t, 400*time.Millisecond, pu, Limits{Connect: 100 * time.Millisecond})

	getOK(t, tr, srv.URL)
}

// TestSilentAfterConnect is a control: a tunnel that opens and then says
// nothing fails at the TLS handshake limit, not the CONNECT limit.
func TestSilentAfterConnect(t *testing.T) {
	p := &proxy{mode: proxySilent}
	pu := startProxy(t, p)
	srv, tr := target(t, 0, pu, Limits{Connect: 100 * time.Millisecond})
	tr.TLSHandshakeTimeout = 300 * time.Millisecond

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	res, err := get(ctx, tr, srv.URL)
	if err == nil {
		res.Body.Close()
		t.Fatal("GET succeeded through a silent tunnel")
	}

	if _, ok := errors.AsType[*ConnectTimeoutError](err); ok {
		t.Fatalf("error %v is a ConnectTimeoutError; the tunnel had opened", err)
	}

	if !strings.Contains(err.Error(), "TLS handshake timeout") {
		t.Errorf("error %v, want the TLS handshake timeout", err)
	}
}

// TestDirectUnaffected is a control: without a proxy the limit never
// applies.
func TestDirectUnaffected(t *testing.T) {
	srv, tr := target(t, 200*time.Millisecond, nil, Limits{Connect: 50 * time.Millisecond})

	getOK(t, tr, srv.URL)
}

// connectStuck starts a request through a proxy that never answers, with
// a context made by wrap, and cancels it once the proxy has the CONNECT.
func connectStuck(t *testing.T, wrap func(context.Context) context.Context) *proxy {
	t.Helper()

	p := &proxy{mode: proxyNoAnswer}
	pu := startProxy(t, p)
	srv, tr := target(t, 0, pu, Limits{Connect: 30 * time.Second})

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	done := make(chan error, 1)

	go func() {
		res, err := get(wrap(ctx), tr, srv.URL)
		if err == nil {
			res.Body.Close()
		}
		done <- err
	}()

	select {
	case <-p.connects:
	case <-time.After(2 * time.Second):
		t.Fatal("the proxy got no CONNECT")
	}

	cancel()

	if err := <-done; err == nil {
		t.Fatal("GET succeeded through a proxy that never answers")
	}

	return p
}

// TestOwnerEndsConnect: an owned request's CONNECT is closed when the
// request ends, not at the limit.
func TestOwnerEndsConnect(t *testing.T) {
	p := connectStuck(t, Owned)

	closedWithin(t, p, time.Second)
}

// TestUnownedDialOutlivesRequest documents Go's transport: without
// Owned, the dial goes on after its request has ended.
func TestUnownedDialOutlivesRequest(t *testing.T) {
	p := connectStuck(t, func(ctx context.Context) context.Context { return ctx })

	select {
	case d := <-p.closed:
		t.Fatalf("the unowned dial closed after %s; Go's transport changed", d)
	case <-time.After(300 * time.Millisecond):
	}
	// target's cleanup closes idle connections, which cancels the dial.
}

// TestOwnerEndsTCPDial: an owned request's TCP dial ends when the
// request ends.
func TestOwnerEndsTCPDial(t *testing.T) {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()

		return nil, ctx.Err()
	}}

	if err := Install(tr, Limits{Connect: time.Second}); err != nil {
		t.Fatal(err)
	}

	own, cancel := context.WithCancel(t.Context())
	// The dial context, like the transport's, keeps values but not the
	// cancellation.
	dctx := context.WithoutCancel(Owned(own))

	done := make(chan error, 1)

	go func() {
		_, err := tr.DialContext(dctx, "tcp", "192.0.2.1:443")
		done <- err
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("dial error %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the dial did not end within 1s of its owner")
	}
}

// TestInstallNeedsDialer: a transport without a DialContext or a limit
// that is not positive is refused.
func TestInstallNeedsDialer(t *testing.T) {
	if err := Install(&http.Transport{}, DefaultLimits); err == nil {
		t.Error("Install accepted a transport without DialContext")
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	if err := Install(tr, Limits{}); err == nil {
		t.Error("Install accepted a zero Connect limit")
	}
}

// TestPassthroughDropsOwner: a direct connection, which the transport
// pools, keeps no reference to the request context that dialed it once
// its first bytes are written. The control is a CONNECT, whose guard
// holds the owner until the tunnel opens.
func TestPassthroughDropsOwner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			go func() { defer c.Close(); _, _ = io.Copy(io.Discard, c) }()
		}
	}()

	tr := http.DefaultTransport.(*http.Transport).Clone()
	if err := Install(tr, Limits{Connect: time.Second}); err != nil {
		t.Fatal(err)
	}

	owner := func(first string) context.Context {
		c, err := tr.DialContext(Owned(t.Context()), "tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		if _, err := io.WriteString(c, first); err != nil {
			t.Fatal(err)
		}

		g := c.(*guard)
		g.mu.Lock()
		defer g.mu.Unlock()

		return g.owner
	}

	if o := owner("GET / HTTP/1.1\r\nHost: x\r\n\r\n"); o != nil {
		t.Error("a direct connection still holds its dialing request's context")
	}

	if o := owner("CONNECT x:443 HTTP/1.1\r\nHost: x:443\r\n\r\n"); o == nil {
		t.Error("a CONNECT in progress lost its owner (control)")
	}
}

// hookConn calls onClose on each Close before closing the connection.
type hookConn struct {
	net.Conn
	onClose func()
}

func (h *hookConn) Close() error {
	if h.onClose != nil {
		h.onClose()
	}
	return h.Conn.Close()
}

// TestGuardTimerStopsWithClose: a CONNECT write racing Close leaves no
// CONNECT timer armed, so the guard never closes the connection again
// after Close has returned.
func TestGuardTimerStopsWithClose(t *testing.T) {
	var firedAfterClose atomic.Int32

	for range 200 {
		c1, c2 := net.Pipe()
		var closed atomic.Bool
		var closeCalls atomic.Int32
		hc := &hookConn{
			Conn: c1,
			onClose: func() {
				if closed.Load() {
					firedAfterClose.Add(1)
				}
				closeCalls.Add(1)
			},
		}
		g := &guard{Conn: hc, addr: "proxy:8080", limit: 25 * time.Millisecond}

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = g.Write([]byte("CONNECT bigquery.googleapis.com:443 HTTP/1.1\r\n\r\n"))
		}()
		go func() {
			defer wg.Done()
			_ = g.Close()
			closed.Store(true)
		}()
		_ = c2.Close()
		wg.Wait()
	}

	time.Sleep(60 * time.Millisecond)
	if n := firedAfterClose.Load(); n > 0 {
		t.Errorf("guard timer fired %d times after Close returned", n)
	}
}
