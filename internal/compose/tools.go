package compose

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/acp"
)

// Bounds for agent tools (docs/compose.md, Agent tools / Bounds).
const (
	MaxToolCalls       = 6
	MaxToolResultBytes = 16 << 10
	MaxSearchTables    = 30

	maxToolArgBytes = 1024
	maxMCPConns     = 8
	maxSunPathBytes = 96
	// maxToolSessions caps the live session tokens: one per open Compose
	// box, so the cap is never reached in use; past it a new session runs
	// without tools.
	maxToolSessions = 256
	// closeGrace bounds how long Close waits for handlers once their
	// connections and contexts are cut.
	closeGrace = 100 * time.Millisecond
)

// Polling cadence for describe_table on a cache miss; tests shorten both.
var (
	describePollInterval = 250 * time.Millisecond
	describeWaitTimeout  = 5 * time.Second
)

// TableSearchHit is one cached catalog or loaded Explorer table returned by
// Host.SearchTables for the search_tables agent tool.
type TableSearchHit struct {
	Ref     string   // dotted path (project.dataset.table)
	Type    string   // TABLE, VIEW, MATERIALIZED_VIEW, EXTERNAL, SNAPSHOT, ...
	Columns []string // matching cached column names, if any
}

// toolTurn binds the active Compose turn's host, URI, cancellation context,
// and per-turn call budget to the tool server.
type toolTurn struct {
	ctx   context.Context
	uri   string
	host  Host
	calls atomic.Int32
}

// toolServer serves describe_table and search_tables over a user-private Unix
// socket. Each agent session gets its own random token in its MCP server's
// environment (mint); a call is served only for the turn bound to its
// token, so a late call from a stopped box's agent never reaches another
// box's turn, and a token is revoked when its box closes.
type toolServer struct {
	ln       net.Listener
	sockPath string
	tempDir  string // non-empty if we fell back to a short temp dir for sun_path
	log      *slog.Logger

	sem chan struct{}
	wg  sync.WaitGroup

	// done is cancelled by Close, which ends every handler's wait.
	done   context.Context
	cancel context.CancelFunc

	mu sync.RWMutex
	// sessions maps each live token to its session's bound turns, the
	// newest last; a turn is bound for the length of one prompt.
	sessions map[string][]*toolTurn
	conns    map[net.Conn]struct{}

	closeOnce sync.Once
}

func newToolServer(dir string, log *slog.Logger) (*toolServer, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}

	name, err := randomToken()
	if err != nil {
		return nil, err
	}

	sockName := "mcp-" + name[:12] + ".sock"
	sockPath := filepath.Join(dir, sockName)

	var tempDir string
	if len(sockPath) > maxSunPathBytes {
		if tempDir, err = os.MkdirTemp("", "bqimcp-"); err != nil {
			return nil, err
		}

		sockPath = filepath.Join(tempDir, sockName)
	}

	_ = os.Remove(sockPath)

	var lc net.ListenConfig

	ln, err := lc.Listen(context.Background(), "unix", sockPath)
	if err != nil {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}

		return nil, err
	}

	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)

		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}

		return nil, err
	}

	done, cancel := context.WithCancel(context.Background())

	s := &toolServer{
		ln: ln, sockPath: sockPath, tempDir: tempDir, log: log,
		sem:  make(chan struct{}, maxMCPConns),
		done: done, cancel: cancel,
		sessions: map[string][]*toolTurn{},
		conns:    map[net.Conn]struct{}{},
	}

	s.wg.Go(s.acceptLoop)

	return s, nil
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}

	return hex.EncodeToString(b[:]), nil
}

// mcpServer is the MCP server entry for the agent's sessions, without a
// token: withToken adds one per session.
func (s *toolServer) mcpServer(execPath string, extraArgs []string, extraEnv []acp.EnvVar) acp.MCPServer {
	args := append(slices.Clone(extraArgs), MCPFlag)
	env := append(slices.Clone(extraEnv), acp.EnvVar{Name: EnvMCPSock, Value: s.sockPath})

	return acp.MCPServer{
		Name:    MCPServerName,
		Command: execPath,
		Args:    args,
		Env:     env,
	}
}

// mint returns a new session token, or "" at maxToolSessions.
func (s *toolServer) mint() string {
	tok, err := randomToken()
	if err != nil {
		return ""
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.sessions) >= maxToolSessions {
		s.log.Warn("compose: too many agent sessions with tools; this one runs without them", "limit", maxToolSessions)

		return ""
	}

	s.sessions[tok] = nil

	return tok
}

