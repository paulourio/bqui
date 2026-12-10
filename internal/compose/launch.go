package compose

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/paulourio/bqui/internal/acp"
)

// Kiro's agents for Compose and for ghost text, written into the
// workspace and selected with _meta.kiro.modeId.
const (
	kiroAgent         = "bqui-compose"
	kiroCompleteAgent = "bqui-complete"
)

// Briefs are the instructions of the two kinds of session: Compose boxes
// (BriefWithTools) and ghost-text completions (CompleteBrief).
type Briefs struct {
	Compose, Complete string
}

// Launch is everything needed to start one profile's CLI and open a
// session on it.
type Launch struct {
	Profile Profile
	Command acp.Command
	Session acp.SessionParams
	// Complete opens a ghost-text session: the completion brief, no MCP
	// server, every tool request refused.
	Complete acp.SessionParams
	// Config lists session config options to set, in order, such as
	// Kiro's autopilot = off.
	Config [][2]string
	// BriefInPrompt is set when the CLI has no way to take the brief, so
	// it goes before the first prompt of each session, Compose's or ghost
	// text's.
	BriefInPrompt bool
}

// Prepare lays out the profile's folder under dir (bqui's
// os.UserCacheDir()/bqui/compose) and returns its launch without MCP tools.
func Prepare(p Profile, path, dir string, b Briefs) (Launch, error) {
	return PrepareWithMCP(p, path, dir, b, nil)
}

// PrepareWithMCP lays out the profile's folder under dir and configures the
// session's optional bqui MCP server and tool permission policy. It recreates
// what bqui writes there, so a cache purge does no harm; it never removes
// anything outside dir. path is the binary Finder found.
func PrepareWithMCP(p Profile, path, dir string, b Briefs, mcp *acp.MCPServer) (Launch, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) == string(filepath.Separator) {
		return Launch{}, fmt.Errorf("compose folder %q is not an absolute folder", dir)
	}

	l := Launch{Profile: p}
	args := slices.Clone(p.Command[1:])

	switch p.Kind {
	case KindAntigravity:
		home := filepath.Join(dir, "agy-home")
		ws := filepath.Join(dir, "agy-ws")

		// Antigravity writes its conversations into --gemini-dir.
		if err := fresh(home); err != nil {
			return Launch{}, err
		}

		if err := os.MkdirAll(ws, 0o700); err != nil {
			return Launch{}, err
		}

		if !slices.Contains(args, "--gemini-dir") {
			args = append(args, "--gemini-dir", home)
		}

		l.Command = acp.Command{Path: path, Args: args, Dir: ws, Env: agentEnv(nil, searchPath(path, p.Path))}
		l.Session = acp.SessionParams{Cwd: ws, Meta: agyMeta(b.Compose)}
		l.Complete = acp.SessionParams{Cwd: ws, Meta: agyMeta(b.Complete)}
	case KindKiro:
		var err error
		if l.Command, l.Session, err = prepareKiro(path, args, p.Path, dir, b, mcp != nil); err != nil {
			return Launch{}, err
		}

		l.Complete = acp.SessionParams{Cwd: l.Session.Cwd, Meta: map[string]any{"kiro": map[string]any{"modeId": kiroCompleteAgent}}}

		l.Config = [][2]string{{"autopilot", "off"}}
	case KindCodex:
		var err error
		if l.Command, err = prepareCodex(path, args, p.Path, dir); err != nil {
			return Launch{}, err
		}

		l.Session = acp.SessionParams{Cwd: l.Command.Dir, SystemPrompt: b.Compose}
		l.Complete = acp.SessionParams{Cwd: l.Command.Dir, SystemPrompt: b.Complete}
	default:
		ws := filepath.Join(dir, safeName(p.Key)+"-ws")
		if err := os.MkdirAll(ws, 0o700); err != nil {
			return Launch{}, err
		}

		l.Command = acp.Command{Path: path, Args: args, Dir: ws, Env: agentEnv(nil, searchPath(path, p.Path))}
		l.Session = acp.SessionParams{Cwd: ws}
		l.Complete = acp.SessionParams{Cwd: ws}
		l.BriefInPrompt = true
	}

	if mcp != nil {
		l.Session.MCPServers = []acp.MCPServer{*mcp}
		l.Session.AllowPermission = allowBquiTool
	}

	return l, nil
}

