package compose

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulourio/bqui/internal/acp"
	"github.com/paulourio/bqui/internal/fsbound"
)

// MaxTurns caps the turns of one box: the first request, refinements and
// the automatic retry.
const MaxTurns = 10

// ErrTurns is the box's text past MaxTurns.
const ErrTurns RequestError = "This box reached 10 turns. Close it and start a fresh one."

// closeTimeout bounds deleting a session when its box closes.
const closeTimeout = 5 * time.Second

// Service runs Compose for the app: the binary lookup, one supervisor per
// profile (each a warm CLI process) and the sessions of open boxes. It is
// safe for concurrent use; every method that talks to a CLI may block and
// never runs on the main thread.
type Service struct {
	dir     string
	log     *slog.Logger
	finder  *Finder
	mcpExec string
	mcpArgs []string
	mcpEnv  []acp.EnvVar

	mu       sync.Mutex
	settings Settings
	rules    string
	running  map[string]*running // by profile key
	tools    *toolServer         // authenticated Unix socket for MCP helper; nil when off
	// models are the models each profile's last session offered, and
	// lastKey the profile of the last box, for the status bar's menu.
	failures map[string]string // why each profile's CLI did not start
	models   map[string][]acp.Model
	current  map[string]Pick // the model each profile's last session used
	lastKey  string
	onChange func()
	// gen counts settings changes, resets and stops: a ghost-text session
	// or failure from an older generation is dropped.
	gen int
	// stopDone is closed when the latest background stop (stopLater) ends.
	stopDone chan struct{}

	claimMu sync.Mutex
	active  *activeClaim
}

type activeClaim struct {
	discard func()
}

func (s *Service) claimActive(c *activeClaim) {
	if c == nil {
		return
	}

	s.claimMu.Lock()

	prev := s.active
	if prev == c {
		s.claimMu.Unlock()

		return
	}

	s.active = c
	s.claimMu.Unlock()

	if prev != nil && prev.discard != nil {
		prev.discard()
	}
}

func (s *Service) releaseActive(c *activeClaim) {
	if c == nil {
		return
	}

	s.claimMu.Lock()
	if s.active == c {
		s.active = nil
	}
	s.claimMu.Unlock()
}

// running is a prepared profile and its supervisor.
type running struct {
	launch Launch
	sup    *acp.Supervisor
}

// ServiceOptions configures a Service.
type ServiceOptions struct {
	// Dir is bqui's folder for the CLIs, os.UserCacheDir()/bqui/compose.
	Dir    string
	Logger *slog.Logger
	// Finder looks up binaries; nil uses a default one.
	Finder *Finder
	// MCPExecutable overrides the binary passed to agents for --compose-mcp;
	// empty uses os.Executable(). MCPArgs and MCPEnv are prepended to the
	// helper's args/env (used by tests to dispatch RunMCP from a test binary).
	MCPExecutable string
	MCPArgs       []string
	MCPEnv        []acp.EnvVar
}

// NewService returns a Service with the default settings.
func NewService(o ServiceOptions) *Service {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}

	if o.Finder == nil {
		o.Finder = &Finder{}
	}

	return &Service{
		dir: o.Dir, log: o.Logger, finder: o.Finder,
		mcpExec: o.MCPExecutable, mcpArgs: slices.Clone(o.MCPArgs), mcpEnv: slices.Clone(o.MCPEnv),
		settings: DefaultSettings(), running: map[string]*running{},
	}
}

// Configure applies [ui.compose] and the rules file's text. A change stops
// the running CLIs; the next Compose starts the new ones. A change of
// models only keeps them: each session selects its model when it opens,
// so a model picked in a box or the status bar never stops the CLI that
// box runs on.
func (s *Service) Configure(set Settings, rules string) {
	s.mu.Lock()

	if reflect.DeepEqual(set, s.settings) && rules == s.rules {
		s.mu.Unlock()

		return
	}

	off := set.Agent == AgentOff && s.settings.Agent != AgentOff
	restart := rules != s.rules || !reflect.DeepEqual(withoutModels(set), withoutModels(s.settings))
	s.settings, s.rules = set, rules
	s.gen++

	var (
		old      map[string]*running
		oldTools *toolServer
	)

	if restart {
		old = s.running
		s.running = map[string]*running{}

		if !set.Tools || off {
			oldTools = s.tools
			s.tools = nil
		}
	}
	s.mu.Unlock()

	if restart {
		s.finder.Reset()
	}

	s.stopLater(old, oldTools)

	if off {
		go debug.FreeOSMemory()
	}

	s.mu.Lock()
	notify := s.onChange
	s.mu.Unlock()

	if notify != nil {
		notify()
	}
}

