package netlog

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// records collects log records.
type records struct {
	mu  sync.Mutex
	got []slog.Record
}

func (r *records) Enabled(context.Context, slog.Level) bool { return true }

func (r *records) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	r.got = append(r.got, rec)
	r.mu.Unlock()

	return nil
}

func (r *records) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *records) WithGroup(string) slog.Handler      { return r }

// find returns the first record with message msg and its attributes.
func (r *records) find(msg string) (slog.Record, map[string]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, rec := range r.got {
		if rec.Message != msg {
			continue
		}

		attrs := map[string]string{}
		rec.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value.String(); return true })

		return rec, attrs, true
	}

	return slog.Record{}, nil, false
}

func (r *records) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	var b strings.Builder

	for _, rec := range r.got {
		b.WriteString(rec.Message)
		rec.Attrs(func(a slog.Attr) bool { b.WriteString(" "); b.WriteString(a.String()); return true })
		b.WriteString("\n")
	}

	return b.String()
}

// tracedClient returns a client for srv whose connections are traced.
func tracedClient(t *testing.T, srv *httptest.Server, rec *records) *http.Client {
	t.Helper()

	tr, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("httptest transport is not an *http.Transport")
	}

	tr = tr.Clone()
	tr.DialContext = (&net.Dialer{Timeout: 5 * time.Second}).DialContext

	if err := Trace(tr, slog.New(rec)); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(tr.CloseIdleConnections)

	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

// TestTraceAnsweredConnection is the control: a working HTTPS server
// logs a dial, a first reply and no warning.
func TestTraceAnsweredConnection(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	rec := &records{}
	c := tracedClient(t, srv, rec)

	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	c.Transport.(*http.Transport).CloseIdleConnections()

	if _, a, ok := rec.find("net: dialed"); !ok || a["addr"] != srv.Listener.Addr().String() {
		t.Errorf("no dial record for %s:\n%s", srv.Listener.Addr(), rec.text())
	}

	if _, _, ok := rec.find("net: first reply"); !ok {
		t.Errorf("no first-reply record:\n%s", rec.text())
	}

	if _, _, ok := rec.find("net: closed without a reply"); ok {
		t.Errorf("answered connection reported as unanswered:\n%s", rec.text())
	}

	if strings.Contains(strings.ToLower(rec.text()), "authorization") {
		t.Errorf("log mentions headers:\n%s", rec.text())
	}
}

// TestTraceSilentServer reproduces a TLS interceptor that accepts the
// connection and never answers: the handshake times out and the log
// says the connection closed without a reply, after the timeout.
func TestTraceSilentServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	helloAt := make(chan time.Time, 1)

	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			go func() {
				var buf [1]byte
				if n, _ := c.Read(buf[:]); n > 0 {
					select {
					case helloAt <- time.Now():
					default:
					}
				}

				_, _ = io.Copy(io.Discard, c)
				_ = c.Close()
			}() // read, never write
		}
	}()

	const handshake = 300 * time.Millisecond

	shortNoReply(t)

	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: handshake,
	}

	rec := &records{}
	if err = Trace(tr, slog.New(rec)); err != nil {
		t.Fatal(err)
	}

	beforeGet := time.Now()

	_, err = (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Get("https://" + ln.Addr().String())
	if err == nil {
		t.Fatal("request to a silent server succeeded")
	}

	r, a, ok := rec.find("net: closed without a reply")
	if !ok {
		t.Fatalf("no unanswered-close record:\n%s", rec.text())
	}

	if r.Level != slog.LevelWarn {
		t.Errorf("level = %v, want WARN", r.Level)
	}

	if a["received"] != "0" || a["sent"] == "0" {
		t.Errorf("sent/received = %s/%s, want ClientHello out and nothing back", a["sent"], a["received"])
	}

	// net/http starts TLSHandshakeTimeout before crypto/tls builds the
	// ClientHello, so the time observed after ClientHello is written can
	// be shorter than handshake by the key-generation time (notably under
	// -race). Compare against the server-observed post-ClientHello floor.
	minWait := handshake
	select {
	case seen := <-helloAt:
		minWait = max(NoReplyAfter, handshake-seen.Sub(beforeGet)-2*time.Millisecond)
	default:
		t.Fatal("silent server never received ClientHello")
	}

	if d, err := time.ParseDuration(a["waited"]); err != nil || d < minWait {
		t.Errorf("waited = %q, want at least %v", a["waited"], minWait)
	}

	if _, _, ok := rec.find("net: first reply"); ok {
		t.Errorf("silent server reported a reply:\n%s", rec.text())
	}

	if _, a, ok := rec.find("net: no reply yet"); !ok || a["stage"] != "" {
		t.Errorf("no late-reply warning without a stage (direct connection):\n%s", rec.text())
	}
}

