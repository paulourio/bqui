package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulourio/bqui/internal/fakeacp"
)

func menuTitles(items []MenuItem) []string {
	out := make([]string, 0, len(items))

	for _, it := range items {
		switch {
		case it.Separator:
			out = append(out, "---")
		case it.Checked:
			out = append(out, "✓"+it.Title)
		default:
			out = append(out, it.Title)
		}

		if len(it.Items) > 0 {
			out[len(out)-1] += "▸[" + strings.Join(menuTitles(it.Items), "|") + "]"
		}
	}

	return out
}

func TestStatusMenu(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{}, "")

	// Before any box: no model to show yet.
	title, items := titleItems(svc.StatusMenu())
	if got := strings.Join(menuTitles(items), "|"); title != "✦ local" ||
		got != "local model|✓The agent's default|Other models show after the first Compose|---|Agent|Automatic|Kiro|Antigravity|Codex|✓local|Off|---|Stop Agents Now|Compose Settings…" {
		t.Errorf("before: %q %q", title, got)
	}

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	// After: the models the session offered, the one in use checked.
	title, items = titleItems(svc.StatusMenu())
	// A model listed per effort level is a submenu of its levels, lowest
	// first.
	if got := strings.Join(menuTitles(items[:4]), "|"); title != "✦ local · Big 1" ||
		got != "local model|✓Big 1|Small 1|Deep 1▸[Low|High]" {
		t.Errorf("after: %q %q", title, got)
	}

	if it := items[2]; it.Action != MenuModel || it.Value != "small-1" || it.Agent != "local" || !it.Enabled {
		t.Errorf("model item %+v", it)
	}

	if it := items[3]; it.Action != MenuNone || len(it.Items) != 2 ||
		it.Items[1].Action != MenuModel || it.Items[1].Value != "deep-1-high" || it.Items[1].Agent != "local" {
		t.Errorf("levels item %+v", it)
	}

	if stop := items[len(items)-2]; stop.Action != MenuStop || !stop.Enabled {
		t.Errorf("stop item %+v", stop)
	}

	// A configured model is the one checked.
	set := svc.Settings()
	a := set.Agents["local"]
	a.Model = "small-1"
	set.Agents["local"] = a
	svc.Configure(set, "")

	if title, _ = titleItems(svc.StatusMenu()); title != "✦ local · Small 1" {
		t.Errorf("configured: %q", title)
	}

	// A configured model and effort check the model and its level.
	a.Model, a.Effort = "deep-1", "low"
	set.Agents["local"] = a
	svc.Configure(set, "")

	title, items = titleItems(svc.StatusMenu())
	if got := menuTitles(items)[3]; title != "✦ local · Deep 1 (Low)" || got != "✓Deep 1▸[✓Low|High]" {
		t.Errorf("configured effort: %q %q", title, got)
	}

	set.Agent = AgentOff
	svc.Configure(set, "")

	if title, items = titleItems(svc.StatusMenu()); title != "✦ Compose off" || items[0].Title != "Agent" {
		t.Errorf("off: %q %q", title, menuTitles(items))
	}
}