// withoutModels is set with every agent's model and effort cleared: what
// the running CLIs depend on.
func withoutModels(set Settings) Settings {
	agents := make(map[string]AgentSettings, len(set.Agents))
	for k, a := range set.Agents {
		a.Model, a.Effort = "", ""
		agents[k] = a
	}

	set.Agents = agents

	return set
}

// AgentStatus is one running agent CLI.
type AgentStatus struct {
	Key, Name string
	Pid       int
	// Bytes is the resident memory of its process tree, 0 when unknown.
	Bytes int64
}

// Agents lists the agent CLIs running now, with their memory. It runs
// ps, so it never runs on the main thread.
func (s *Service) Agents(ctx context.Context) []AgentStatus {
	s.mu.Lock()

	var out []AgentStatus

	for key, r := range s.running {
		if pid := r.sup.Pid(); pid != 0 {
			out = append(out, AgentStatus{Key: key, Name: r.launch.Profile.Name, Pid: pid})
		}
	}
	s.mu.Unlock()

	if len(out) == 0 {
		return nil
	}

	roots := make([]int, len(out))
	for i, a := range out {
		roots[i] = a.Pid
	}

	if rss, err := treeRSS(ctx, roots); err == nil {
		for i := range out {
			out[i].Bytes = rss[out[i].Pid]
		}
	}

	slices.SortFunc(out, func(a, b AgentStatus) int { return strings.Compare(a.Key, b.Key) })

	return out
}

// StopAgents stops every agent CLI now and returns the freed memory to
// the system; the next box starts its CLI again. Boxes in use fail as if
// their CLI had died.
func (s *Service) StopAgents() {
	s.mu.Lock()
	old := s.running
	s.running = map[string]*running{}
	s.gen++
	s.mu.Unlock()

	s.stopLater(old, nil)

	go debug.FreeOSMemory()
}

// stopLater stops old's CLIs and closes tools in the background: a CLI
// gets up to acp.TermGrace to exit, too long for the main thread, where
// Configure and StopAgents run. prepared waits for these stops, so a
// profile's folder is laid out again only after its old CLI is gone.
func (s *Service) stopLater(old map[string]*running, tools *toolServer) {
	if len(old) == 0 && tools == nil {
		return
	}

	done := make(chan struct{})

	s.mu.Lock()
	prev := s.stopDone
	s.stopDone = done
	s.mu.Unlock()

	go func() {
		defer close(done)

		if prev != nil {
			<-prev
		}

		for _, r := range old {
			r.sup.Stop()
		}

		if tools != nil {
			tools.Close()
		}
	}()
}

// waitStops waits for the background stops started so far.
func (s *Service) waitStops() {
	s.mu.Lock()
	done := s.stopDone
	s.mu.Unlock()

	if done != nil {
		<-done
	}
}

// rulesText is the user's rules file's text.
func (s *Service) rulesText() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.rules
}

// generation is the count of settings changes, resets and stops.
func (s *Service) generation() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.gen
}

// Settings returns the settings in use.
func (s *Service) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.settings
}

// Reset is Retry after a failure: lookups run again, and each profile is
// prepared and started afresh, which also clears the restart limit.
func (s *Service) Reset() {
	s.mu.Lock()
	old := s.running
	s.running = map[string]*running{}
	s.gen++
	s.mu.Unlock()

	s.finder.Reset()
	s.stopLater(old, nil) // Retry runs on the main thread
}

