package compose

import (
	"context"
	"crypto/sha256"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/acp"
)

// Bounds of ghost-text completions through the Compose agent
// (docs/ghost-text.md, Bounds).
const (
	// GhostBeforeBytes and GhostAfterBytes bound the query text sent
	// before and after the cursor. The lines furthest from the cursor are
	// dropped whole.
	GhostBeforeBytes = 32 << 10
	GhostAfterBytes  = 8 << 10
	// GhostTablesBytes bounds the table block and GhostTempsBytes the temp
	// table statements; both drop whole lines from their end.
	GhostTablesBytes = 16 << 10
	GhostTempsBytes  = 16 << 10
	// MaxGhostPromptBytes bounds one request's text: the parts above and
	// the tags around them.
	MaxGhostPromptBytes = GhostBeforeBytes + GhostAfterBytes + GhostTablesBytes + GhostTempsBytes + 1<<10
	// MaxGhostReplyBytes bounds a reply as it streams; a longer one is
	// cancelled and shows nothing.
	MaxGhostReplyBytes = 16 << 10
	// GhostSessionTurns and GhostSessionBytes bound one session's
	// conversation, the requests and replies the agent keeps in its
	// context. A request that would pass either goes to a fresh session.
	GhostSessionTurns = 8
	GhostSessionBytes = 256 << 10
	// GhostCacheEntries bounds the answers kept; the oldest goes first.
	GhostCacheEntries = 20
	// GhostAlternatives bounds the completions one request asks for: an
	// explicit request (⌃\) asks for this many, which ⌃\ rotates through.
	GhostAlternatives = 4
	// GhostTimeout bounds one request: the wait for a session and the
	// turn. A cold CLI keeps starting after it, for the next request.
	GhostTimeout = 20 * time.Second
	// ghostOpenTimeout bounds starting the CLI, opening a session and
	// waiting for Kiro's model catalog.
	ghostOpenTimeout = acp.DefaultStartTimeout + catalogWait + 10*time.Second
	// ghostMaxBackoff bounds the pause after failures, as the
	// autocomplete API's does.
	ghostMaxBackoff = time.Minute
)

// ghostTurnTimeout is GhostTimeout for the turn alone; tests shorten it.
var ghostTurnTimeout = GhostTimeout

// Ghost text's reply tag, temp-table block and alternatives count.
const (
	ghostTag          = "completion"
	ghostTempsTag     = "temp_tables"
	ghostAlternatives = "alternatives"
)

// GhostRequest is the editor's context for one completion at the cursor.
type GhostRequest struct {
	// Before and After are the query text on each side of the cursor;
	// BuildGhost cuts them to GhostBeforeBytes and GhostAfterBytes.
	Before, After string
	// Tables is the table block (RenderTables) with the cursor's
	// statement first, and Temps the temp-table statements (GhostTemps).
	Tables, Temps string
	// Alternatives is how many different completions to ask for, at most
	// GhostAlternatives; 0 and 1 ask for one.
	Alternatives int
}

// GhostResult is the outcome of one completion request.
type GhostResult struct {
	// Texts are the different texts to insert at the cursor, best
	// first, at most the request's Alternatives; none when the agent had
	// nothing to suggest.
	Texts []string
	// Problem says why the request showed nothing, for the status bar:
	// "" after an answer, an empty answer or a cancel.
	Problem string
	// Blocked is set when Problem stops every request until the Compose
	// settings change or Compose is retried, such as a missing login.
	Blocked bool
}

// BuildGhost renders a completion request: the table block, the temp
// tables and the query around ⟦CURSOR⟧, each cut to its bound, then how
// many alternatives to write when the request asks for more than one.
func BuildGhost(r GhostRequest) string {
	var b strings.Builder

	block := func(tag, body string) {
		if body = strings.TrimSpace(body); body != "" {
			b.WriteString("<" + tag + ">\n" + body + "\n</" + tag + ">\n\n")
		}
	}

	block("tables", headLines(r.Tables, GhostTablesBytes))
	block(ghostTempsTag, headLines(r.Temps, GhostTempsBytes))
	b.WriteString("<query>\n" + ghostBefore(r.Before) + markCursor + ghostAfter(r.After) + "\n</query>\n")

	if n := ghostCount(r.Alternatives); n > 1 {
		b.WriteString("\n<" + ghostAlternatives + ">" + strconv.Itoa(n) + "</" + ghostAlternatives + ">\n")
	}

	return b.String()
}

