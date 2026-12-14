package kiroapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqui/internal/netbound"
)

// Limits from docs/ghost-text.md.
const (
	// MaxContextChars is the most text sent on each side of the cursor,
	// the limit the Kiro IDE uses.
	MaxContextChars = 10240
	// MaxTablesChars bounds the table block, which takes its room from the
	// MaxContextChars before the cursor.
	MaxTablesChars = 4096
	// MaxSuggestionBytes bounds one suggestion; a longer one is dropped.
	MaxSuggestionBytes = 4 << 10
	// MaxSuggestions bounds the suggestions read from one response, the
	// alternatives ⌃\ rotates through.
	MaxSuggestions = 4
	// maxResponseBytes bounds the whole response body, references included.
	maxResponseBytes = 256 << 10
	// maxErrorBytes bounds the error body that is read and reported.
	maxErrorBytes = 4 << 10
	// DefaultTimeout is the request time after which a suggestion is
	// useless.
	DefaultTimeout = 2 * time.Second
)

// Request is one completion request at the cursor.
type Request struct {
	Before   string // text before the cursor; its end is kept
	After    string // text after the cursor; cut to its first MaxContextChars
	Filename string // base name, such as orders.sql
	Language string // the service's language name, such as sql
	// Tables describes the tables the query uses, such as the DDL-like
	// table block. It goes at the top of the text before the cursor with
	// every line made an SQL comment, cut to MaxTablesChars; Before keeps
	// the rest of MaxContextChars. In a live test on 2026-11-29 the model
	// used these column names from the prefix, but ignored them when they
	// came as the service's supplementalContexts.
	Tables string
}

// Suggestion is one completion the service returned.
type Suggestion struct {
	Text     string   // never empty
	Licenses []string // license names of public code the text may match
}

// ErrorKind classifies a failed request for the caller's reaction
// (docs/ghost-text.md, Kiro backend).
type ErrorKind int

// The kinds of ErrorKind.
const (
	KindAuth      ErrorKind = iota + 1 // 401 or 403: reload the token once, then give up
	KindQuota                          // the monthly completion quota is used up
	KindThrottled                      // other throttling: back off
	KindClient                         // other 4xx: this request only
	KindServer                         // 5xx or a network failure: back off
	KindProtocol                       // the response has an unexpected shape
	KindTooLarge                       // the response or the suggestion is over its limit
)

// Error is a failed completion request.
type Error struct {
	Kind    ErrorKind
	Status  int    // HTTP status; 0 for network and protocol failures
	Type    string // the service's error type, such as ThrottlingException
	Reason  string // the service's reason, such as MONTHLY_REQUEST_COUNT
	Message string
	Err     error
}

func (e *Error) Error() string {
	var b strings.Builder

	b.WriteString("kiroapi: completion failed")

	if e.Status != 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.Status)
	}

	for _, s := range []string{e.Type, e.Reason, e.Message} {
		if s != "" {
			b.WriteString(": ")
			b.WriteString(s)
		}
	}

	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}

	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// Client calls the completion service. The zero value is not usable; use
// NewClient.
type Client struct {
	http     *http.Client
	endpoint func(region string) string
}

const (
	agentModeHeader       = "X-Amzn-Kiro-Agent-Mode"
	agentModeAutocomplete = "autocomplete"
	userAgentEncoded      = "RElfRU5JSENBTV9ERU5JTVJFVEVETlUgOTQuNS4xIEVESW9yaUs="
)

// userAgent is decoded once at package initialization.
var userAgent = decodeBase64Mirrored(userAgentEncoded)

// decodeBase64Mirrored decodes s as standard base64 and mirrors the
// result. It panics on invalid input, which only a broken constant can
// produce.
func decodeBase64Mirrored(s string) string {
	out, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic("kiroapi: invalid encoded constant: " + err.Error())
	}

	slices.Reverse(out)

	return string(out)
}