// Stop stops every CLI and closes the MCP tool socket, at quit.
func (s *Service) Stop() {
	s.Reset()
	s.waitStops()

	s.mu.Lock()
	ts := s.tools
	s.tools = nil
	s.mu.Unlock()

	if ts != nil {
		ts.Close()
	}
}

// BindTurn connects the box's turn host, URI and context to the MCP tool
// server with a fresh per-turn call counter, for calls carrying the box's
// session token. The returned function clears the binding when the turn
// finishes; calls between turns find no turn.
func (b *Box) BindTurn(ctx context.Context, uri string, host Host) func() {
	if b.tools == nil || b.toolToken == "" || host == nil {
		return func() {}
	}

	t := &toolTurn{ctx: ctx, uri: uri, host: host}
	b.tools.setTurn(b.toolToken, t)

	return func() { b.tools.clearTurn(b.toolToken, t) }
}

func (s *Service) mcpExecutable() string {
	if s.mcpExec != "" {
		return s.mcpExec
	}

	p, err := os.Executable()
	if err != nil {
		return ""
	}

	return p
}

// ensureToolsLocked returns the MCPServer descriptor when tools are enabled,
// starting the Unix socket listener lazily. Caller holds s.mu.
func (s *Service) ensureToolsLocked() *acp.MCPServer {
	if !s.settings.Tools {
		return nil
	}

	execPath := s.mcpExecutable()
	if execPath == "" {
		return nil
	}

	if s.tools == nil {
		ts, err := newToolServer(s.dir, s.log)
		if err != nil {
			s.log.Warn("compose: tool socket failed; running without agent tools", "error", err)

			return nil
		}

		s.tools = ts
	}

	srv := s.tools.mcpServer(execPath, s.mcpArgs, s.mcpEnv)

	return &srv
}

// Resolve picks the profile to use: key names one ("kiro", "agy", a
// configured agent) for "Use agy", or "" follows the agent setting. It
// returns the binary's path.
func (s *Service) Resolve(ctx context.Context, key string) (Profile, string, error) {
	set := s.Settings()
	if key != "" {
		set.Agent = key
	}

	if set.Agent == AgentOff {
		return Profile{}, "", ErrOff
	}

	candidates := Candidates(set)
	for _, p := range candidates {
		if path := s.finder.Find(ctx, p); path != "" {
			return p, path, nil
		}
	}

	if set.Agent == AgentAuto {
		return Profile{}, "", ErrNoCLI
	}

	return candidates[0], "", &acp.Error{Kind: acp.KindNotFound, Agent: candidates[0].Command[0]}
}

// Available lists the keys of profiles whose binary is found, for the
// box's "Use agy" action. It may run the login-shell lookup.
func (s *Service) Available(ctx context.Context) []string {
	set := s.Settings()
	set.Agent = AgentAuto

	var out []string

	for _, p := range Candidates(set) {
		if s.finder.Find(ctx, p) != "" {
			out = append(out, p.Key)
		}
	}

	return out
}

// Open starts the profile's CLI if needed, creates a session for one box,
// and selects the model. It is called when the box opens, so a missing
// login shows while the user types.
func (s *Service) Open(ctx context.Context, key string) (*Box, error) {
	b, p, err := s.open(ctx, key)
	s.noteStart(ctx, p, err)

	return b, err
}

// noteStart records whether the profile's CLI could start, for the
// status bar's ✕; a success clears it. A cancel by the caller says
// nothing, and Compose turned off is not a failure.
func (s *Service) noteStart(ctx context.Context, p Profile, err error) {
	if ctx.Err() != nil || errors.Is(err, ErrOff) {
		return
	}

	key := p.Key
	if key == "" {
		key = AgentAuto // no profile resolved: "auto" found no CLI
	}

	s.mu.Lock()
	if s.failures == nil {
		s.failures = map[string]string{}
	}

	if err != nil {
		s.failures[key] = failureText(p, err)
	} else {
		delete(s.failures, key)
		delete(s.failures, AgentAuto)
	}

	notify := s.onChange
	s.mu.Unlock()

	if notify != nil && err != nil {
		notify() // a success notifies from open, with its models
	}
}