// ghostCount is the number of completions a request with alternatives
// asks for: 1 to GhostAlternatives.
func ghostCount(alternatives int) int {
	return min(GhostAlternatives, max(1, alternatives))
}

// ghostBefore is the end of before, at most GhostBeforeBytes, starting at
// a line when it has to be cut.
func ghostBefore(before string) string {
	if len(before) <= GhostBeforeBytes {
		return before
	}

	cut := before[len(before)-GhostBeforeBytes:]
	if i := strings.IndexByte(cut, '\n'); i >= 0 {
		return cut[i+1:]
	}

	for len(cut) > 0 && !utf8.RuneStart(cut[0]) {
		cut = cut[1:]
	}

	return cut
}

// ghostAfter is the start of after, at most GhostAfterBytes, ending at a
// line when it has to be cut.
func ghostAfter(after string) string {
	if len(after) <= GhostAfterBytes {
		return after
	}

	if line, _, ok := strings.CutLast(after[:GhostAfterBytes], "\n"); ok {
		return line
	}

	n := GhostAfterBytes
	for n > 0 && !utf8.RuneStart(after[n]) {
		n--
	}

	return after[:n]
}

// headLines is the whole lines of s that fit in n bytes.
func headLines(s string, n int) string {
	if len(s) <= n {
		return s
	}

	if i := strings.LastIndexByte(s[:n], '\n'); i >= 0 {
		return s[:i+1]
	}

	return ""
}

// TempCreate is a temp table the script creates, with the 0-based
// indexes of the statements that create it.
type TempCreate struct {
	Name       string
	Statements []int
}

// GhostTemps renders the CREATE TEMP TABLE statements a completion needs:
// for each temp table the statement at the cursor names, the last
// statement before it that creates the table, when that statement starts
// above the text BuildGhost sends from before. The statements nearest the
// cursor come first within GhostTempsBytes, then print in script order.
// cursor is the cursor's position; stmts come from bqpls/statements.
func GhostTemps(stmts []lsp.StatementInfo, creates []TempCreate, cursor lsp.Position, before string) string {
	if len(stmts) == 0 {
		return ""
	}

	at := statementIndexAt(stmts, cursor)
	cur := stmts[at].Text

	from := cursor.Line - strings.Count(ghostBefore(before), "\n")

	var picked []int

	for _, c := range creates {
		last, start := -1, 0

		for i, st := range stmts[:at] {
			if slices.Contains(c.Statements, i) {
				last, start = i, st.Range.Start.Line
			}
		}

		if last < 0 || start >= from || slices.Contains(picked, last) || !namesTable(cur, c.Name) {
			continue
		}

		picked = append(picked, last)
	}

	slices.SortFunc(picked, func(a, b int) int { return b - a })

	size := 0
	kept := picked[:0]

	for _, i := range picked {
		if n := len(strings.TrimSpace(stmts[i].Text)) + 2; size+n <= GhostTempsBytes {
			size += n

			kept = append(kept, i)
		}
	}

	slices.Sort(kept)

	var b strings.Builder

	for _, i := range kept {
		text := strings.TrimSpace(stmts[i].Text)
		b.WriteString(text)

		if !strings.HasSuffix(text, ";") {
			b.WriteByte(';')
		}

		b.WriteByte('\n')
	}

	return b.String()
}

// statementIndexAt is the index of the statement holding cur, or of the
// last one before it, by editor.StatementIndexAt's rule; compose does not
// import the editor package, which embeds the page.
func statementIndexAt(stmts []lsp.StatementInfo, cur lsp.Position) int {
	before := func(a, b lsp.Position) bool {
		return a.Line < b.Line || (a.Line == b.Line && a.Character <= b.Character)
	}

	best := 0

	for i, s := range stmts {
		if !before(s.Range.Start, cur) {
			break
		}

		best = i

		if before(cur, s.Range.End) {
			return i
		}
	}

	return best
}