// NewClient returns a client with the default HTTP timeout and endpoint.
// It never follows a redirect: the request carries the bearer token and
// the user's SQL, and the service has no reason to send it elsewhere.
func NewClient() *Client {
	return &Client{
		http: &http.Client{
			Timeout:       DefaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		endpoint: func(region string) string { return "https://runtime." + region + ".kiro.dev/generatecompletions" },
	}
}

// wire types of GenerateCompletions.
type (
	wireRequest struct {
		FileContext wireFileContext `json:"fileContext"`
		ProfileARN  string          `json:"profileArn"`
	}
	wireFileContext struct {
		LeftFileContent     string       `json:"leftFileContent"`
		RightFileContent    string       `json:"rightFileContent"`
		Filename            string       `json:"filename"`
		ProgrammingLanguage wireLanguage `json:"programmingLanguage"`
	}
	wireLanguage struct {
		LanguageName string `json:"languageName"`
	}
	wireResponse struct {
		Completions *[]struct {
			Content    *string         `json:"content"`
			References []wireReference `json:"references"`
		} `json:"completions"`
	}
	wireReference struct {
		LicenseName string `json:"licenseName"`
	}
	wireError struct {
		Type    string `json:"__type"`
		Message string `json:"message"`
		Reason  string `json:"reason"`
	}
)

// Complete asks for suggestions: up to MaxSuggestions distinct ones, in
// the service's order, none when it had nothing to suggest. The context
// bounds the request together with DefaultTimeout; cancel it at the next
// keystroke.
func (c *Client) Complete(ctx context.Context, tok Token, req Request) ([]Suggestion, error) {
	body, err := json.Marshal(wireRequestFor(tok, req))
	if err != nil {
		return nil, fmt.Errorf("kiroapi: %w", err)
	}

	// Owned: a request cancelled at the next keystroke also ends its dial,
	// rather than leaving a proxy CONNECT open for the transport's minute.
	hreq, err := http.NewRequestWithContext(netbound.Owned(ctx), http.MethodPost, c.endpoint(tok.Region), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("kiroapi: %w", err)
	}

	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+tok.Access)
	hreq.Header.Set("User-Agent", userAgent)
	hreq.Header.Set(agentModeHeader, agentModeAutocomplete)

	if tok.Source == SourceAPIKey {
		hreq.Header.Set("Tokentype", "API_KEY")
	}

	resp, err := c.http.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		return nil, &Error{Kind: KindServer, Err: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, errorFor(resp)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, &Error{Kind: KindServer, Status: resp.StatusCode, Err: err}
	}

	if len(raw) > maxResponseBytes {
		return nil, &Error{
			Kind: KindTooLarge, Status: resp.StatusCode,
			Message: fmt.Sprintf("response over %d bytes", maxResponseBytes),
		}
	}

	return parseSuggestions(raw)
}

// wireRequestFor applies the context limits.
func wireRequestFor(tok Token, req Request) wireRequest {
	header := tablesHeader(req.Tables)

	return wireRequest{
		FileContext: wireFileContext{
			LeftFileContent:     header + lastChars(req.Before, MaxContextChars-utf8.RuneCountInString(header)),
			RightFileContent:    firstChars(req.After, MaxContextChars),
			Filename:            req.Filename,
			ProgrammingLanguage: wireLanguage{LanguageName: req.Language},
		},
		ProfileARN: tok.ProfileARN,
	}
}

// tablesHeader turns the table block into SQL comment lines followed by a
// blank line, at most MaxTablesChars in all. Lines are kept whole; the
// first line that does not fit ends the header.
func tablesHeader(tables string) string {
	tables = strings.TrimSpace(tables)
	if tables == "" {
		return ""
	}

	var b strings.Builder

	n := 1 // the closing blank line

	for line := range strings.SplitSeq(tables, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if !strings.HasPrefix(line, "--") {
			line = "-- " + line
		}

		size := utf8.RuneCountInString(line) + 1
		if n+size > MaxTablesChars {
			break
		}

		b.WriteString(line)
		b.WriteByte('\n')

		n += size
	}

	if b.Len() == 0 {
		return ""
	}

	b.WriteByte('\n')

	return b.String()
}