// failureText is the status bar's short reason a CLI could not start.
func failureText(p Profile, err error) string {
	var ae *acp.Error

	switch {
	case errors.Is(err, ErrNoCLI):
		return "No agent found"
	case errors.As(err, &ae) && ae.Kind == acp.KindAuth:
		return p.Name + " isn't logged in"
	default:
		return cutRunes(oneLine(err.Error()), 120)
	}
}

func (s *Service) open(ctx context.Context, key string) (*Box, Profile, error) {
	// The session's MCP server gets its own token (toolServer.mint), revoked
	// when the box closes or the session fails to open.
	var (
		ts  *toolServer
		tok string
	)

	pick := func(l Launch) acp.SessionParams {
		if len(l.Session.MCPServers) == 0 {
			return l.Session
		}

		s.mu.Lock()
		ts = s.tools
		s.mu.Unlock()

		if ts != nil {
			tok = ts.mint()
		}

		return withToken(l.Session, tok)
	}

	sess, l, warning, err := s.openSession(ctx, key, pick, nil)
	if err != nil {
		if tok != "" {
			ts.revoke(tok)
		}

		return nil, l.Profile, err
	}

	b := &Box{svc: s, launch: l, sess: sess, Warning: warning, tools: ts, toolToken: tok}
	p := l.Profile

	s.mu.Lock()
	if s.models == nil {
		s.models, s.current = map[string][]acp.Model{}, map[string]Pick{}
	}

	s.current[p.Key] = sessionPick(sess)

	if ms := sess.Models(); len(ms) > 0 {
		s.models[p.Key] = slices.Clone(ms[:min(len(ms), maxModels)])
	}

	s.lastKey = p.Key
	notify := s.onChange
	s.mu.Unlock()

	if notify != nil {
		notify()
	}

	return b, p, nil
}

// openSession resolves the profile, starts its CLI if needed, and opens a
// session with the params pick chooses from the launch, its config options
// set and the profile's model selected. adjust, when set, changes that
// pick, or the agent's own model when the profile names none, before it
// is selected: ghost text lowers the effort (ghostPick). A model the
// agent does not offer is a warning, not an error. The launch's profile is set on failure too,
// once resolved.
func (s *Service) openSession(ctx context.Context, key string, pick func(Launch) acp.SessionParams, adjust func([]acp.Model, Pick) Pick) (*acp.Session, Launch, string, error) {
	p, path, err := s.Resolve(ctx, key)
	if err != nil {
		return nil, Launch{Profile: p}, "", err
	}

	r, err := s.prepared(p, path)
	if err != nil {
		return nil, Launch{Profile: p}, "", err
	}

	l := r.launch

	params := pick(l)

	sess, err := r.sup.Open(ctx, params)
	if err != nil {
		return nil, l, "", err
	}

	// An agent without the systemPrompt capability, such as an older
	// codex-acp, gets the brief in the session's first prompt instead.
	if params.SystemPrompt != "" && !sess.HasSystemPrompt() {
		l.BriefInPrompt = true
	}

	// The config options go first: Kiro 3.8.0 lists its models only in
	// their replies, and the model is chosen from that list.
	for _, kv := range l.Config {
		if err := sess.SetConfigOption(ctx, kv[0], kv[1]); err != nil {
			s.log.WarnContext(ctx, "compose: config option", "agent", p.Key, "option", kv[0], "error", err)
		}
	}

	var warning string

	if want := wantPick(ctx, sess, p, adjust); want.Model != "" {
		if err := selectPick(ctx, sess, want); err != nil {
			var ae *acp.Error
			if !errors.As(err, &ae) || ae.Kind != acp.KindModel {
				closeSession(sess)

				return nil, l, "", err
			}

			warning = ae.Error()
		}
	}

	return sess, l, warning, nil
}

