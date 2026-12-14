package compose

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"
)

// paddedLine is a JSON object of exactly n bytes (newline excluded): obj
// with a "pad" member of spaces, which the readers ignore.
func paddedLine(t *testing.T, obj string, n int) []byte {
	t.Helper()

	base := strings.TrimSuffix(obj, "}") + `,"pad":""}`
	if n < len(base) {
		t.Fatalf("line of %d bytes cannot hold %s", n, base)
	}

	line := strings.TrimSuffix(obj, "}") + `,"pad":"` + strings.Repeat(" ", n-len(base)) + `"}`
	if len(line) != n {
		t.Fatalf("padded line is %d bytes, want %d", len(line), n)
	}

	return []byte(line)
}

// The stdio MCP helper reads messages of up to maxMCPLineBytes, newline
// included: such a message gets its reply, while a longer one ends the
// helper with an error that names the limit.
func TestRunMCPLineBound(t *testing.T) {
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	run := func(n int) (code int, stdout, stderr string) {
		var in, out, errOut bytes.Buffer

		in.Write(paddedLine(t, ping, n))
		in.WriteByte('\n')

		code = RunMCP([]string{"-sock", "unused", "-token", "unused"}, &in, &out, &errOut)

		return code, out.String(), errOut.String()
	}

	if code, out, errOut := run(maxMCPLineBytes - 1); code != 0 || !strings.Contains(out, `"id":1`) {
		t.Fatalf("at the bound: exit %d, stdout %q, stderr %q; want a reply", code, out, errOut)
	}

	code, out, errOut := run(maxMCPLineBytes)
	if code != 1 || out != "" || !strings.Contains(errOut, fmt.Sprintf("over the %d KiB limit", maxMCPLineBytes>>10)) {
		t.Fatalf("over the bound: exit %d, stdout %q, stderr %q; want exit 1 naming the limit", code, out, errOut)
	}
}

// The tool socket reads a request of up to maxIPCLineBytes, newline
// included, and closes a longer one without a reply; the helper side
// refuses a reply over the same bound with an error that names it.
func TestToolSocketLineBound(t *testing.T) {
	ts, err := newToolServer(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Close)

	host := newHost()
	host.searchHits = []TableSearchHit{{Ref: "p.ds.t", Type: "TABLE"}}

	tok := ts.mint()
	turn := &toolTurn{ctx: t.Context(), uri: "file:///q.sql", host: host}
	ts.setTurn(tok, turn)
	t.Cleanup(func() { ts.clearTurn(tok, turn) })

	req := fmt.Sprintf(`{"token":%q,"name":"search_tables","arguments":{"words":"t"}}`, tok)

	send := func(n int) (string, error) {
		conn, err := net.Dial("unix", ts.sockPath)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()

		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		if _, err = conn.Write(append(paddedLine(t, req, n), '\n')); err != nil {
			return "", err
		}

		line, _ := bufio.NewReader(conn).ReadString('\n')

		return line, nil
	}

	if got, writeErr := send(maxIPCLineBytes - 1); writeErr != nil || !strings.Contains(got, "p.ds.t") {
		t.Fatalf("request at the bound: reply %q, writeErr %v, want the search result", got, writeErr)
	}

	// On macOS, a smaller Unix socket send buffer lets the server's close
	// interrupt the client's Write with EPIPE/ECONNRESET instead of EOF on Read.
	if got, writeErr := send(maxIPCLineBytes); got != "" ||
		(writeErr != nil && !errors.Is(writeErr, syscall.EPIPE) && !errors.Is(writeErr, syscall.ECONNRESET)) {
		t.Fatalf("request over the bound: reply %q, writeErr %v, want no reply", got, writeErr)
	}

	// The helper side, against a socket that answers with a line of n bytes.
	reply := func(n int) (ipcResponse, error) {
		sock := filepath.Join(shortTempDir(t), "r.sock")

		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()

			_, _ = bufio.NewReader(conn).ReadString('\n')
			_, _ = conn.Write(append(paddedLine(t, `{"text":"ok"}`, n), '\n'))
		}()

		return callToolSocket(sock, ipcRequest{Token: "x", Name: "search_tables"})
	}

	if resp, err := reply(maxIPCLineBytes - 1); err != nil || resp.Text != "ok" {
		t.Fatalf("reply at the bound: %+v, %v; want ok", resp, err)
	}

	if _, err := reply(maxIPCLineBytes); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("over the %d KiB limit", maxIPCLineBytes>>10)) {
		t.Fatalf("reply over the bound: %v, want an error naming the limit", err)
	}
}