// namesTable reports whether sql names table as a whole word; BigQuery
// temp table names are case-sensitive.
func namesTable(sql, table string) bool {
	if table == "" {
		return false
	}

	re, err := regexp.Compile(`(^|[^\w])` + regexp.QuoteMeta(table) + `($|[^\w])`)

	return err == nil && re.MatchString(sql)
}

// ParseGhost reads the texts to insert from a reply: the contents of its
// first n <completion> tags (at least one), in order, without empty ones
// and repeats. Each loses stray markers and a Markdown fence. A newline
// the model put at either end for layout is dropped when it would only
// add an empty line: after a cursor that starts its line, or before text
// after the cursor that starts a line. A reply without a closed tag, or
// with only whitespace in its tags, inserts nothing.
func ParseGhost(reply, before, after string, n int) []string {
	var out []string

	for rest := reply; len(out) < max(1, n); {
		var body string

		var ok bool

		if _, rest, ok = strings.Cut(rest, "<"+ghostTag+">"); !ok {
			break
		}

		if body, rest, ok = strings.Cut(rest, "</"+ghostTag+">"); !ok {
			break
		}

		if text := ghostText(body, before, after); text != "" && !slices.Contains(out, text) {
			out = append(out, text)
		}
	}

	return out
}

// ghostText cleans one <completion> tag's content (ParseGhost).
func ghostText(body, before, after string) string {
	body = unfence(markers.Replace(body))
	if strings.TrimSpace(body) == "" {
		return ""
	}

	line := before[strings.LastIndexByte(before, '\n')+1:]
	if strings.TrimSpace(line) == "" {
		body = strings.TrimPrefix(body, "\n")
	}

	if after == "" || strings.HasPrefix(after, "\n") {
		body = strings.TrimSuffix(body, "\n")
	}

	return body
}

// Ghost runs ghost-text completions on the Compose agent's warm CLI, in a
// session of its own with the completion brief and no tools, apart from
// every Compose box. The session uses Compose's model at GhostEffort
// (ghostPick); the Compose settings are never written. It is safe for concurrent use; Complete blocks and
// never runs on the main thread.
type Ghost struct {
	svc  *Service
	slot chan struct{} // one request at a time

	mu      sync.Mutex
	gen     int // the service generation of the state below
	cur     *ghostSession
	opening *ghostOpen
	cache   []ghostEntry
	blocked string
	backoff time.Duration
	retryAt time.Time
	busy    bool
	idle    *time.Timer
}

// ghostSession is one completion session and how much it holds.
type ghostSession struct {
	sess      *acp.Session
	launch    Launch
	turns     int
	bytes     int
	briefSent bool
}

// ghostOpen is a session being opened in the background, so a request
// that gives up does not stop a cold CLI from starting.
type ghostOpen struct {
	done chan struct{}
	s    *ghostSession
	p    Profile
	err  error
}

type ghostEntry struct {
	key   [sha256.Size]byte
	texts []string
}

// NewGhost returns ghost text through svc's agents.
func NewGhost(svc *Service) *Ghost {
	return &Ghost{svc: svc, slot: make(chan struct{}, 1)}
}

// errGhostTooLong ends a reply over MaxGhostReplyBytes.
var errGhostTooLong = errors.New("the suggestion is over 16 KiB")

// errGhostNoTag is a reply with text but no <completion> tag: the agent
// did not follow the brief, which differs from having nothing to suggest.
var errGhostNoTag = errors.New("the agent replied without a suggestion tag")