// wantPick is the pick a new session selects: the profile's model, or
// the agent's own when the profile names none, changed by adjust when
// set. Model is "" when nothing is to be selected.
func wantPick(ctx context.Context, sess *acp.Session, p Profile, adjust func([]acp.Model, Pick) Pick) Pick {
	var want Pick

	models := sess.Models()

	if p.Model != "" {
		if _, ok := ResolveModel(models, p.Model, p.Effort); !ok && len(models) <= 1 {
			// Kiro lists only its current model until its catalog loads,
			// then sends the catalog as a config update.
			models = sess.WaitModels(ctx, catalogWait)
		}

		want = profileModel(models, p)
	}

	if adjust != nil {
		if want.Model == "" {
			want = sessionPick(sess)
		}

		want = adjust(models, want)
	}

	return want
}

// closeSession deletes a session in the background; the CLI stays warm.
func closeSession(sess *acp.Session) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
		defer cancel()

		sess.Close(ctx)
	}()
}

// maxModels bounds the models remembered per profile for the menu.
const maxModels = 64

// catalogWait bounds how long a box waits for an agent that lists one
// model or none to send its model catalog, before it selects what it can
// and warns. Kiro fetches the catalog over the network after the session
// starts.
const catalogWait = 5 * time.Second

// SetOnChange sets fn to run after a box opens or the settings change,
// when the status bar's Compose menu may read differently. fn runs on
// the caller's goroutine.
func (s *Service) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// prepared returns the profile's supervisor, laying out its folder on
// first use. The folder is not touched again while the CLI may run.
func (s *Service) prepared(p Profile, path string) (*running, error) {
	s.waitStops()

	s.mu.Lock()

	if r, ok := s.running[p.Key]; ok && r.launch.Command.Path == path {
		s.mu.Unlock()

		return r, nil
	}

	mcpSrv := s.ensureToolsLocked()

	l, err := PrepareWithMCP(p, path, s.dir, Briefs{Compose: BriefWithTools(s.rules, mcpSrv != nil), Complete: CompleteBrief(s.rules)}, mcpSrv)
	if err != nil {
		s.mu.Unlock()

		return nil, fmt.Errorf("compose folder: %w", err)
	}

	s.log.Info("compose: agent", "profile", p.Key, "command", append([]string{path}, l.Command.Args...))

	idle := s.settings.KeepWarm
	if idle == 0 {
		idle = acp.StopWhenIdle
	}

	r := &running{launch: l, sup: acp.NewSupervisor(acp.SupervisorConfig{
		Command:     l.Command,
		Options:     acp.Options{Logger: s.log, ClientName: "bqui"},
		IdleTimeout: idle,
	})}
	old := s.running[p.Key]
	s.running[p.Key] = r
	s.mu.Unlock()

	if old != nil {
		old.sup.Stop()
	}

	return r, nil
}

// Box is one Compose box's session: its turns share the conversation.
type Box struct {
	svc    *Service
	launch Launch
	sess   *acp.Session
	// tools and toolToken are the tool server and the session's token
	// there; nil and "" when the session has no tools.
	tools     *toolServer
	toolToken string
	// Warning is a problem that did not stop the box, such as a model the
	// agent does not offer.
	Warning string

	mu        sync.Mutex
	turns     int
	prompt    Prompt
	briefSent bool
	closed    bool

	// modelMu is held while the model switches, and guards the session's
	// current model: a turn starting meanwhile waits for the switch.
	modelMu sync.Mutex
}

// Profile is the box's agent profile.
func (b *Box) Profile() Profile { return b.launch.Profile }

// Model is the model in use, as the agent names it, with its level when
// the agent takes one through its effort option, such as
// "claude-haiku-5.5 (High)".
func (b *Box) Model() string {
	b.modelMu.Lock()
	defer b.modelMu.Unlock()

	return pickName(b.sess.Models(), sessionPick(b.sess))
}

// ModelID is the ID of the model in use, "" when the agent reports none.
func (b *Box) ModelID() string {
	b.modelMu.Lock()
	defer b.modelMu.Unlock()

	return b.sess.CurrentModel()
}

// Effort is the level of the model in use when the agent takes one
// through its effort option (Kiro), else "".
func (b *Box) Effort() string {
	b.modelMu.Lock()
	defer b.modelMu.Unlock()

	return b.sess.CurrentEffort()
}

