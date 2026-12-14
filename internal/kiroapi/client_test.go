package kiroapi

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/netbound"
)

var testToken = Token{Access: testSecret, ProfileARN: testARN, Region: "us-east-1", Source: SourceCLI}

// testClient points a client at handler and records each request.
func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *[]*http.Request, *[]wireRequest) {
	t.Helper()

	var (
		mu     sync.Mutex // handlers of timed-out requests may still run
		reqs   []*http.Request
		bodies []wireRequest
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body wireRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("request body: %v", err)
		}

		mu.Lock()
		reqs = append(reqs, r)
		bodies = append(bodies, body)
		mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	c := NewClient()
	c.endpoint = func(region string) string { return srv.URL + "/" + region + "/generatecompletions" }

	return c, &reqs, &bodies
}

func reply(status int, body string, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}

		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestCompleteRequest(t *testing.T) {
	c, reqs, bodies := testClient(t, reply(200, `{"completions":[{"content":"store_id,\r\n  SUM(x)","references":[{"licenseName":"MIT"}]}],"predictions":[]}`))

	got, err := c.Complete(t.Context(), testToken, Request{
		Before: "SELECT ", After: "\nFROM t", Filename: "orders.sql", Language: "sql",
		Tables: "-- read: p.d.t\norder_id INT64,\n",
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 1 || got[0].Text != "store_id,\n  SUM(x)" || len(got[0].Licenses) != 1 || got[0].Licenses[0] != "MIT" {
		t.Fatalf("suggestions = %+v", got)
	}

	r, b := (*reqs)[0], (*bodies)[0]
	if r.Method != http.MethodPost || r.URL.Path != "/us-east-1/generatecompletions" {
		t.Fatalf("request %s %s", r.Method, r.URL.Path)
	}

	for h, want := range map[string]string{
		"Authorization": "Bearer " + testSecret, "Content-Type": "application/json", "Tokentype": "",
		"User-Agent":             userAgent,
		"X-Amzn-Kiro-Agent-Mode": "autocomplete",
	} {
		if got := r.Header.Get(h); got != want {
			t.Errorf("header %s = %q, want %q", h, got, want)
		}
	}

	fc := b.FileContext
	if fc.LeftFileContent != "-- read: p.d.t\n-- order_id INT64,\n\nSELECT " || fc.RightFileContent != "\nFROM t" ||
		fc.Filename != "orders.sql" || fc.ProgrammingLanguage.LanguageName != "sql" || b.ProfileARN != testARN {
		t.Fatalf("body = %+v", b)
	}
}

func TestUserAgent(t *testing.T) {
	// One header line: three space-separated fields, the middle one the
	// Kiro IDE version.
	if strings.ContainsAny(userAgent, "\r\n") {
		t.Fatalf("user agent spans lines: %q", userAgent)
	}

	fields := strings.Fields(userAgent)
	if len(fields) != 3 || !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(fields[1]) {
		t.Fatalf("user agent fields %q", fields)
	}

	// Mirroring the value and encoding it again reproduces the stored constant.
	rev := []byte(userAgent)
	slices.Reverse(rev)
	enc := base64.StdEncoding.EncodeToString(rev)

	if enc != userAgentEncoded {
		t.Fatalf("round trip %q, stored %q", enc, userAgentEncoded)
	}

	defer func() {
		if recover() == nil {
			t.Fatal("invalid input did not panic")
		}
	}()

	decodeBase64Mirrored("!not base64")
}

func TestTablesHeader(t *testing.T) {
	if got := tablesHeader(" \n "); got != "" {
		t.Fatalf("blank tables: %q", got)
	}

	// A line of n characters takes n+1 with its newline; the closing blank
	// line takes 1. Two lines filling MaxTablesChars exactly both fit.
	first := "-- " + strings.Repeat("a", 97)
	fill := "-- " + strings.Repeat("b", MaxTablesChars-1-(len(first)+1)-1-3)

	got := tablesHeader(first + "\n" + fill)
	if utf8.RuneCountInString(got) != MaxTablesChars || !strings.HasSuffix(got, fill+"\n\n") {
		t.Fatalf("header at the limit: %d characters", utf8.RuneCountInString(got))
	}

	// One more character drops the whole second line, never part of it.
	got = tablesHeader(first + "\n" + fill + "b")
	if got != first+"\n\n" {
		t.Fatalf("header over the limit: %q…", got[:min(len(got), 40)])
	}
}

func TestCompleteAPIKeyHeader(t *testing.T) {
	c, reqs, _ := testClient(t, reply(200, `{"completions":[]}`))

	tok := testToken
	tok.Source = SourceAPIKey

	if _, err := c.Complete(t.Context(), tok, Request{}); err != nil {
		t.Fatal(err)
	}

	if got := (*reqs)[0].Header.Get("Tokentype"); got != "API_KEY" {
		t.Fatalf("TokenType = %q", got)
	}
}

func TestCompleteContextBounds(t *testing.T) {
	c, _, bodies := testClient(t, reply(200, `{"completions":[]}`))

	// Multi-byte characters prove the cut counts characters, not bytes.
	before := "é" + strings.Repeat("a", MaxContextChars-1)
	after := strings.Repeat("b", MaxContextChars-1) + "é"

	for _, extra := range []string{"", "x"} {
		if _, err := c.Complete(t.Context(), testToken, Request{Before: extra + before, After: after + extra}); err != nil {
			t.Fatal(err)
		}
	}

	for i, b := range *bodies {
		if b.FileContext.LeftFileContent != before || b.FileContext.RightFileContent != after {
			t.Errorf("request %d: context not cut to %d characters", i, MaxContextChars)
		}
	}

	// Only schema comments take space from the SQL before the cursor.
	for _, tables := range []string{"", "t (x INT64)"} {
		if _, err := c.Complete(t.Context(), testToken, Request{Language: "sql", Before: before, After: after, Tables: tables}); err != nil {
			t.Fatal(err)
		}

		fc := (*bodies)[len(*bodies)-1].FileContext
		header := tablesHeader(tables)
		if !strings.HasPrefix(fc.LeftFileContent, header) || utf8.RuneCountInString(fc.LeftFileContent) != MaxContextChars ||
			!strings.HasSuffix(before, strings.TrimPrefix(fc.LeftFileContent, header)) || fc.RightFileContent != after {
			t.Fatalf("SQL context with tables %q: prefix length %d", tables, utf8.RuneCountInString(fc.LeftFileContent))
		}
	}
}

func TestCompleteResponses(t *testing.T) {
	atLimit := strings.Repeat("x", MaxSuggestionBytes)
	big := `{"completions":[{"content":"` + strings.Repeat("y", maxResponseBytes) + `"}]}`

	cases := map[string]struct {
		h        http.HandlerFunc
		kind     ErrorKind
		wantText string
	}{
		"no suggestion":           {h: reply(200, `{"completions":[],"predictions":[]}`)},
		"suggestion at the limit": {h: reply(200, `{"completions":[{"content":"`+atLimit+`"}]}`), wantText: atLimit},
		"suggestion over the limit": {
			h: reply(200, `{"completions":[{"content":"`+atLimit+`x"}]}`), kind: KindTooLarge,
		},
		"one over the limit among others": {
			h: reply(200, `{"completions":[{"content":"`+atLimit+`x"},{"content":"b"}]}`), wantText: "b",
		},
		// Empty and repeated texts are dropped; MaxSuggestions are kept.
		"alternatives": {
			h:        reply(200, `{"completions":[{"content":"a"},{"content":""},{"content":"a"},{"content":"b"},{"content":"c"},{"content":"d"},{"content":"e"}]}`),
			wantText: "a|b|c|d",
		},
		"response over the limit":  {h: reply(200, big), kind: KindTooLarge},
		"no completions field":     {h: reply(200, `{"predictions":[]}`), kind: KindProtocol},
		"not JSON":                 {h: reply(200, `<html>`), kind: KindProtocol},
		"expired token":            {h: reply(401, `{"message":"expired"}`), kind: KindAuth},
		"forbidden":                {h: reply(403, `{"__type":"AccessDeniedException"}`), kind: KindAuth},
		"monthly quota":            {h: reply(429, `{"message":"limit","reason":"MONTHLY_REQUEST_COUNT"}`, "X-Amzn-Errortype", "ThrottlingException:http://internal"), kind: KindQuota},
		"throttled":                {h: reply(429, `{"message":"slow down"}`), kind: KindThrottled},
		"throttling type on a 400": {h: reply(400, `{"__type":"com.amazon#ThrottlingException"}`), kind: KindThrottled},
		"validation":               {h: reply(400, `{"__type":"ValidationException"}`), kind: KindClient},
		"server error":             {h: reply(503, `unavailable`), kind: KindServer},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, _, _ := testClient(t, tc.h)

			got, err := c.Complete(t.Context(), testToken, Request{Before: "SELECT "})
			if tc.kind == 0 {
				var texts []string
				for _, g := range got {
					texts = append(texts, g.Text)
				}

				if err != nil || strings.Join(texts, "|") != tc.wantText {
					t.Fatalf("got %q, %v", texts, err)
				}

				return
			}

			if !IsKind(err, tc.kind) {
				t.Fatalf("err = %v, want kind %d", err, tc.kind)
			}

			if strings.Contains(err.Error(), testSecret) {
				t.Fatalf("error leaks the token: %v", err)
			}
		})
	}
}