// revoke ends a session token; its calls are refused from then on.
func (s *toolServer) revoke(tok string) {
	s.mu.Lock()
	delete(s.sessions, tok)
	s.mu.Unlock()
}

// withToken returns p with tok in the bqui MCP server's environment, or
// without that server when tok is "".
func withToken(p acp.SessionParams, tok string) acp.SessionParams {
	servers := make([]acp.MCPServer, 0, len(p.MCPServers))

	for _, srv := range p.MCPServers {
		if srv.Name == MCPServerName {
			if tok == "" {
				continue
			}

			srv.Env = append(slices.Clone(srv.Env), acp.EnvVar{Name: EnvMCPToken, Value: tok})
		}

		servers = append(servers, srv)
	}

	p.MCPServers = servers

	return p
}

// setTurn binds t to the session token tok for the length of a turn; a
// revoked or unknown token binds nothing.
func (s *toolServer) setTurn(tok string, t *toolTurn) {
	if t == nil {
		return
	}

	s.mu.Lock()
	if turns, ok := s.sessions[tok]; ok {
		s.sessions[tok] = append(turns, t)
	}
	s.mu.Unlock()
}

func (s *toolServer) clearTurn(tok string, t *toolTurn) {
	s.mu.Lock()
	if turns, ok := s.sessions[tok]; ok {
		s.sessions[tok] = slices.DeleteFunc(turns, func(cur *toolTurn) bool { return cur == t })
	}
	s.mu.Unlock()
}

// activeTurn returns the live turn bound to tok; ok is false for a token
// that was never minted or is revoked.
func (s *toolServer) activeTurn(tok string) (turn *toolTurn, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	turns, ok := s.sessions[tok]
	if !ok || tok == "" {
		return nil, false
	}

	for _, t := range slices.Backward(turns) {
		if t.ctx == nil || t.ctx.Err() == nil {
			return t, true
		}
	}

	return nil, true
}

// Close stops the listener, cuts open connections and ends handlers'
// waits, then waits at most closeGrace for the handlers. It never blocks
// on a client.
func (s *toolServer) Close() {
	s.closeOnce.Do(func() {
		_ = s.ln.Close()
		s.cancel()

		s.mu.Lock()
		for c := range s.conns {
			_ = c.SetDeadline(time.Now())
			_ = c.Close()
		}
		s.mu.Unlock()

		waited := make(chan struct{})

		go func() {
			s.wg.Wait()
			close(waited)
		}()

		select {
		case <-waited:
		case <-time.After(closeGrace):
			s.log.Warn("compose: tool socket handlers still running after close", "grace", closeGrace)
		}

		_ = os.Remove(s.sockPath)

		if s.tempDir != "" {
			_ = os.RemoveAll(s.tempDir)
		}
	})
}

// track records conn for Close; false means the server is closing and
// conn was closed.
func (s *toolServer) track(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.done.Err() != nil {
		_ = conn.Close()

		return false
	}

	s.conns[conn] = struct{}{}

	return true
}

func (s *toolServer) untrack(conn net.Conn) {
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()

	_ = conn.Close()
}

func (s *toolServer) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.log.Debug("compose: tool socket accept", "error", err)
			}

			return
		}

		select {
		case s.sem <- struct{}{}:
			s.wg.Go(func() {
				defer func() { <-s.sem }()

				s.serveConn(conn)
			})
		default:
			_ = conn.Close()
		}
	}
}

func (s *toolServer) serveConn(conn net.Conn) {
	if !s.track(conn) {
		return
	}
	defer s.untrack(conn)

	_ = conn.SetDeadline(time.Now().Add(ipcIOTimeout))

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 4<<10), maxIPCLineBytes)

	if !sc.Scan() {
		if errors.Is(sc.Err(), bufio.ErrTooLong) {
			s.log.Warn("compose: tool request over the limit; closed without a reply", "limit_kib", maxIPCLineBytes>>10)
		}

		return
	}

	var req ipcRequest
	if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
		return
	}

	turn, ok := s.activeTurn(req.Token)
	if !ok {
		s.log.Warn("compose: rejected unauthorized tool socket client")

		return
	}

	resp := s.dispatch(turn, req.Name, req.Arguments)
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}

	_, _ = conn.Write(append(b, '\n'))
}

func (s *toolServer) dispatch(turn *toolTurn, name string, rawArgs json.RawMessage) ipcResponse {
	if turn == nil || turn.host == nil {
		return ipcResponse{Text: "No active Compose turn.", IsError: true}
	}

	if turn.calls.Add(1) > MaxToolCalls {
		return ipcResponse{Text: "Tool limit reached; answer with what you have"}
	}

	switch name {
	case "describe_table":
		return s.describeTable(turn, rawArgs)
	case "search_tables":
		return s.searchTables(turn, rawArgs)
	default:
		return ipcResponse{Text: "Unknown tool: " + name, IsError: true}
	}
}