// agyMeta adds brief to Antigravity's system prompt.
func agyMeta(brief string) map[string]any {
	return map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": brief}}}
}

// prepareKiro runs Kiro with HOME in bqui's folder, which hides the user's
// ~/.kiro and ~/.agents/skills, and links Kiro's real data folder there so
// the login keeps working.
func prepareKiro(path string, args, dirs []string, dir string, b Briefs, tools bool) (acp.Command, acp.SessionParams, error) {
	home := filepath.Join(dir, "kiro-home")
	ws := filepath.Join(dir, "kiro-ws")

	// Kiro writes saved sessions and its own settings under ~/.kiro.
	if err := fresh(filepath.Join(home, ".kiro")); err != nil {
		return acp.Command{}, acp.SessionParams{}, err
	}

	realHome, err := os.UserHomeDir()
	if err != nil {
		return acp.Command{}, acp.SessionParams{}, err
	}

	data, link := kiroDataDirs(realHome, home)
	if err := relink(data, link); err != nil {
		return acp.Command{}, acp.SessionParams{}, err
	}

	agents := filepath.Join(ws, ".kiro", "agents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		return acp.Command{}, acp.SessionParams{}, err
	}

	toolsLine := "tools: []"
	if tools {
		toolsLine = `tools: ["@` + MCPServerName + `"]`
	}

	for _, a := range []struct{ name, desc, tools, brief string }{
		{kiroAgent, "bqui Compose", toolsLine, b.Compose},
		{kiroCompleteAgent, "bqui ghost text", "tools: []", b.Complete},
	} {
		agent := "---\nname: " + a.name + "\ndescription: " + a.desc + "\n" + a.tools + "\n" +
			"includeMcpJson: false\nincludePowers: false\n---\n" + a.brief
		if err := os.WriteFile(filepath.Join(agents, a.name+".md"), []byte(agent), 0o600); err != nil {
			return acp.Command{}, acp.SessionParams{}, err
		}
	}

	// The macOS kiro-cli is a launcher that starts kiro-cli-chat from
	// $HOME/.local/bin or PATH. Neither the isolated HOME nor Finder's
	// PATH holds it, so link the real bin folder and put it on PATH too.
	bin := filepath.Join(realHome, ".local", "bin")
	if err := relink(bin, filepath.Join(home, ".local", "bin")); err != nil {
		return acp.Command{}, acp.SessionParams{}, err
	}

	// XDG_DATA_HOME is dropped on macOS, where Kiro does not read it.
	set := []string{"HOME=" + home, "XDG_DATA_HOME="}
	if runtime.GOOS != "darwin" {
		set[1] += filepath.Join(home, ".local", "share")
	}

	env := agentEnv(set, searchPath(path, append(slices.Clone(dirs), bin)))

	return acp.Command{Path: path, Args: args, Dir: ws, Env: env},
		acp.SessionParams{Cwd: ws, Meta: map[string]any{"kiro": map[string]any{"modeId": kiroAgent}}},
		nil
}

// codexConfig is the config.toml of Codex's isolated home. It turns off
// Codex's own tools (shell, web search, apps, plugins, hooks, subagents,
// images, browser, memories, goals), keeps the sandbox read-only, writes
// no history, and runs at low effort a model bqui does not pick, such
// as Codex's own default when neither Luna is listed. The subagent
// tools need [agents] enabled = false; multi_agent alone leaves them on.
// codex-cli 0.172 (bundled with codex-acp 2.13.0) and 0.175 read every
// key (codex features list).
const codexConfig = `# Written by bqui for Compose; replaced each time the agent starts.
model_reasoning_effort = "low"
approval_policy = "on-request"
sandbox_mode = "read-only"
web_search = "disabled"
check_for_update_on_startup = false

[history]
persistence = "none"

[agents]
enabled = false

[features]
shell_tool = false
unified_exec = false
apps = false
plugins = false
hooks = false
multi_agent = false
image_generation = false
view_image = false
browser_use = false
computer_use = false
in_app_browser = false
memories = false
goals = false
`

