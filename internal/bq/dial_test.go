package bq

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/paulourio/bqui/internal/netbound"
)

// silentProxy is a CONNECT proxy that reads the CONNECT and never
// answers. It reports each CONNECT on connects and each client close on
// closed.
func silentProxy(t *testing.T) (u *url.URL, connects, closed <-chan struct{}) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = ln.Close() })

	conn, done := make(chan struct{}, 8), make(chan struct{}, 8)

	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			go func() {
				defer c.Close()

				br := bufio.NewReader(c)
				if _, err := http.ReadRequest(br); err != nil {
					return
				}

				conn <- struct{}{}
				_, _ = io.Copy(io.Discard, br)
				done <- struct{}{}
			}()
		}
	}()

	return &url.URL{Scheme: "http", Host: ln.Addr().String()}, conn, done
}

// TestListProjectsEndsItsDial: a BigQuery call that times out while its
// proxy has not answered CONNECT closes that connection at once, though
// the CONNECT limit is far off. Go's transport would keep the dial for
// a minute.
func TestListProjectsEndsItsDial(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"projects":[]}`)
	}))
	t.Cleanup(srv.Close)

	proxyURL, connects, closed := silentProxy(t)

	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)

	if err := netbound.Install(tr, netbound.Limits{Connect: 30 * time.Second}); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(tr.CloseIdleConnections)

	c, err := New(t.Context(), Options{
		Project:       "p",
		TokenProvider: func(context.Context) (string, error) { return "tok", nil },
		ClientOptions: []option.ClientOption{
			option.WithEndpoint(srv.URL + "/bigquery/v2/"),
			option.WithHTTPClient(&http.Client{Transport: tr}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if _, err := c.ListProjects(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ListProjects: %v, want a deadline", err)
	}

	select {
	case <-connects:
	case <-time.After(time.Second):
		t.Fatal("the request did not go through the proxy")
	}

	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("the proxy saw no close within 1s of the request's end")
	}
}
