package editor

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// frameRig runs a bridge's read and write loops against pipes, with no
// bqls: the test writes what bqls would send (server) and reads what the
// bridge sends to bqls (fromBridge).
type frameRig struct {
	b          *Bridge
	page       *fakePage
	server     *io.PipeWriter
	fromBridge *bufio.Reader
	logs       *lockedBuffer
	done       chan struct{}
}

func newFrameRig(t *testing.T) *frameRig {
	t.Helper()

	cr, sw := io.Pipe() // bridge reads what the "server" writes
	sr, cw := io.Pipe() // the test reads what the bridge writes

	page := newFakePage()
	logs := &lockedBuffer{}
	b := &Bridge{
		opts:       Options{Eval: page.eval, Schedule: func(fn func()) bool { fn(); return true }},
		log:        slog.New(slog.NewTextHandler(logs, nil)),
		fromServer: cr,
		toServer:   cw,
		pending:    make(map[string]chan rpcMessage),
		sendWake:   make(chan struct{}, 1),
		sendDone:   make(chan struct{}),
		diags:      newDiagStore(),
	}
	b.markReady()

	r := &frameRig{
		b: b, page: page, server: sw, fromBridge: bufio.NewReader(sr),
		logs: logs, done: make(chan struct{}),
	}

	go b.writeLoop()

	go func() {
		defer close(r.done)
		b.readServer()
	}()

	t.Cleanup(func() {
		b.closed.Store(true)
		_ = sw.Close()
		_ = sr.Close()
		<-r.done
		close(b.sendWake)
	})

	return r
}

// write sends frames from the "server" in the background and reports the
// first write error on the returned channel.
func (r *frameRig) write(frames ...func(io.Writer) error) <-chan error {
	errc := make(chan error, 1)

	go func() {
		for _, f := range frames {
			if err := f(r.server); err != nil {
				errc <- err

				return
			}
		}

		errc <- nil
	}()

	return errc
}

func (r *frameRig) waitDone(t *testing.T) {
	t.Helper()

	select {
	case <-r.done:
	case <-time.After(waitTimeout):
		t.Fatal("read loop did not stop")
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

// bigFrame writes a frame of size bytes whose body starts with prefix and
// ends with suffix, streaming the filler so the test never holds it whole.
// With cut > 0 it stops after cut body bytes, as a stream that ends early.
func bigFrame(size int, prefix, suffix string, cut int) func(io.Writer) error {
	return func(w io.Writer) error {
		if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", size, prefix); err != nil {
			return err
		}

		fill := int64(size - len(prefix) - len(suffix))
		if cut > 0 {
			fill = int64(cut - len(prefix))
		}

		if _, err := io.CopyN(w, repeatByte('a'), fill); err != nil {
			return err
		}

		if cut > 0 {
			return nil
		}

		_, err := io.WriteString(w, suffix)

		return err
	}
}

const afterNote = `{"jsonrpc":"2.0","method":"window/logMessage","params":{"type":3,"message":"after"}}`

// afterFrame writes afterNote, the small frame every test expects to
// arrive after an oversized one.
func afterFrame(w io.Writer) error {
	_, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(afterNote), afterNote)

	return err
}

func isAfterNote(m rpcMessage) bool { return m.Method == "window/logMessage" }

// replyPrefix starts a reply to id whose result is one long string.
func replyPrefix(id string) string {
	return `{"jsonrpc":"2.0","id":` + id + `,"result":"`
}

// repeatByte reads as an endless run of one byte. It copies from a
// filled block, so streaming 1 GiB stays fast under -race.
type repeatByte byte

var fillBlock = bytes.Repeat([]byte{'a'}, 64<<10)

func (r repeatByte) Read(p []byte) (int, error) {
	if byte(r) != 'a' {
		panic("repeatByte: only 'a' is prefilled")
	}

	n := 0
	for n < len(p) {
		n += copy(p[n:], fillBlock)
	}

	return n, nil
}

// TestOversizedFrame sends a reply to one of the bridge's own requests,
// then a notification. A reply over maxFrame fails only that request,
// with an error naming the limit and a warning in the log, and the read
// loop keeps going; a reply of exactly maxFrame (the control) arrives
// whole.
func TestOversizedFrame(t *testing.T) {
	cases := []struct {
		name string
		size int
		fail bool
	}{
		{"over the limit", maxFrame + 1, true},
		{"at the limit", maxFrame, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newFrameRig(t)

			const id = `"` + ownIDPrefix + `7"`

			ch := make(chan rpcMessage, 1)
			r.b.pendMu.Lock()
			r.b.pending[id] = ch
			r.b.pendMu.Unlock()

			errc := r.write(bigFrame(tc.size, replyPrefix(id), `"}`, 0), afterFrame)

			var resp rpcMessage

			select {
			case resp = <-ch:
			case <-time.After(waitTimeout):
				t.Fatal("no reply for the request")
			}

			if tc.fail {
				if resp.Error == nil || resp.Error.Code != codeRequestFailed ||
					!strings.Contains(resp.Error.Message, "64 MiB frame limit") {
					t.Fatalf("reply = %+v, want a RequestFailed error naming the limit", resp)
				}
			} else if resp.Error != nil || len(resp.Result) != tc.size-len(replyPrefix(id)) {
				t.Fatalf("control reply: error %v, result %d bytes", resp.Error, len(resp.Result))
			}

			r.page.waitLSP(t, isAfterNote)

			if err := <-errc; err != nil {
				t.Fatal(err)
			}

			warned := strings.Contains(r.logs.String(), "skipping oversized bqls frame")
			if warned != tc.fail {
				t.Fatalf("warning logged = %v, want %v; log:\n%s", warned, tc.fail, r.logs)
			}
		})
	}
}