// A tool argument of up to maxToolArgBytes reaches the host; a longer one
// is refused before any lookup.
func TestToolArgBytesBound(t *testing.T) {
	ts, err := newToolServer(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Close)

	host := newHost()
	host.docTables = func(_ string, refs []string) (lsp.DocumentTablesResult, error) {
		return lsp.DocumentTablesResult{Extra: []lsp.ExtraTableEntry{{
			Ref: refs[0], Meta: &lsp.TableMetaInfo{Type: "TABLE", Columns: []lsp.TableColumnInfo{{Name: "c", Type: "INT64"}}},
		}}}, nil
	}

	call := func(name, key, value string) (ipcResponse, int, int) {
		turn := &toolTurn{ctx: t.Context(), uri: "file:///q.sql", host: host}

		host.mu.Lock()
		docCalls, searchCalls := len(host.calls), len(host.searchGot)
		host.mu.Unlock()

		resp := ts.dispatch(turn, name, mustJSON(t, map[string]string{key: value}))

		host.mu.Lock()
		defer host.mu.Unlock()

		return resp, len(host.calls) - docCalls, len(host.searchGot) - searchCalls
	}

	table := "p.ds." + strings.Repeat("t", maxToolArgBytes-len("p.ds."))

	if resp, docs, _ := call("describe_table", "table", table); resp.IsError || docs != 1 {
		t.Errorf("describe_table at the bound: %+v after %d lookups, want a schema after 1", resp, docs)
	}

	if resp, docs, _ := call("describe_table", "table", table+"t"); !resp.IsError || docs != 0 {
		t.Errorf("describe_table over the bound: %+v after %d lookups, want a refusal before any", resp, docs)
	}

	words := strings.Repeat("w", maxToolArgBytes)

	if resp, _, searches := call("search_tables", "words", words); resp.IsError || searches != 1 {
		t.Errorf("search_tables at the bound: %+v after %d searches, want a result after 1", resp, searches)
	}

	if resp, _, searches := call("search_tables", "words", words+"w"); !resp.IsError || searches != 0 {
		t.Errorf("search_tables over the bound: %+v after %d searches, want a refusal before any", resp, searches)
	}
}

// The tool socket serves at most maxMCPConns connections at once: one more
// is closed at once, and a slot that frees up serves the next.
func TestToolSocketConnsBound(t *testing.T) {
	ts, err := newToolServer(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Close)

	served := func() int {
		ts.mu.Lock()
		defer ts.mu.Unlock()

		return len(ts.conns)
	}

	waitFor := func(desc string, cond func() bool) {
		t.Helper()

		for deadline := time.Now().Add(5 * time.Second); !cond(); {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", desc)
			}

			time.Sleep(time.Millisecond)
		}
	}

	held := make([]net.Conn, 0, maxMCPConns)
	for range maxMCPConns {
		conn, dialErr := net.Dial("unix", ts.sockPath)
		if dialErr != nil {
			t.Fatal(dialErr)
		}

		held = append(held, conn)
	}

	t.Cleanup(func() {
		for _, c := range held {
			_ = c.Close()
		}
	})

	waitFor(fmt.Sprintf("%d connections served", maxMCPConns), func() bool { return served() == maxMCPConns })

	extra, err := net.Dial("unix", ts.sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()

	_ = extra.SetReadDeadline(time.Now().Add(5 * time.Second))

	if n, readErr := extra.Read(make([]byte, 1)); n != 0 || readErr == nil || isTimeout(readErr) {
		t.Fatalf("connection over the bound: read %d, %v; want it closed", n, readErr)
	}

	if got := served(); got != maxMCPConns {
		t.Fatalf("over the bound: %d connections served, want %d", got, maxMCPConns)
	}

	// Control: closing one held connection frees its slot.
	_ = held[0].Close()

	waitFor("a slot to free", func() bool { return served() == maxMCPConns-1 && len(ts.sem) == maxMCPConns-1 })

	next, err := net.Dial("unix", ts.sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()

	waitFor("the next connection served", func() bool { return served() == maxMCPConns })
}

// mint hands out at most maxToolSessions live tokens; past that a session
// runs without tools ("") until a token is revoked.
func TestToolSessionsBound(t *testing.T) {
	ts, err := newToolServer(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ts.Close)

	toks := make([]string, 0, maxToolSessions)
	for i := range maxToolSessions {
		tok := ts.mint()
		if tok == "" {
			t.Fatalf("token %d of %d refused", i+1, maxToolSessions)
		}

		toks = append(toks, tok)
	}

	if tok := ts.mint(); tok != "" {
		t.Fatalf("token %d minted, want none past the bound", maxToolSessions+1)
	}

	ts.revoke(toks[0])

	if tok := ts.mint(); tok == "" {
		t.Fatal("no token after a revoke, want one")
	}
}

// FormatSearchTables lists at most MaxSearchTables tables and counts the
// rest; exactly MaxSearchTables tables are all listed without a note.
func TestSearchTablesBound(t *testing.T) {
	hits := func(n int) []TableSearchHit {
		out := make([]TableSearchHit, n)
		for i := range out {
			out[i] = TableSearchHit{Ref: fmt.Sprintf("p.ds.t%02d", i), Type: "TABLE"}
		}

		return out
	}

	at := FormatSearchTables(hits(MaxSearchTables))
	if strings.Count(at, "p.ds.t") != MaxSearchTables || strings.Contains(at, "omitted") {
		t.Errorf("at the bound: %d tables listed, note %v; want %d, no note", strings.Count(at, "p.ds.t"), strings.Contains(at, "omitted"), MaxSearchTables)
	}

	over := FormatSearchTables(hits(MaxSearchTables + 1))
	if strings.Count(over, "p.ds.t") != MaxSearchTables || !strings.Contains(over, "(1 more tables omitted)") {
		t.Errorf("over the bound: %d tables listed, text %q; want %d and a note for 1", strings.Count(over, "p.ds.t"), over, MaxSearchTables)
	}
}

func isTimeout(err error) bool {
	var ne net.Error

	return errors.As(err, &ne) && ne.Timeout()
}

// shortTempDir is a temporary folder for a Unix socket: t.TempDir's path
// can be over the socket path limit.
func shortTempDir(t *testing.T) string {
	t.Helper()

	dir, err := os.MkdirTemp("", "bqr-") //nolint:usetesting // t.TempDir can be over the socket path limit
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}