func (s *toolServer) describeTable(turn *toolTurn, rawArgs json.RawMessage) ipcResponse {
	var args struct {
		Table string `json:"table"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return ipcResponse{Text: "Invalid arguments: expected {\"table\": \"...\"}", IsError: true}
	}

	table := strings.Trim(strings.TrimSpace(args.Table), "`")
	if table == "" || len(table) > maxToolArgBytes || !strings.Contains(table, ".") {
		return ipcResponse{Text: "Provide a dotted table path such as project.dataset.table.", IsError: true}
	}

	ctx, cancel := context.WithTimeout(turn.ctx, describeWaitTimeout)
	defer cancel()

	stop := context.AfterFunc(s.done, cancel) // Close ends the wait
	defer stop()

	var (
		meta        *lsp.TableMetaInfo
		resolvedRef = table
	)

	for attempt := 0; ; attempt++ {
		callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
		res, err := turn.host.DocumentTables(callCtx, turn.uri, []string{table})

		callCancel()

		if err == nil {
			if ref, m := findDescribedTable(res, table); m != nil {
				resolvedRef, meta = ref, m

				break
			}
		}

		if ctx.Err() != nil {
			break
		}

		timer := time.NewTimer(describePollInterval)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}

		if ctx.Err() != nil {
			break
		}
	}

	if meta == nil {
		return ipcResponse{Text: fmt.Sprintf("-- table: %s  (schema not loaded)\n", table)}
	}

	out := renderTable("table", resolvedRef, meta)

	return ipcResponse{Text: capToolResult(out, "-- (truncated at 16 KiB)\n")}
}

// findDescribedTable matches table in bqpls/documentTables' reply. bqpls may
// qualify a 2-part dataset.table with the default project, so suffix matching
// and single-extra fallback handle resolved refs cleanly.
func findDescribedTable(res lsp.DocumentTablesResult, table string) (string, *lsp.TableMetaInfo) {
	want := strings.ToLower(table)
	suffix := "." + want

	for _, x := range res.Extra {
		if x.Meta != nil && strings.EqualFold(x.Ref, table) {
			return x.Ref, x.Meta
		}
	}

	for _, x := range res.Extra {
		if x.Meta != nil && strings.HasSuffix(strings.ToLower(x.Ref), suffix) {
			return x.Ref, x.Meta
		}
	}

	if len(res.Extra) == 1 && res.Extra[0].Meta != nil {
		return res.Extra[0].Ref, res.Extra[0].Meta
	}

	for _, t := range res.Tables {
		if t.Meta != nil && (strings.EqualFold(t.Ref, table) || strings.HasSuffix(strings.ToLower(t.Ref), suffix)) {
			return t.Ref, t.Meta
		}
	}

	return table, nil
}

func (s *toolServer) searchTables(turn *toolTurn, rawArgs json.RawMessage) ipcResponse {
	var args struct {
		Words string `json:"words"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return ipcResponse{Text: "Invalid arguments: expected {\"words\": \"...\"}", IsError: true}
	}

	words := strings.TrimSpace(args.Words)
	if words == "" || len(words) > maxToolArgBytes {
		return ipcResponse{Text: "Provide non-empty search words.", IsError: true}
	}

	ctx, cancel := context.WithTimeout(turn.ctx, 3*time.Second)
	defer cancel()

	stop := context.AfterFunc(s.done, cancel) // Close ends the wait
	defer stop()

	hits := turn.host.SearchTables(ctx, words)

	return ipcResponse{Text: FormatSearchTables(hits)}
}

// FormatSearchTables renders up to MaxSearchTables results bounded at
// MaxToolResultBytes, cutting cleanly at a table boundary with a note.
func FormatSearchTables(hits []TableSearchHit) string {
	dedup := dedupSearchHits(hits)
	if len(dedup) == 0 {
		return "No matching tables in local cache or loaded Explorer datasets."
	}

	const reserveNote = 64

	var (
		b       strings.Builder
		omitted int
	)

	for i, h := range dedup {
		if i >= MaxSearchTables {
			omitted = len(dedup) - i

			break
		}

		line := formatSearchHitLine(h)
		if b.Len()+len(line) > MaxToolResultBytes-reserveNote {
			omitted = len(dedup) - i

			break
		}

		b.WriteString(line)
	}

	if omitted > 0 {
		fmt.Fprintf(&b, "-- (%d more tables omitted)\n", omitted)
	}

	return b.String()
}

func dedupSearchHits(hits []TableSearchHit) []TableSearchHit {
	seen := make(map[string]int, len(hits))
	dedup := make([]TableSearchHit, 0, min(len(hits), MaxSearchTables))

	for _, h := range hits {
		ref := strings.Trim(strings.TrimSpace(h.Ref), "`")
		if ref == "" {
			continue
		}

		key := strings.ToLower(ref)
		if idx, ok := seen[key]; ok {
			mergeSearchHit(&dedup[idx], h)

			continue
		}

		seen[key] = len(dedup)
		dedup = append(dedup, TableSearchHit{Ref: ref, Type: h.Type, Columns: slices.Clone(h.Columns)})
	}

	return dedup
}