// parseSuggestions reads the first MaxSuggestions completions with text
// and cleans them, dropping repeats. A completion over MaxSuggestionBytes
// is dropped; when every one is, the response is an error.
func parseSuggestions(raw []byte) ([]Suggestion, error) {
	var w wireResponse
	if err := json.Unmarshal(raw, &w); err != nil {
		return nil, &Error{Kind: KindProtocol, Status: http.StatusOK, Err: err}
	}

	if w.Completions == nil {
		return nil, &Error{Kind: KindProtocol, Status: http.StatusOK, Message: "response has no completions field"}
	}

	var (
		out       []Suggestion
		tooLong   int
		noContent int
	)

	for _, c := range *w.Completions {
		if len(out) == MaxSuggestions {
			break
		}

		if c.Content == nil {
			noContent++

			continue
		}

		if len(*c.Content) > MaxSuggestionBytes {
			tooLong = len(*c.Content)

			continue
		}

		s := Suggestion{Text: Clean(*c.Content), Licenses: licenses(c.References)}
		if s.Text == "" || slices.ContainsFunc(out, func(o Suggestion) bool { return o.Text == s.Text }) {
			continue
		}

		out = append(out, s)
	}

	switch {
	case len(out) > 0:
		return out, nil
	case noContent > 0:
		return nil, &Error{Kind: KindProtocol, Status: http.StatusOK, Message: "completion has no content field"}
	case tooLong > 0:
		return nil, &Error{
			Kind: KindTooLarge, Status: http.StatusOK,
			Message: fmt.Sprintf("suggestion of %d bytes, over the %d-byte limit", tooLong, MaxSuggestionBytes),
		}
	}

	return out, nil
}

// licenses returns the non-empty license names of refs.
func licenses(refs []wireReference) []string {
	var out []string

	for _, r := range refs {
		if r.LicenseName != "" {
			out = append(out, r.LicenseName)
		}
	}

	return out
}

// errorFor classifies a non-200 response.
func errorFor(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))

	var w wireError
	_ = json.Unmarshal(raw, &w) // a non-JSON error body keeps the status only

	e := &Error{
		Status:  resp.StatusCode,
		Type:    firstNonEmpty(resp.Header.Get("X-Amzn-Errortype"), w.Type),
		Reason:  w.Reason,
		Message: firstBytes(w.Message, 300),
	}

	// The type may carry a suffix, as in "ThrottlingException:http://...".
	if i := strings.IndexByte(e.Type, ':'); i >= 0 {
		e.Type = e.Type[:i]
	}

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		e.Kind = KindProtocol
		e.Message = "unexpected redirect, not followed"
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		e.Kind = KindAuth
	case resp.StatusCode == http.StatusTooManyRequests || strings.HasSuffix(e.Type, "ThrottlingException"):
		e.Kind = KindThrottled
		if e.Reason == "MONTHLY_REQUEST_COUNT" {
			e.Kind = KindQuota
		}
	case resp.StatusCode >= 500:
		e.Kind = KindServer
	default:
		e.Kind = KindClient
	}

	return e
}

// IsKind reports whether err is an *Error of kind k.
func IsKind(err error, k ErrorKind) bool {
	var e *Error

	return errors.As(err, &e) && e.Kind == k
}

// Clean turns CRLF and CR into LF and drops control characters other than
// tab and newline, and invalid UTF-8.
func Clean(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")

	var b strings.Builder

	b.Grow(len(s))

	for _, r := range s {
		switch {
		case r == '\r':
			b.WriteByte('\n')
		case r == utf8.RuneError, r == 0x7f, r < 0x20 && r != '\t' && r != '\n':
		case r >= 0x80 && r < 0xa0:
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// lastChars returns the last n characters of s.
func lastChars(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}

	i := len(s)
	for range n {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}

	return s[i:]
}

// firstChars returns the first n characters of s.
func firstChars(s string, n int) string {
	i := 0

	for range n {
		if i >= len(s) {
			return s
		}

		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}

	return s[:i]
}

// firstBytes returns at most n bytes of s, cut at a character boundary.
func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}

	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}

	return s[:n]
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}
