//go:build darwin

package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/bqconfig"

	"github.com/paulourio/bqui/internal/compose"
	"github.com/paulourio/bqui/internal/fakeacp"
)

// fakeAgentEnv makes the test binary run as the fake ACP agent (TestMain).
const fakeAgentEnv = "BQUI_FAKEACP"

// codexBox is the part of the Compose box's probe this test reads.
type codexBox struct {
	Phase string `json:"phase"`
	Agent *struct {
		ModelID string                `json:"modelId"`
		Models  []compose.ModelChoice `json:"models"`
	} `json:"agent"`
	ModelID   string   `json:"modelId"`
	Switching string   `json:"switching"`
	Efforts   []string `json:"efforts"`
	Warning   string   `json:"warning"`
}

// codexModelText writes the box's model list as "id=name level:id ...".
func codexModelText(models []compose.ModelChoice) string {
	var b strings.Builder

	for i, m := range models {
		if i > 0 {
			b.WriteByte('\n')
		}

		b.WriteString(m.ID + "=" + m.Name)

		for _, l := range m.Levels {
			b.WriteString(" " + l.Name + ":" + l.ID)
		}
	}

	return b.String()
}

// TestComposeCodexLevels drives the shipped Compose box and the status
// bar's Compose menu against a fake agent that lists its models the way
// codex-acp does, once per level as model[effort]. Both pickers show each
// model once with its levels, and a level picked in either is written to
// [ui.compose.agents.codex] as model and effort. Ghost text then runs at
// low without writing either.
func TestComposeCodexLevels(t *testing.T) {
	t.Setenv(fakeAgentEnv, "1")

	tmp := t.TempDir()
	script, record := filepath.Join(tmp, "script.json"), filepath.Join(tmp, "record.jsonl")

	b, err := json.Marshal(fakeacp.Script{ModelStyle: "codex", SessionCaps: []string{"systemPrompt", "delete"}})
	if err != nil {
		t.Fatal(err)
	}

	if err = os.WriteFile(script, b, 0o600); err != nil {
		t.Fatal(err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	user := filepath.Join(tmp, "config.toml")
	conf := fmt.Sprintf("[ui.compose]\nagent = \"codex\"\n\n[ui.compose.agents.codex]\ncommand = [%q, %q, %q, %q, %q]\nmodel = \"deep-1\"\n",
		self, "-script", script, "-record", record)

	if err = os.WriteFile(user, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}

	loader, err := bqconfig.NewLoader("", bqconfig.WithHome(t.TempDir()), bqconfig.WithUserConfig(user))
	if err != nil {
		t.Fatal(err)
	}

	s, _, _ := newLibraryShellWith(t, func(o *Options) {
		o.Config = loader
		o.ComposeDir = filepath.Join(tmp, "compose")
	}, "SELECT 1;\n")
	t.Cleanup(s.compose.Stop)

	if !s.Editor.WaitReady(20 * time.Second) {
		t.Fatal("editor not ready")
	}

	onMain(t, func() {
		s.ApplyUserSettings()
		s.Editor.Focus()
	})

	probe := func(do, text string) codexBox {
		t.Helper()

		raw, perr := s.Editor.ProbeCompose(do, text, 10*time.Second)
		if perr != nil {
			t.Fatal(perr)
		}

		var box codexBox
		if perr = json.Unmarshal(raw, &box); perr != nil {
			t.Fatal(perr)
		}

		return box
	}

	until := func(what string, cond func(codexBox) bool) codexBox {
		t.Helper()

		var box codexBox

		if !waitFor(20*time.Second, func() bool { box = probe("", ""); return cond(box) }) {
			t.Fatalf("%s: box %+v", what, box)
		}

		return box
	}

	userFile := func() string {
		b, rerr := os.ReadFile(user)
		if rerr != nil {
			t.Fatal(rerr)
		}

		return string(b)
	}

	saved := func(effort string) bool {
		f := userFile()

		return strings.Contains(f, "[ui.compose.agents.codex]") && strings.Contains(f, `model = "deep-1"`) &&
			strings.Contains(f, `effort = "`+effort+`"`)
	}

	// The box opens on deep-1 at high, the level used when none is set.
	probe("open", "")
	box := until("open", func(b codexBox) bool { return b.Agent != nil && len(b.Agent.Models) > 0 || b.Phase == "stopped" })

	const wantModels = "big-1=Big 1 medium:big-1[medium]\ndeep-1=Deep 1 minimal:deep-1[minimal] low:deep-1[low] high:deep-1[high]"
	if got := codexModelText(box.Agent.Models); got != wantModels || box.ModelID != "deep-1[high]" || box.Warning != "" {
		t.Fatalf("box models:\n%s\nwant:\n%s\nmodel %q, warning %q", got, wantModels, box.ModelID, box.Warning)
	}

	if got := strings.Join(box.Efforts, "|"); got != "minimal|low|✓high" {
		t.Errorf("effort picker = %q", got)
	}

	eval := ghostPage(t, s)

	if got := eval(`return Array.from(document.querySelectorAll('.bqui-compose-model option'), o => (o.selected ? '✓' : '') + o.textContent).join('|')`); got != "Big 1|✓Deep 1" {
		t.Errorf("model picker = %q", got)
	}

	// Low, picked in the box's effort picker as a click would.
	if got := eval(`
		const sel = document.querySelector('.bqui-compose-effort');
		const i = Array.from(sel.options).findIndex(o => o.textContent === 'low');
		if (i < 0) return 'no low';
		sel.selectedIndex = i;
		sel.dispatchEvent(new Event('change'));
		return 'ok'`); got != "ok" {
		t.Fatalf("effort pick: %q", got)
	}

	until("switch to low", func(b codexBox) bool { return b.ModelID == "deep-1[low]" && b.Switching == "" })

	if !waitFor(10*time.Second, func() bool { return saved("low") }) {
		t.Fatalf("box pick not saved:\n%s", userFile())
	}

	probe("close", "")

	// The status bar menu: each model once, deep-1's levels in its submenu.
	var (
		models []string
		levels string
	)

	if !waitFor(10*time.Second, func() bool {
		onMain(t, func() {
			_, items := s.ComposeSegmentState()
			models, levels = nil, ""

			// items lists each submenu's entries right after their parent.
			for i := 0; i < len(items); i++ {
				it := items[i]
				for _, si := range it.Items {
					if !si.Separator {
						i++
					}
				}

				if it.Action != compose.MenuModel && (len(it.Items) == 0 || it.Items[0].Action != compose.MenuModel) {
					continue
				}

				models = append(models, it.Title)

				if it.Title != "Deep 1" {
					continue
				}

				var l []string
				for _, si := range it.Items {
					l = append(l, si.Title)
				}

				levels = strings.Join(l, "|")
			}
		})

		return levels != ""
	}) {
		t.Fatalf("status menu has no Deep 1 levels; models %q", models)
	}

	if got := strings.Join(models, "|"); got != "Big 1|Deep 1" || levels != "minimal|low|high" {
		t.Errorf("status menu models %q, Deep 1 levels %q", got, levels)
	}

	var chosen bool

	onMain(t, func() { chosen = s.ChooseComposeLevel("Deep 1", "minimal") })

	if !chosen {
		t.Fatal("no Deep 1 ▸ minimal in the status menu")
	}

	if !waitFor(10*time.Second, func() bool { return saved("minimal") }) {
		t.Fatalf("menu pick not saved:\n%s", userFile())
	}

	var title string

	if !waitFor(10*time.Second, func() bool {
		onMain(t, func() { title, _ = s.ComposeSegmentState() })

		return strings.HasSuffix(title, "Deep 1 (minimal)")
	}) {
		t.Errorf("status title %q", title)
	}

	// Ghost text runs deep-1 at low in a session of its own and writes
	// nothing: the file and the segment keep minimal.
	before := userFile()
	compose.NewGhost(s.compose).Complete(t.Context(), compose.GhostRequest{Before: "SELECT "}, true)

	rec, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}

	var picks []string

	for line := range strings.Lines(string(rec)) {
		var m struct {
			Method string `json:"method"`
			Params struct {
				ModelID string `json:"modelId"`
			} `json:"params"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.Method == "session/set_model" {
			picks = append(picks, m.Params.ModelID)
		}
	}

	if len(picks) == 0 || picks[len(picks)-1] != "deep-1[low]" {
		t.Errorf("set_model %q", picks)
	}

	onMain(t, func() { title, _ = s.ComposeSegmentState() })

	if after := userFile(); after != before || !strings.HasSuffix(title, "Deep 1 (minimal)") {
		t.Errorf("after ghost text, status %q, settings:\n%s", title, after)
	}
}
