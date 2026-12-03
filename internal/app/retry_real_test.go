package app

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The errors below come from a real http.Transport, so Retryable is
// checked against what Go returns, not against hand-built wrappers.

// realGet runs GET u through tr and returns its error, which must
// contain want.
func realGet(t *testing.T, tr *http.Transport, u, want string) error {
	t.Helper()

	defer tr.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	res, err := (&http.Client{Transport: tr}).Do(req)
	if err == nil {
		res.Body.Close()
		t.Fatalf("GET %s succeeded, want %q", u, want)
	}

	if !strings.Contains(err.Error(), want) {
		t.Fatalf("GET %s: %v, want %q", u, err, want)
	}

	return err
}

// closedAddr is a local address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()
	_ = ln.Close()

	return addr
}

func tlsServer(t *testing.T, cfg *tls.Config) *httptest.Server {
	t.Helper()

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = cfg
	srv.Config.ErrorLog = log.New(io.Discard, "", 0) // the failed handshakes are the point
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

// tunnelProxy is a CONNECT proxy that relays to the target.
func tunnelProxy(t *testing.T) *url.URL {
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

			go func() {
				defer c.Close()

				br := bufio.NewReader(c)

				req, err := http.ReadRequest(br)
				if err != nil {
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
			}()
		}
	}()

	return &url.URL{Scheme: "http", Host: ln.Addr().String()}
}

// realRefused: connection refused by the server or, through, by the
// proxy (a "proxyconnect" OpError).
func realRefused(t *testing.T, viaProxy bool) error {
	t.Helper()

	addr := closedAddr(t)
	if !viaProxy {
		return realGet(t, &http.Transport{}, "http://"+addr, "connection refused")
	}

	srv := tlsServer(t, nil)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: addr})

	return realGet(t, tr, srv.URL, "proxyconnect")
}

// realUntrusted: a certificate the client does not trust, as behind a
// TLS-intercepting proxy whose root is not installed.
func realUntrusted(t *testing.T, viaProxy bool) error {
	t.Helper()

	srv := tlsServer(t, nil)

	tr := &http.Transport{}
	if viaProxy {
		tr.Proxy = http.ProxyURL(tunnelProxy(t))
	}

	return realGet(t, tr, srv.URL, "certificate")
}

// realVersionAlert: the server refuses the client's TLS version.
func realVersionAlert(t *testing.T) error {
	t.Helper()

	srv := tlsServer(t, &tls.Config{MinVersion: tls.VersionTLS13})
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.MaxVersion = tls.VersionTLS12

	return realGet(t, tr, srv.URL, "remote error: tls: protocol version not supported")
}

// realProxyAuth: the proxy wants credentials (407).
func realProxyAuth(t *testing.T) error {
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

			go func() {
				defer c.Close()

				_, _ = http.ReadRequest(bufio.NewReader(c))
				_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
			}()
		}
	}()

	srv := tlsServer(t, nil)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: ln.Addr().String()})

	return realGet(t, tr, srv.URL, "Proxy Authentication Required")
}