// Complete asks for the text to insert at the cursor. It waits for the
// previous request to end or for ctx to expire; a cancelled ctx sends
// session/cancel and returns at once. explicit requests skip the pause
// after failures.
func (g *Ghost) Complete(ctx context.Context, r GhostRequest, explicit bool) GhostResult {
	select {
	case g.slot <- struct{}{}:
		defer func() { <-g.slot }()
	case <-ctx.Done():
		return GhostResult{}
	}

	if ctx.Err() != nil {
		return GhostResult{}
	}

	text := BuildGhost(r)
	key := sha256.Sum256([]byte(text))

	g.mu.Lock()
	g.syncLocked()

	if g.blocked != "" {
		defer g.mu.Unlock()

		return GhostResult{Problem: g.blocked, Blocked: true}
	}

	for _, e := range g.cache {
		if e.key == key {
			g.mu.Unlock()

			return GhostResult{Texts: e.texts}
		}
	}

	if !explicit && time.Now().Before(g.retryAt) {
		g.mu.Unlock()

		return GhostResult{}
	}

	g.busy = true
	if g.idle != nil {
		g.idle.Stop()
	}
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		g.busy = false
		g.armIdleLocked()
		g.mu.Unlock()
	}()

	s, p, err := g.session(ctx, len(text))
	if err == nil {
		var answer []string

		answer, err = g.turn(ctx, s, text, r)
		if err == nil {
			g.mu.Lock()
			g.backoff, g.retryAt = 0, time.Time{}

			if len(g.cache) == GhostCacheEntries {
				g.cache = slices.Delete(g.cache, 0, 1)
			}

			g.cache = append(g.cache, ghostEntry{key, answer})
			g.mu.Unlock()

			return GhostResult{Texts: answer}
		}

		p = s.launch.Profile
	}

	return g.fail(ctx, p, err)
}

// syncLocked drops the session and the failure of an older service
// generation: the settings changed, Compose was retried or its agents
// were stopped.
func (g *Ghost) syncLocked() {
	gen := g.svc.generation()
	if gen == g.gen {
		return
	}

	g.gen = gen
	g.retireLocked()
	g.blocked, g.backoff, g.retryAt = "", 0, time.Time{}
}

// retireLocked closes the current session in the background.
func (g *Ghost) retireLocked() {
	if g.cur != nil {
		closeSession(g.cur.sess)
		g.cur = nil
	}
}

// session returns a session with room for size more bytes, opening one
// when needed. The open goes on in the background when ctx ends first.
func (g *Ghost) session(ctx context.Context, size int) (*ghostSession, Profile, error) {
	g.mu.Lock()

	if s := g.cur; s != nil && (!s.sess.Agent().Alive() || s.turns >= GhostSessionTurns || s.bytes+size > GhostSessionBytes) {
		g.retireLocked()
	}

	if s := g.cur; s != nil {
		g.mu.Unlock()

		return s, s.launch.Profile, nil
	}

	op := g.opening
	if op == nil {
		op = g.startOpenLocked()
	}
	g.mu.Unlock()

	select {
	case <-op.done:
	case <-ctx.Done():
		return nil, op.p, ctx.Err()
	}

	if op.err != nil {
		return nil, op.p, op.err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.cur != op.s {
		// Dropped since: the settings changed while it opened.
		return nil, op.p, &acp.Error{Kind: acp.KindCanceled, Message: "settings changed"}
	}

	return op.s, op.p, nil
}

// startOpenLocked opens a session in the background; the result becomes
// the current session unless the service generation moved meanwhile.
func (g *Ghost) startOpenLocked() *ghostOpen {
	op := &ghostOpen{done: make(chan struct{})}
	g.opening = op
	gen := g.gen

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ghostOpenTimeout)
		defer cancel()

		sess, l, _, err := g.svc.openSession(ctx, "", func(l Launch) acp.SessionParams { return l.Complete }, ghostPick)

		g.mu.Lock()
		op.p, op.err = l.Profile, err

		if g.opening == op {
			g.opening = nil
		}

		switch {
		case err != nil:
		case gen != g.gen || g.svc.generation() != gen:
			closeSession(sess)
		default:
			op.s = &ghostSession{sess: sess, launch: l}
			g.retireLocked()
			g.cur = op.s
			g.armIdleLocked()
		}
		g.mu.Unlock()

		close(op.done)
	}()

	return op
}