// sessionPick is the session's model and level.
func sessionPick(sess *acp.Session) Pick {
	return Pick{Model: sess.CurrentModel(), Effort: sess.CurrentEffort()}
}

// selectPick selects p's model, unless the session already uses it, then
// p's level when the model takes one.
func selectPick(ctx context.Context, sess *acp.Session, p Pick) error {
	if p.Model != sess.CurrentModel() {
		if err := sess.SelectModel(ctx, p.Model); err != nil {
			return err
		}
	}

	if p = normalize(sess.Models(), p); p.Effort != "" && p.Effort != sess.CurrentEffort() {
		return sess.SelectEffort(ctx, p.Effort)
	}

	return nil
}

// Models lists the models the box's session offers, from at most
// maxModels of the agent's IDs, grouped by effort level.
func (b *Box) Models() []ModelChoice {
	ms := b.sess.Models()
	fams := Families(ms[:min(len(ms), maxModels)])
	out := make([]ModelChoice, 0, len(fams))

	for _, f := range fams {
		out = append(out, ModelChoice(f))
	}

	return out
}

// SettingModel is what [ui.compose.agents.<agent>] stores for a pick
// (see SettingModel), from the models the agent's last session offered.
func (s *Service) SettingModel(agent string, p Pick) (model, effort string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return SettingModel(s.models[agent], p)
}

// SelectModel switches the box's session to pick p; the conversation
// goes on with it. The status bar's segment learns the change.
func (b *Box) SelectModel(ctx context.Context, p Pick) error {
	b.modelMu.Lock()
	err := selectPick(ctx, b.sess, p)
	cur := sessionPick(b.sess)
	b.modelMu.Unlock()

	if err != nil {
		return err
	}

	s, key := b.svc, b.launch.Profile.Key

	s.mu.Lock()
	if s.current != nil {
		s.current[key] = cur
	}

	notify := s.onChange
	s.mu.Unlock()

	if notify != nil {
		notify()
	}

	return nil
}

// Progress reports a streaming answer or active tool call, from the turn
// goroutine.
type Progress struct {
	// Scope is set once the opening tag has arrived.
	Scope Scope
	// BodyBytes counts the answer's bytes after the tag.
	BodyBytes int
	// Tail is the last part of the body, at most PreviewBytes, for the grey
	// preview inside the box.
	Tail string
	// ToolStatus describes an in-flight tool call, such as
	// "Looking up shop.sales.orders…", or "" when idle.
	ToolStatus string
}

// PreviewBytes bounds Progress.Tail.
const PreviewBytes = 4 << 10

// Answer is a complete, parsed reply.
type Answer struct {
	Reply Reply
	// Edit is the answer placed against the snapshot; HasEdit is false for
	// an <answer>.
	Edit    Edit
	HasEdit bool
	// Prompt is the request the answer belongs to.
	Prompt Prompt
	Result acp.Result
}

// Send builds the request and sends it as the box's first turn, or as a
// fresh request in the same conversation.
func (b *Box) Send(ctx context.Context, r Request, progress func(Progress)) (Answer, error) {
	p, err := Build(r)
	if err != nil {
		return Answer{}, err
	}

	return b.turn(ctx, p, p.Text, progress)
}

// Refine sends a follow-up about the last answer, against the same query.
func (b *Box) Refine(ctx context.Context, instruction string, progress func(Progress)) (Answer, error) {
	b.mu.Lock()
	p := b.prompt
	b.mu.Unlock()

	text, err := p.Refine(instruction)
	if err != nil {
		return Answer{}, err
	}

	return b.turn(ctx, p, text, progress)
}

// RetryParse is the automatic retry after an answer that broke parsing.
func (b *Box) RetryParse(ctx context.Context, parseErr string, progress func(Progress)) (Answer, error) {
	b.mu.Lock()
	p := b.prompt
	b.mu.Unlock()

	return b.turn(ctx, p, p.RetryParse(parseErr), progress)
}

// FixDryRun sends a user-triggered follow-up turn asking the agent to fix a
// BigQuery dry-run rejection on the previous answer.
func (b *Box) FixDryRun(ctx context.Context, dryRunErr string, progress func(Progress)) (Answer, error) {
	b.mu.Lock()
	p := b.prompt
	b.mu.Unlock()

	return b.turn(ctx, p, p.FixDryRun(dryRunErr), progress)
}