// TestOversizedPageReply checks that an oversized reply to one of the
// page's (Monaco's) requests reaches the page as a RequestFailed error.
func TestOversizedPageReply(t *testing.T) {
	r := newFrameRig(t)

	errc := r.write(bigFrame(maxFrame+1, replyPrefix("5"), `"}`, 0), afterFrame)

	m := r.page.waitLSP(t, func(m rpcMessage) bool { return string(m.ID) == "5" })
	if m.Error == nil || m.Error.Code != codeRequestFailed || len(m.Result) != 0 {
		t.Fatalf("page got %+v, want a RequestFailed error and no result", m)
	}

	r.page.waitLSP(t, isAfterNote)

	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

// TestOversizedServerRequest checks that an oversized request from bqls
// (such as workspace/applyEdit) gets an error reply, so bqls stops
// waiting for it, and never reaches the page.
func TestOversizedServerRequest(t *testing.T) {
	r := newFrameRig(t)

	prefix := `{"jsonrpc":"2.0","id":9,"method":"workspace/applyEdit","params":{"label":"`
	errc := r.write(bigFrame(maxFrame+1, prefix, `"}}`, 0), afterFrame)

	type result struct {
		body []byte
		err  error
	}

	got := make(chan result, 1)

	go func() {
		body, err := readFrame(r.fromBridge)
		got <- result{body, err}
	}()

	var body []byte

	select {
	case res := <-got:
		if res.err != nil {
			t.Fatal(res.err)
		}

		body = res.body
	case <-time.After(waitTimeout):
		t.Fatal("bridge sent bqls no reply to its request")
	}

	var reply rpcMessage
	if err := json.Unmarshal(body, &reply); err != nil || string(reply.ID) != "9" ||
		reply.Error == nil || reply.Error.Code != codeRequestFailed || reply.Method != "" {
		t.Fatalf("bridge sent bqls %s (%v), want an error reply to id 9", body, err)
	}

	r.page.waitLSP(t, isAfterNote)

	if err := <-errc; err != nil {
		t.Fatal(err)
	}

	r.page.mu.Lock()
	defer r.page.mu.Unlock()

	for _, e := range r.page.recv {
		if strings.Contains(string(e.M), `"id":9`) {
			t.Fatalf("page got the server's request: %s", e.M)
		}
	}
}

// TestCorruptLength checks the hard ceiling: a Content-Length beyond
// maxSkip stops the read loop with a logged error instead of silently
// skipping every frame after it. The control one byte under the ceiling
// is skipped and the loop goes on.
func TestCorruptLength(t *testing.T) {
	t.Run("over the skip limit", func(t *testing.T) {
		r := newFrameRig(t)

		_, _ = fmt.Fprintf(r.server, "Content-Length: %d\r\n\r\n", int64(maxSkip)+1)

		r.waitDone(t)

		if log := r.logs.String(); !strings.Contains(log, "skip limit") {
			t.Fatalf("log does not name the skip limit:\n%s", log)
		}
	})

	t.Run("under the skip limit", func(t *testing.T) {
		if testing.Short() {
			t.Skip("streams 1 GiB")
		}

		r := newFrameRig(t)
		errc := r.write(bigFrame(maxSkip, `{"jsonrpc":"2.0","method":"x","params":"`, `"}`, 0), afterFrame)

		r.page.waitLSP(t, isAfterNote)

		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	})
}

// TestEOFInsideOversizedBody checks that a stream ending inside an
// oversized body is logged as an unexpected EOF, after the skip warning.
func TestEOFInsideOversizedBody(t *testing.T) {
	r := newFrameRig(t)

	errc := r.write(bigFrame(maxFrame+1, replyPrefix("5"), `"}`, 2*frameHead))
	if err := <-errc; err != nil {
		t.Fatal(err)
	}

	_ = r.server.Close()

	r.waitDone(t)

	log := r.logs.String()

	skip := strings.Index(log, "skipping oversized bqls frame")
	eof := strings.Index(log, "unexpected EOF")

	if skip < 0 || eof < skip {
		t.Fatalf("want the skip warning, then unexpected EOF; log:\n%s", log)
	}
}

func TestFrameID(t *testing.T) {
	cases := []struct {
		head    string
		id      string
		request bool
	}{
		{`{"jsonrpc":"2.0","id":3,"result":"aaaa`, `3`, false},
		{`{"jsonrpc":"2.0","id":"bqui:1","error":{"code":1`, `"bqui:1"`, false},
		{`{"jsonrpc":"2.0","id":4,"method":"workspace/applyEdit","params":{`, `4`, true},
		{`{"jsonrpc":"2.0","method":"textDocument/publishDiagnostics","params":{`, ``, true},
		{`{"jsonrpc":"2.0","result":"aaaa`, ``, false},
		{`not json`, ``, false},
	}

	for _, tc := range cases {
		id, request := frameID([]byte(tc.head))
		if string(id) != tc.id || request != tc.request {
			t.Errorf("frameID(%q) = %s, %v; want %s, %v", tc.head, id, request, tc.id, tc.request)
		}
	}
}