// The segment shows ✕ while the agent's CLI cannot start, with the
// reason first in the menu, and ✦ again once it starts.
func TestStatusMenuFailure(t *testing.T) {
	svc, record := fakeService(t, "local", fakeacp.Script{AuthRequired: true}, "")

	if _, err := svc.Open(t.Context(), ""); err == nil {
		t.Fatal("open succeeded")
	}

	m := svc.StatusMenu()
	if m.Blocked != "local isn't logged in" {
		t.Errorf("blocked %q, want the reason", m.Blocked)
	}

	title, items := titleItems(m)
	if title != "✕ local" || items[0].Title != "local isn't logged in" || items[0].Enabled || !items[1].Separator {
		t.Errorf("failed: %q %q", title, menuTitles(items))
	}

	// The user logged in.
	if err := os.WriteFile(filepath.Join(filepath.Dir(record), "script.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	if title, items = titleItems(svc.StatusMenu()); title != "✦ local · Big 1" || items[0].Title != "local model" {
		t.Errorf("after login: %q %q", title, menuTitles(items))
	}

	if b := svc.StatusMenu().Blocked; b != "" {
		t.Errorf("after login: blocked %q", b)
	}
}

// titleItems is a status menu's title and items.
func titleItems(m StatusMenu) (string, []MenuItem) { return m.Title, m.Items }

// With "auto" and no CLI anywhere, the segment reads "✕ Compose".
func TestStatusMenuNoCLI(t *testing.T) {
	t.Setenv("PATH", "")

	svc := NewService(ServiceOptions{Dir: t.TempDir(), Finder: &Finder{
		Shell: func(context.Context, string) (string, error) { return "", errors.New("no") },
		Dirs:  []string{},
	}})

	if _, err := svc.Open(t.Context(), ""); !errors.Is(err, ErrNoCLI) {
		t.Fatalf("err = %v", err)
	}

	if m := svc.StatusMenu(); m.Title != "✕ Compose" || m.Items[0].Title != "No agent found" || m.Blocked != "No agent found" {
		t.Errorf("%q %q, blocked %q", m.Title, menuTitles(m.Items), m.Blocked)
	}

	// Even after an earlier box used Kiro, no CLI found names no agent.
	svc.mu.Lock()
	svc.lastKey = "kiro"
	svc.mu.Unlock()

	if title, _ := titleItems(svc.StatusMenu()); title != "✕ Compose" {
		t.Errorf("after an earlier Kiro box: %q", title)
	}

	// Turning Compose off is not a failure to show.
	set := svc.Settings()
	set.Agent = AgentOff
	svc.Configure(set, "")

	if title, _ := titleItems(svc.StatusMenu()); title != "✦ Compose off" {
		t.Errorf("off: %q", title)
	}
}

// With "auto", the menu follows the agent the last box used.
func TestStatusMenuAuto(t *testing.T) {
	svc := NewService(ServiceOptions{Dir: t.TempDir()})

	if title, items := titleItems(svc.StatusMenu()); title != "✦ Compose" || items[0].Title != "Agent" {
		t.Errorf("auto before any box: %q %q", title, menuTitles(items))
	}

	svc.mu.Lock()
	svc.lastKey = "kiro"
	svc.mu.Unlock()

	if title, _ := titleItems(svc.StatusMenu()); title != "✦ Kiro · claude-haiku-5.5" {
		t.Errorf("auto after Kiro: %q", title)
	}
}

// Ghost Text sits after the agent choices, Off first, and names why AI
// ghost text is unavailable.
func TestStatusMenuGhost(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{}, "")

	_, items := titleItems(svc.StatusMenu().WithGhost(GhostMenu(GhostOff, "compose", "Kiro isn't logged in")))
	if got := strings.Join(menuTitles(items), "|"); !strings.HasSuffix(got,
		"|Off|---|Ghost Text▸[✓Off|On Request|Automatic|---|Source|✓Compose Agent|Kiro Autocomplete API]|---|Stop Agents Now|Compose Settings…") {
		t.Errorf("menu %q", got)
	}

	g := GhostMenu(GhostAutomatic, "kiro_api", "Kiro isn't logged in")
	if got := strings.Join(menuTitles(g.Items), "|"); got != "Unavailable: Kiro isn't logged in|---|Off|On Request|✓Automatic|---|Source|Compose Agent|✓Kiro Autocomplete API" {
		t.Errorf("unavailable %q", got)
	}

	if it := g.Items[3]; it.Action != MenuGhostMode || it.Value != GhostOnRequest || !it.Enabled {
		t.Errorf("mode item %+v", it)
	}

	if it := g.Items[len(g.Items)-1]; it.Action != MenuGhostSource || it.Value != "kiro_api" || !it.Enabled {
		t.Errorf("source item %+v", it)
	}
}