func mergeSearchHit(dst *TableSearchHit, src TableSearchHit) {
	if dst.Type == "" {
		dst.Type = src.Type
	}

	for _, col := range src.Columns {
		if !slices.Contains(dst.Columns, col) {
			dst.Columns = append(dst.Columns, col)
		}
	}
}

func formatSearchHitLine(h TableSearchHit) string {
	var line strings.Builder

	line.WriteString(h.Ref)

	if h.Type != "" {
		line.WriteString("  ")
		line.WriteString(h.Type)
	}

	if len(h.Columns) > 0 {
		cols := h.Columns
		if len(cols) > 20 {
			cols = cols[:20]
		}

		line.WriteString("  columns: ")
		line.WriteString(strings.Join(cols, ", "))
	}

	line.WriteByte('\n')

	return line.String()
}

func capToolResult(s, note string) string {
	if len(s) <= MaxToolResultBytes {
		return s
	}

	limit := MaxToolResultBytes - len(note)
	if limit <= 0 {
		return note
	}

	cut := strings.LastIndexByte(s[:limit], '\n')
	if cut > 0 {
		return s[:cut+1] + note
	}

	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}

	return s[:limit] + "\n" + note
}

// allowBquiTool permits session/request_permission only for bqui's own
// read-only MCP tools (describe_table, search_tables). It matches on the tool
// name and server identity, never on the title alone (docs/compose.md).
func allowBquiTool(req acp.PermissionRequest) bool {
	if req.ServerName == MCPServerName {
		if isBquiToolName(req.ToolName) {
			return true
		}

		if req.ToolName == "" {
			if rest, ok := strings.CutPrefix(req.Title, "@"+MCPServerName+"/"); ok {
				return isBquiToolName(rest)
			}
		}

		return false
	}

	if req.ServerName != "" {
		return false
	}

	// agy names MCP tools as mcp_<server>_<tool>.
	if rest, ok := strings.CutPrefix(req.ToolName, "mcp_"+MCPServerName+"_"); ok {
		return isBquiToolName(rest)
	}

	return false
}

func isBquiToolName(name string) bool {
	return name == "describe_table" || name == "search_tables"
}

// toolSubject returns the Compose box's progress line while an allowed tool
// call runs, or "" once it finishes.
func toolSubject(ev acp.ToolEvent) string {
	if ev.Status == "completed" || ev.Status == "failed" {
		return ""
	}

	tool := canonicalToolName(ev)

	switch tool {
	case "describe_table":
		var a struct {
			Table string `json:"table"`
		}
		if json.Unmarshal(ev.RawInput, &a) == nil {
			if t := strings.Trim(strings.TrimSpace(a.Table), "`"); t != "" {
				return "Looking up " + cutRunes(oneLine(t), 80) + "…"
			}
		}

		return "Looking up table schema…"
	case "search_tables":
		var a struct {
			Words string `json:"words"`
		}
		if json.Unmarshal(ev.RawInput, &a) == nil {
			if w := strings.TrimSpace(a.Words); w != "" {
				return "Searching tables for " + cutRunes(oneLine(w), 60) + "…"
			}
		}

		return "Searching tables…"
	default:
		if ev.Title != "" {
			return cutRunes(oneLine(ev.Title), 80) + "…"
		}

		return ""
	}
}

func canonicalToolName(ev acp.ToolEvent) string {
	for _, cand := range []string{ev.Name, ev.Title} {
		cand = strings.TrimPrefix(cand, "mcp_"+MCPServerName+"_")
		cand = strings.TrimPrefix(cand, "@"+MCPServerName+"/")
		if isBquiToolName(cand) {
			return cand
		}
	}

	return ""
}
