package compose

import (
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
	}

	return out
}

func TestStatusMenu(t *testing.T) {
	svc, _ := fakeService(t, "local", fakeacp.Script{}, "")

	// Before any box: no model to show yet.
	title, items := svc.StatusMenu()
	if got := strings.Join(menuTitles(items), "|"); title != "✦ local" ||
		got != "local model|✓The agent's default|Other models show after the first Compose|---|Agent|Automatic|Kiro|Antigravity|✓local|Off|---|Stop Agents Now|Compose Settings…" {
		t.Errorf("before: %q %q", title, got)
	}

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	// After: the models the session offered, the one in use checked.
	title, items = svc.StatusMenu()
	if got := strings.Join(menuTitles(items[:3]), "|"); title != "✦ local · Big 1" || got != "local model|✓Big 1|Small 1" {
		t.Errorf("after: %q %q", title, got)
	}

	if it := items[2]; it.Action != MenuModel || it.Value != "small-1" || it.Agent != "local" || !it.Enabled {
		t.Errorf("model item %+v", it)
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

	if title, _ = svc.StatusMenu(); title != "✦ local · Small 1" {
		t.Errorf("configured: %q", title)
	}

	set.Agent = AgentOff
	svc.Configure(set, "")

	if title, items = svc.StatusMenu(); title != "✦ Compose off" || items[0].Title != "Agent" {
		t.Errorf("off: %q %q", title, menuTitles(items))
	}
}

// With "auto", the menu follows the agent the last box used.
func TestStatusMenuAuto(t *testing.T) {
	svc := NewService(ServiceOptions{Dir: t.TempDir()})

	if title, items := svc.StatusMenu(); title != "✦ Compose" || items[0].Title != "Agent" {
		t.Errorf("auto before any box: %q %q", title, menuTitles(items))
	}

	svc.mu.Lock()
	svc.lastKey = "kiro"
	svc.mu.Unlock()

	if title, _ := svc.StatusMenu(); title != "✦ Kiro · claude-haiku-4.5" {
		t.Errorf("auto after Kiro: %q", title)
	}
}