// shortNoReply lowers NoReplyAfter for one test.
func shortNoReply(t *testing.T) {
	t.Helper()

	old := NoReplyAfter
	NoReplyAfter = 100 * time.Millisecond

	t.Cleanup(func() { NoReplyAfter = old })
}

// proxyMode is how the test proxy treats a CONNECT.
type proxyMode int

const (
	proxyTunnel   proxyMode = iota // relay to the target
	proxySilent                    // answer 200, then never relay
	proxyNoAnswer                  // never answer the CONNECT
)

// startProxy runs an HTTP CONNECT proxy and returns its URL.
func startProxy(t *testing.T, mode proxyMode) *url.URL {
	t.Helper()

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

			go serveConnect(c, mode)
		}
	}()

	return &url.URL{Scheme: "http", Host: ln.Addr().String()}
}

func serveConnect(c net.Conn, mode proxyMode) {
	defer c.Close()

	br := bufio.NewReader(c)

	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}

	if mode == proxyNoAnswer {
		_, _ = io.Copy(io.Discard, br)

		return
	}

	if mode == proxySilent {
		_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
		_, _ = io.Copy(io.Discard, br)

		return
	}

	up, err := net.Dial("tcp", req.Host)
	if err != nil {
		return
	}
	defer up.Close()

	_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")

	go func() { _, _ = io.Copy(up, br) }()

	_, _ = io.Copy(c, up)
}

// TestTraceThroughProxy covers corporate proxies: the CONNECT answer is
// not the server's reply, and the log names the tunnel's target.
func TestTraceThroughProxy(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	target := srv.Listener.Addr().String()

	shortNoReply(t)

	for _, tc := range []struct {
		name     string
		mode     proxyMode
		silent   bool   // the request must fail with an unanswered close
		answered bool   // the proxy answers the CONNECT
		stage    string // the late-reply warning's stage ("": none)
	}{
		{"tunnel", proxyTunnel, false, true, ""}, // control
		{"silent after 200", proxySilent, true, true, "server reply"},
		{"no CONNECT answer", proxyNoAnswer, true, false, "proxy CONNECT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &records{}
			c := tracedClient(t, srv, rec)
			tr := c.Transport.(*http.Transport)
			tr.Proxy = http.ProxyURL(startProxy(t, tc.mode))
			tr.TLSHandshakeTimeout = 300 * time.Millisecond

			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()

			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)

			resp, err := c.Do(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}

			if (err != nil) != tc.silent {
				t.Fatalf("request err = %v, want failure %v", err, tc.silent)
			}

			tr.CloseIdleConnections()

			// The silent cases close when their timeout fires; wait for it.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, _, ok := rec.find("net: closed"); ok {
					break
				}

				if _, _, ok := rec.find("net: closed without a reply"); ok {
					break
				}

				time.Sleep(10 * time.Millisecond)
			}

			if _, a, ok := rec.find("net: proxy answered"); ok != tc.answered || ok && a["target"] != target {
				t.Errorf("proxy answer logged = %v (target %q), want %v (%s):\n%s", ok, a["target"], tc.answered, target, rec.text())
			}

			_, a, unanswered := rec.find("net: closed without a reply")
			if unanswered != tc.silent {
				t.Errorf("unanswered close = %v, want %v:\n%s", unanswered, tc.silent, rec.text())
			}

			if unanswered && a["target"] != target {
				t.Errorf("unanswered close target = %q, want %s", a["target"], target)
			}

			if _, a, ok := rec.find("net: first reply"); ok != !tc.silent || ok && a["target"] != target {
				t.Errorf("first reply logged = %v (target %q), want %v:\n%s", ok, a["target"], !tc.silent, rec.text())
			}

			if _, a, ok := rec.find("net: no reply yet"); ok != (tc.stage != "") || ok && (a["stage"] != tc.stage || a["target"] != target) {
				t.Errorf("late-reply warning = %v %v, want stage %q:\n%s", ok, a, tc.stage, rec.text())
			}
		})
	}
}

func TestTraceDialFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens there now

	tr := &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext}

	rec := &records{}
	if err := Trace(tr, slog.New(rec)); err != nil {
		t.Fatal(err)
	}

	if _, err := tr.DialContext(context.Background(), "tcp", addr); err == nil {
		t.Fatal("dial to a closed port succeeded")
	}

	if r, a, ok := rec.find("net: dial failed"); !ok || r.Level != slog.LevelWarn || a["addr"] != addr {
		t.Errorf("no dial-failure warning for %s:\n%s", addr, rec.text())
	}
}

func TestTraceNeedsDialer(t *testing.T) {
	if err := Trace(&http.Transport{}, slog.New(&records{})); err == nil {
		t.Error("Trace accepted a transport without DialContext")
	}
}

func TestGRPCLoggerLevels(t *testing.T) {
	rec := &records{}
	g := grpcLogger{log: slog.New(rec)}

	g.Infof("state %s", "READY")
	g.Warning("w")

	if r, _, ok := rec.find("grpc: state READY"); !ok || r.Level != slog.LevelDebug {
		t.Errorf("info record missing or not DEBUG:\n%s", rec.text())
	}

	if r, _, ok := rec.find("grpc: w"); !ok || r.Level != slog.LevelWarn {
		t.Errorf("warning record missing or not WARN:\n%s", rec.text())
	}

	if !g.V(2) || g.V(3) {
		t.Error("verbosity is not 2")
	}

	defer func() {
		if recover() == nil {
			t.Error("Fatal did not panic")
		}

		if _, _, ok := rec.find("grpc: boom"); !ok {
			t.Error("Fatal did not log")
		}
	}()

	g.Fatal(errors.New("boom"))
}

// TestProxyPartialHeaderStaysTunneling checks that tunneling does not clear
// on the first bytes of a proxy CONNECT reply, only after \r\n\r\n or \n\n.
func TestProxyPartialHeaderStaysTunneling(t *testing.T) {
	for _, tc := range []struct {
		name   string
		chunks []string
	}{
		{"crlf split", []string{"HTTP/1.1 200 Connection established\r\n", "Proxy-Agent: test\r", "\n\r", "\n"}},
		{"lf lf split", []string{"HTTP/1.1 200 OK\n", "\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientConn, serverConn := net.Pipe()
			defer clientConn.Close()
			defer serverConn.Close()

			rec := &records{}
			c := &conn{Conn: clientConn, log: slog.New(rec), addr: "proxy:8080", opened: time.Now()}

			go func() {
				buf := make([]byte, 256)
				_, _ = serverConn.Read(buf)

				for _, ch := range tc.chunks {
					_, _ = io.WriteString(serverConn, ch)
				}
			}()

			if _, err := c.Write([]byte("CONNECT example.com:443 HTTP/1.1\r\n\r\n")); err != nil {
				t.Fatal(err)
			}

			buf := make([]byte, 256)
			for i := range tc.chunks {
				if _, err := c.Read(buf); err != nil {
					t.Fatal(err)
				}

				if i < len(tc.chunks)-1 && !c.tunneling.Load() {
					t.Fatalf("tunneling cleared early after chunk %d (%q)", i, tc.chunks[i])
				}
			}

			if c.tunneling.Load() {
				t.Fatal("tunneling still true after header terminator")
			}

			if _, a, ok := rec.find("net: proxy answered"); !ok || a["target"] != "example.com:443" {
				t.Errorf("missing proxy answered log:\n%s", rec.text())
			}

			_ = c.Close()
		})
	}
}

// TestWriteCloseTimerRace exercises concurrent Write and Close so Close never
// leaves a NoReplyAfter timer armed after it returns.
func TestWriteCloseTimerRace(t *testing.T) {
	old := NoReplyAfter
	NoReplyAfter = 10 * time.Millisecond

	t.Cleanup(func() { NoReplyAfter = old })

	for range 50 {
		clientConn, serverConn := net.Pipe()
		rec := &records{}
		c := &conn{Conn: clientConn, log: slog.New(rec), addr: "host:443", opened: time.Now()}

		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()

			_, _ = c.Write([]byte("hello"))
		}()

		go func() {
			defer wg.Done()

			_ = c.Close()
		}()

		_ = serverConn.Close()

		wg.Wait()

		time.Sleep(20 * time.Millisecond)

		if _, _, ok := rec.find("net: no reply yet"); ok {
			t.Fatalf("waiting timer fired after Close:\n%s", rec.text())
		}
	}
}