// prepareCodex runs codex-acp with CODEX_HOME in bqui's folder, which
// hides the user's config.toml (model, MCP servers, plugins, hooks),
// AGENTS.md and skills, and with HOME there too, which hides
// ~/.agents/skills. A link to the user's auth.json keeps the login.
func prepareCodex(path string, args, dirs []string, dir string) (acp.Command, error) {
	codexHome := filepath.Join(dir, "codex-home")
	home := filepath.Join(dir, "codex-user")
	ws := filepath.Join(dir, "codex-ws")

	// Codex writes sessions, logs and its state database there.
	if err := fresh(codexHome); err != nil {
		return acp.Command{}, err
	}

	// HOME is kept between launches: npx keeps its package cache there.
	for _, d := range []string{home, ws} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return acp.Command{}, err
		}
	}

	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(codexConfig), 0o600); err != nil {
		return acp.Command{}, err
	}

	realHome, err := userCodexHome()
	if err != nil {
		return acp.Command{}, err
	}

	// Codex follows this link when it refreshes the login, so the user's
	// own auth.json stays current. The link is made even when the file is
	// missing: a later codex login creates it, and Retry then works.
	if err := os.Symlink(filepath.Join(realHome, "auth.json"), filepath.Join(codexHome, "auth.json")); err != nil {
		return acp.Command{}, err
	}

	env := agentEnv([]string{
		"CODEX_HOME=" + codexHome, "HOME=" + home,
		// bqui cannot open codex-acp's browser login; codex login can.
		"NO_BROWSER=1",
		"INITIAL_AGENT_MODE=read-only",
	}, searchPath(path, dirs))

	return acp.Command{Path: path, Args: args, Dir: ws, Env: env}, nil
}

// userCodexHome is the user's own Codex folder: $CODEX_HOME when it is an
// absolute path, else ~/.codex.
func userCodexHome() (string, error) {
	if h := os.Getenv("CODEX_HOME"); filepath.IsAbs(h) {
		return h, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, ".codex"), nil
}

// searchPath is the PATH an agent runs with: the folders of the path
// setting (with ~/.local/bin after them for Kiro), the folder of the
// binary bqui found and of its link target, then bqui's own PATH, without
// duplicates. A CLI that starts helpers by name,
// or a script run through env, finds them although bqui was started from
// Finder.
func searchPath(path string, setting []string) string {
	dirs := slices.Clone(setting)
	dirs = append(dirs, filepath.Dir(path))

	if target, err := filepath.EvalSymlinks(path); err == nil {
		dirs = append(dirs, filepath.Dir(target))
	}

	if cur := os.Getenv("PATH"); cur != "" {
		dirs = append(dirs, filepath.SplitList(cur)...)
	}

	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}

	return strings.Join(out, string(filepath.ListSeparator))
}

// agentEnv is bqui's environment with set's variables and PATH replaced.
// A variable set to "" is removed.
func agentEnv(set []string, path string) []string {
	set = append(slices.Clone(set), "PATH="+path)
	env := make([]string, 0, len(set))

	for _, kv := range set {
		if !strings.HasSuffix(kv, "=") {
			env = append(env, kv)
		}
	}

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(set, func(s string) bool { return strings.HasPrefix(s, name+"=") }) {
			env = append(env, kv)
		}
	}

	return env
}

// kiroDataDirs returns Kiro's real data folder and where its link goes in
// the isolated home. On macOS the folder is assumed to be in Application
// Support; that layout is not verified yet (docs/compose.md).
func kiroDataDirs(realHome, home string) (data, link string) {
	if runtime.GOOS == "darwin" {
		rel := filepath.Join("Library", "Application Support", "kiro-cli")

		return filepath.Join(realHome, rel), filepath.Join(home, rel)
	}

	base := os.Getenv("XDG_DATA_HOME")
	if base == "" || !filepath.IsAbs(base) {
		base = filepath.Join(realHome, ".local", "share")
	}

	return filepath.Join(base, "kiro-cli"), filepath.Join(home, ".local", "share", "kiro-cli")
}

// relink points link at target, replacing whatever bqui left there. A
// missing target leaves no link: Kiro then reports that it is not logged
// in, which the box explains.
func relink(target, link string) error {
	if cur, err := os.Readlink(link); err == nil && cur == target {
		return nil
	}

	// link lies inside bqui's folder; RemoveAll does not follow links.
	if err := os.RemoveAll(link); err != nil {
		return err
	}

	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return err
	}

	return os.Symlink(target, link)
}

// fresh empties a folder bqui owns, creating it when missing.
func fresh(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}

	return os.MkdirAll(dir, 0o700)
}

// safeName keeps a profile key usable as a folder name.
func safeName(key string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}

		return '_'
	}, key)
}