// turn sends one request and parses the reply.
func (g *Ghost) turn(ctx context.Context, s *ghostSession, text string, r GhostRequest) ([]string, error) {
	g.mu.Lock()

	if s.launch.BriefInPrompt && !s.briefSent {
		text = CompleteBrief(g.svc.rulesText()) + "\n" + text
		s.briefSent = true
	}

	s.turns++
	s.bytes += len(text)
	g.mu.Unlock()

	tctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	got := 0
	opts := acp.PromptOptions{
		Total: ghostTurnTimeout,
		OnText: func(chunk string) {
			if got += len(chunk); got > MaxGhostReplyBytes {
				cancel(errGhostTooLong)
			}
		},
	}

	res, err := s.sess.Prompt(tctx, []acp.ContentBlock{acp.Text(text)}, opts)

	g.mu.Lock()
	s.bytes += len(res.Text)
	// Rotate now, so the next request finds a fresh session.
	if g.cur == s && (s.turns >= GhostSessionTurns || s.bytes+MaxGhostPromptBytes > GhostSessionBytes) {
		g.retireLocked()

		if g.opening == nil && g.svc.Settings().KeepWarm != 0 {
			g.startOpenLocked()
		}
	}
	g.mu.Unlock()

	// The effort as the settings name it, so Codex's gpt-9-mini[low]
	// logs "low" too.
	_, effort := SettingModel(s.sess.Models(), sessionPick(s.sess))
	g.svc.log.InfoContext(ctx, "compose: ghost", "agent", s.launch.Profile.Key,
		"model", s.sess.CurrentModel(), "effort", effort, "first_text", res.FirstText.Round(time.Millisecond),
		"total", res.Elapsed.Round(time.Millisecond), "bytes", len(text), "reply", len(res.Text), "error", err)

	var ae *acp.Error

	switch {
	case errors.Is(context.Cause(tctx), errGhostTooLong):
		return nil, errGhostTooLong
	case errors.As(err, &ae) && ae.Kind == acp.KindEmpty:
		return nil, nil
	case err != nil:
		return nil, err
	}

	g.svc.log.DebugContext(ctx, "compose: ghost reply", "agent", s.launch.Profile.Key, "text", res.Text)

	texts := ParseGhost(res.Text, r.Before, r.After, ghostCount(r.Alternatives))
	if len(texts) == 0 && strings.TrimSpace(res.Text) != "" && !strings.Contains(res.Text, "<"+ghostTag+">") {
		g.svc.log.InfoContext(ctx, "compose: ghost reply without a completion tag", "agent", s.launch.Profile.Key,
			"reply", cutRunes(oneLine(res.Text), 200))

		return nil, errGhostNoTag
	}

	return texts, nil
}

// fail turns a failure into the result. A cancel says nothing. A failure
// that only settings or a login can fix blocks every request until the
// service generation moves; any other pauses automatic requests for 1 s,
// doubling to a minute, as the autocomplete API does.
func (g *Ghost) fail(ctx context.Context, p Profile, err error) GhostResult {
	var ae *acp.Error

	isAcp := errors.As(err, &ae)
	block := errors.Is(err, ErrOff) || errors.Is(err, ErrNoCLI) ||
		isAcp && (ae.Kind == acp.KindAuth || ae.Kind == acp.KindNotFound || ae.Kind == acp.KindNotACP || ae.Kind == acp.KindUnavailable)

	problem := failureText(p, err)

	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return GhostResult{} // a keystroke or a document switch
	case errors.Is(ctx.Err(), context.DeadlineExceeded), isAcp && ae.Kind == acp.KindTimeout:
		problem = "No suggestion within " + GhostTimeout.String()
	case isAcp && ae.Kind == acp.KindCanceled:
		return GhostResult{} // the settings changed meanwhile
	case errors.Is(err, ErrOff):
		problem = "The Compose agent is off"
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	switch {
	case block:
		g.blocked = problem
		g.retireLocked()

		return GhostResult{Problem: problem, Blocked: true}
	case errors.Is(err, errGhostTooLong), errors.Is(err, errGhostNoTag):
	default:
		g.backoff = min(ghostMaxBackoff, max(time.Second, 2*g.backoff))
		g.retryAt = time.Now().Add(g.backoff)
	}

	return GhostResult{Problem: problem}
}

// armIdleLocked closes the session once it has been idle for the
// keep_warm setting, so an idle ghost-text session never keeps the CLI
// running past it; keep_warm 0 closes it after each request.
func (g *Ghost) armIdleLocked() {
	if g.idle != nil {
		g.idle.Stop()
	}

	if g.cur == nil || g.busy {
		return
	}

	d := g.svc.Settings().KeepWarm
	if d <= 0 {
		g.retireLocked()

		return
	}

	g.idle = time.AfterFunc(d, func() {
		g.mu.Lock()
		defer g.mu.Unlock()

		if !g.busy {
			g.retireLocked()
		}
	})
}