func (b *Box) turn(ctx context.Context, p Prompt, text string, progress func(Progress)) (Answer, error) {
	b.modelMu.Lock()   // a model switch under way ends first
	b.modelMu.Unlock() //nolint:staticcheck // waits only; nothing to guard

	rules := b.svc.rulesText() // read before b.mu: the service lock is never taken under a box's

	b.mu.Lock()

	if b.turns >= MaxTurns {
		b.mu.Unlock()

		return Answer{}, ErrTurns
	}

	b.turns++
	b.prompt = p

	if b.launch.BriefInPrompt && !b.briefSent {
		text = BriefWithTools(rules, len(b.launch.Session.MCPServers) > 0) + "\n" + text
		b.briefSent = true
	}

	b.mu.Unlock()

	set := b.svc.Settings()

	var (
		st         Stream
		toolStatus string
	)

	opts := acp.PromptOptions{
		FirstText: set.FirstText, Silence: set.Silence, Total: set.Total,
		OnText: func(chunk string) {
			st.Write(chunk)
			toolStatus = ""

			if progress != nil {
				progress(Progress{Scope: st.Scope(), BodyBytes: st.BodyBytes(), Tail: st.tail(PreviewBytes)})
			}
		},
		OnTool: func(ev acp.ToolEvent) {
			toolStatus = toolSubject(ev)

			if progress != nil {
				progress(Progress{Scope: st.Scope(), BodyBytes: st.BodyBytes(), Tail: st.tail(PreviewBytes), ToolStatus: toolStatus})
			}
		},
	}

	b.svc.log.DebugContext(ctx, "compose: prompt", "agent", b.launch.Profile.Key, "text", text)

	res, err := b.sess.Prompt(ctx, []acp.ContentBlock{acp.Text(text)}, opts)

	b.svc.log.InfoContext(ctx, "compose: answer", "agent", b.launch.Profile.Key,
		"first_text", res.FirstText.Round(time.Millisecond), "total", res.Elapsed.Round(time.Millisecond),
		"bytes", len(res.Text), "tools", res.Tools, "error", err)

	if err != nil {
		return Answer{}, err
	}

	b.svc.log.DebugContext(ctx, "compose: reply", "agent", b.launch.Profile.Key, "text", res.Text)

	reply, err := ParseReply(res.Text, p.Scopes)
	if err != nil {
		b.svc.log.InfoContext(ctx, "compose: reply not usable", "agent", b.launch.Profile.Key, "error", err)

		return Answer{Result: res, Prompt: p}, err
	}

	a := Answer{Reply: reply, Prompt: p, Result: res}
	a.Edit, a.HasEdit = p.Place(reply)

	return a, nil
}

// Close deletes the box's session in the background; the CLI stays warm
// for the next box.
func (b *Box) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()

		return
	}

	b.closed = true
	b.mu.Unlock()

	if b.tools != nil && b.toolToken != "" {
		b.tools.revoke(b.toolToken)
	}

	closeSession(b.sess)
}

// tail returns at most n last bytes of the body, cut at a rune start.
func (st *Stream) tail(n int) string {
	if st.scope == ScopeNone {
		return ""
	}

	body := st.buf.String()[st.body:]
	if len(body) <= n {
		return body
	}

	body = body[len(body)-n:]
	for i := range min(len(body), 4) {
		if body[i]&0xC0 != 0x80 {
			return body[i:]
		}
	}

	return body
}

// LoadRules reads the user's rules file (the rules setting), with "~/"
// meaning the home folder. It fails past MaxRulesBytes.
func LoadRules(path string) (string, error) {
	if path == "" {
		return "", nil
	}

	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}

		path = filepath.Join(home, rest)
	}

	b, err := fsbound.ReadFile(path, MaxRulesBytes)
	if err != nil {
		return "", fmt.Errorf("[ui.compose] rules: %w", err)
	}

	return string(b), nil
}
