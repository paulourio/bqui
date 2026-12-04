// Package netlog logs the network connections bqui opens, for verbose
// mode: when each TCP connection was dialed, how long the far end took
// to answer the first bytes sent, and connections closed without any
// reply (the stuck first connection of TLS-intercepting proxies).
//
// Nothing here runs unless Enable is called. It never logs request
// headers or bodies, so the log stays free of tokens.
package netlog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/grpclog"
)

// Enable traces the connections of http.DefaultTransport, which every
// HTTPS client in bqui clones or uses (the BigQuery REST clients and the
// OAuth token requests), and sends gRPC's own connection log (the
// Storage Read API) to log. Call it once at launch, before any client
// is created: transports cloned earlier are not traced.
func Enable(log *slog.Logger) error {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return errors.New("netlog: http.DefaultTransport is not an *http.Transport")
	}

	if err := Trace(t, log); err != nil {
		return err
	}

	grpclog.SetLoggerV2(grpcLogger{log: log})

	return nil
}

// Trace wraps t's dialer so each connection it opens is logged.
func Trace(t *http.Transport, log *slog.Logger) error {
	dial := t.DialContext
	if dial == nil {
		return errors.New("netlog: transport has no DialContext")
	}

	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		start := time.Now()
		c, err := dial(ctx, network, addr)
		took := time.Since(start).Round(time.Millisecond)

		if err != nil {
			log.WarnContext(ctx, "net: dial failed", "addr", addr, "took", took, "err", err)

			return nil, err
		}

		log.DebugContext(ctx, "net: dialed", "addr", addr, "remote", c.RemoteAddr().String(), "took", took)

		return &conn{Conn: c, log: log, addr: addr, opened: time.Now()}, nil
	}

	return nil
}

// conn records when the first bytes went out and came back. Through an
// HTTP proxy the connection starts with a CONNECT request: the proxy's
// answer is logged on its own, and the reply that counts is the one to
// the first bytes sent through the tunnel (the TLS ClientHello).
type conn struct {
	net.Conn

	log    *slog.Logger
	addr   string
	opened time.Time

	target     atomic.Pointer[string] // CONNECT target; nil for a direct connection
	tunneling  atomic.Bool            // CONNECT sent, proxy not answered yet
	firstWrite atomic.Int64           // unix nanoseconds of the first write of this phase; 0 before
	answered   atomic.Bool
	in, out    atomic.Int64

	waitMu     sync.Mutex
	waiting    *time.Timer // reports a reply still missing after NoReplyAfter
	closed     bool
	proxyState uint8 // tracks \r\n\r\n or \n\n at the end of a proxy CONNECT reply

	closeOnce sync.Once
}

// NoReplyAfter is how long a connection may wait for its first reply
// before the log says so, without waiting for the connection to close
// (a dial stuck on a proxy's CONNECT closes only at netbound's Connect
// limit or when its owned request ends).
var NoReplyAfter = 5 * time.Second

var connectPrefix = []byte("CONNECT ")

func (c *conn) Write(p []byte) (int, error) {
	if c.firstWrite.Load() == 0 && c.firstWrite.CompareAndSwap(0, time.Now().UnixNano()) {
		if c.target.Load() == nil && bytes.HasPrefix(p, connectPrefix) {
			// "CONNECT host:port HTTP/1.1"
			if f := bytes.Fields(p); len(f) > 1 {
				t := string(f[1])
				c.target.Store(&t)
				c.tunneling.Store(true)
			}
		}

		c.startWaiting()
	}

	n, err := c.Conn.Write(p)
	c.out.Add(int64(n))

	return n, err
}

func (c *conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n <= 0 {
		return n, err
	}

	c.in.Add(int64(n))

	if c.tunneling.Load() {
		if !c.consumeProxyHeader(p[:n]) {
			return n, err
		}

		c.stopWaiting()

		if c.tunneling.CompareAndSwap(true, false) {
			c.log.Debug("net: proxy answered", c.attrs("after", c.sinceFirstWrite())...)
			c.firstWrite.Store(0) // the next write opens the tunnel's own exchange
		}

		return n, err
	}

	if !c.answered.Load() {
		c.stopWaiting()
	}

	if c.answered.CompareAndSwap(false, true) {
		c.log.Debug("net: first reply", c.attrs("after", c.sinceFirstWrite())...)
	}

	return n, err
}

// consumeProxyHeader advances the proxy CONNECT header terminator detector
// over buf, reporting true once \r\n\r\n or \n\n has been seen.
func (c *conn) consumeProxyHeader(buf []byte) bool {
	c.waitMu.Lock()
	defer c.waitMu.Unlock()

	s := c.proxyState
	for _, b := range buf {
		switch b {
		case '\n':
			if s == 2 || s == 3 {
				c.proxyState = 0

				return true
			}

			s = 2
		case '\r':
			if s == 2 {
				s = 3
			} else {
				s = 1
			}
		default:
			s = 0
		}
	}

	c.proxyState = s

	return false
}