func TestCompleteQuotaErrorDetails(t *testing.T) {
	c, _, _ := testClient(t, reply(429, `{"message":"Maximum usage reached","reason":"MONTHLY_REQUEST_COUNT"}`,
		"X-Amzn-Errortype", "ThrottlingException:http://internal"))

	_, err := c.Complete(t.Context(), testToken, Request{})

	var e *Error
	if !errors.As(err, &e) || e.Type != "ThrottlingException" || e.Reason != "MONTHLY_REQUEST_COUNT" ||
		e.Message != "Maximum usage reached" || e.Status != 429 {
		t.Fatalf("err = %#v", err)
	}
}

func TestCompleteTimeoutAndCancel(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	c, _, _ := testClient(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	c.http.Timeout = 100 * time.Millisecond

	start := time.Now()

	if _, err := c.Complete(t.Context(), testToken, Request{}); !IsKind(err, KindServer) {
		t.Fatalf("timeout: err = %v", err)
	}

	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("timeout took %v", d)
	}

	c.http.Timeout = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	if _, err := c.Complete(ctx, testToken, Request{}); !errors.Is(err, ctx.Err()) || ctx.Err() == nil {
		t.Fatalf("cancel: err = %v", err)
	}
}

func TestClean(t *testing.T) {
	cases := map[string]string{
		"a\r\nb\rc":              "a\nb\nc",
		"tab\tand\nnewline":      "tab\tand\nnewline",
		"nul\x00bell\x07del\x7f": "nulbelldel",
		"c1\u0085control":        "c1control",
		"bad\xffutf8":            "badutf8",
		"ünïcödé ✓":              "ünïcödé ✓",
	}

	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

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

// TestCompleteEndsItsDialWhenCancelled: a completion cancelled at the next
// keystroke while its proxy has not answered CONNECT closes that
// connection at once, though the CONNECT limit is far off. Go's transport
// would keep the dial for a minute.
func TestCompleteEndsItsDialWhenCancelled(t *testing.T) {
	srv := httptest.NewTLSServer(reply(http.StatusOK, `{"completions":[]}`))
	t.Cleanup(srv.Close)

	proxyURL, connects, closed := silentProxy(t)

	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(proxyURL)

	if err := netbound.Install(tr, netbound.Limits{Connect: 30 * time.Second}); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(tr.CloseIdleConnections)

	c := NewClient()
	c.http.Transport = tr
	c.endpoint = func(string) string { return srv.URL + "/generatecompletions" }

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	if _, err := c.Complete(ctx, testToken, Request{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Complete: %v, want a deadline", err)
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