// startWaiting arms the NoReplyAfter timer unless the connection is already
// closed or answered.
func (c *conn) startWaiting() {
	c.waitMu.Lock()
	defer c.waitMu.Unlock()

	if c.closed || c.answered.Load() {
		return
	}

	if c.waiting != nil {
		c.waiting.Stop()
	}

	c.waiting = time.AfterFunc(NoReplyAfter, c.reportWaiting)
}

// reportWaiting says a reply is late; through a proxy, also whether the
// proxy or the server behind it is the one not answering.
func (c *conn) reportWaiting() {
	c.waitMu.Lock()
	closed := c.closed
	c.waitMu.Unlock()

	if closed || c.answered.Load() {
		return
	}

	args := c.attrs("waited", c.sinceFirstWrite())

	if c.target.Load() != nil {
		stage := "server reply"
		if c.tunneling.Load() {
			stage = "proxy CONNECT"
		}

		args = append(args, "stage", stage)
	}

	c.log.Warn("net: no reply yet", args...)
}

func (c *conn) stopWaiting() {
	c.waitMu.Lock()
	defer c.waitMu.Unlock()

	if c.waiting != nil {
		c.waiting.Stop()
		c.waiting = nil
	}
}

func (c *conn) Close() error {
	c.closeOnce.Do(func() {
		c.waitMu.Lock()
		c.closed = true

		if c.waiting != nil {
			c.waiting.Stop()
			c.waiting = nil
		}

		c.waitMu.Unlock()

		args := c.attrs("open", time.Since(c.opened).Round(time.Millisecond), "sent", c.out.Load(), "received", c.in.Load())

		if !c.answered.Load() && c.firstWrite.Load() != 0 {
			c.log.Warn("net: closed without a reply", append(args, "waited", c.sinceFirstWrite())...)
		} else {
			c.log.Debug("net: closed", args...)
		}
	})

	return c.Conn.Close()
}

// attrs prefixes args with the connection's address and, through a
// proxy, its target.
func (c *conn) attrs(args ...any) []any {
	out := []any{"addr", c.addr}
	if t := c.target.Load(); t != nil {
		out = append(out, "target", *t)
	}

	return append(out, args...)
}

func (c *conn) sinceFirstWrite() time.Duration {
	w := c.firstWrite.Load()
	if w == 0 {
		return time.Since(c.opened).Round(time.Millisecond)
	}

	return time.Since(time.Unix(0, w)).Round(time.Millisecond)
}

// grpcVerbosity keeps gRPC's connectivity changes (level 2) without its
// per-message traces.
const grpcVerbosity = 2

// grpcLogger sends gRPC's log to slog: info as debug records.
type grpcLogger struct{ log *slog.Logger }

func (g grpcLogger) emit(level slog.Level, msg string) {
	g.log.Log(context.Background(), level, "grpc: "+msg)
}

func (g grpcLogger) Info(args ...any)   { g.emit(slog.LevelDebug, fmt.Sprint(args...)) }
func (g grpcLogger) Infoln(args ...any) { g.emit(slog.LevelDebug, fmt.Sprint(args...)) }
func (g grpcLogger) Infof(format string, args ...any) {
	g.emit(slog.LevelDebug, fmt.Sprintf(format, args...))
}
func (g grpcLogger) Warning(args ...any)   { g.emit(slog.LevelWarn, fmt.Sprint(args...)) }
func (g grpcLogger) Warningln(args ...any) { g.emit(slog.LevelWarn, fmt.Sprint(args...)) }
func (g grpcLogger) Warningf(format string, args ...any) {
	g.emit(slog.LevelWarn, fmt.Sprintf(format, args...))
}
func (g grpcLogger) Error(args ...any)   { g.emit(slog.LevelError, fmt.Sprint(args...)) }
func (g grpcLogger) Errorln(args ...any) { g.emit(slog.LevelError, fmt.Sprint(args...)) }
func (g grpcLogger) Errorf(format string, args ...any) {
	g.emit(slog.LevelError, fmt.Sprintf(format, args...))
}

// Fatal logs and panics: gRPC calls it only for broken invariants, and a
// panic reaches crash.log where os.Exit would leave nothing.
func (g grpcLogger) Fatal(args ...any) { g.fatal(fmt.Sprint(args...)) }

func (g grpcLogger) Fatalln(args ...any) { g.fatal(fmt.Sprint(args...)) }

func (g grpcLogger) Fatalf(format string, args ...any) { g.fatal(fmt.Sprintf(format, args...)) }

func (g grpcLogger) fatal(msg string) {
	g.emit(slog.LevelError, msg)
	panic("grpc: " + msg)
}

func (g grpcLogger) V(l int) bool { return l <= grpcVerbosity }
