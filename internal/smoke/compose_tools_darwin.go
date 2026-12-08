package smoke

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"

	"github.com/paulourio/bqui/internal/app"
	"github.com/paulourio/bqui/internal/fakeacp"
	"github.com/paulourio/bqui/internal/ui"
)

// composeTools records the VM smoke verification of M17 Step 6: spawning
// bqui --compose-mcp from inside the macOS .app bundle over the authenticated
// Unix socket (search_tables), and the before/after BigQuery dry-run check
// with the Fix button.
type composeTools struct {
	MCPAllowed bool
	MCPText    string
	DryReject  composeBox
	DryFixed   composeBox
	FixPrompt  string
}

var composeToolsTurns = []fakeacp.Turn{
	{
		MCPCalls: []fakeacp.MCPCallScript{{
			Tool:      "search_tables",
			Arguments: map[string]any{"words": "events"},
		}},
		Chunks: []string{"<answer>Found:\n{{mcp_result}}</answer>"},
	},
	{Chunks: []string{"<replace_statement>SELECT * FROM secret.forbidden</replace_statement>"}},
	{Chunks: []string{"<replace_statement>SELECT order_id FROM orders WHERE order_id > 5</replace_statement>"}},
}

func composeToolsFlow(s *ui.Shell, d composeDriver) {
	r := &d.r.More.Tools

	// Ensure analytics is loaded in the Explorer so search_tables finds
	// bqui-demo.analytics.events without remote listing calls.
	ensureExplorerEvents(s)

	// 1. MCP search_tables through the real bqui --compose-mcp child process.
	d.ask("find events tables")
	d.until(func(b composeBox) bool { return b.Phase == "answer" || b.Phase == "stopped" })
	d.probe("close", "")
	r.MCPAllowed, r.MCPText = lastMCPCall(d.r.record, "search_tables")

	// 2. Before/after BigQuery dry-run check and Fix button.
	onMain(func() {
		s.Editor.SetComposeDryRunForTest(true)
		s.Editor.SetTextAt(composeSQL, 0, 0)
	})
	defer onMain(func() { s.Editor.SetComposeDryRunForTest(false) })

	d.until(func(b composeBox) bool { return b.Text == composeSQL })

	_, promptsBefore := recordCounts(d.r.record)

	d.ask("read secret table")
	r.DryReject = d.until(func(b composeBox) bool {
		return b.Phase == "stopped" || (b.Phase == "review" && !b.DryRunPending && b.DryRunError != "")
	})

	if r.DryReject.Phase == "review" && r.DryReject.DryRunError != "" {
		d.probe("fix", "")
		r.DryFixed = d.until(func(b composeBox) bool {
			return b.Phase == "stopped" || (b.Phase == "review" && !b.DryRunPending && b.DryRunError == "" && strings.Contains(b.Text, "order_id > 5"))
		})
		d.probe("discard", "")
	} else {
		d.probe("close", "")
	}

	_, promptsAfter := recordCounts(d.r.record)
	if len(promptsAfter) > len(promptsBefore)+1 {
		r.FixPrompt = promptsAfter[len(promptsAfter)-1]
	}
}

func hasExplorerEvents(s *ui.Shell) bool {
	for _, o := range s.Explorer.Model.LoadedTables() {
		if strings.EqualFold(o.Project, app.FakeProject) &&
			strings.EqualFold(o.Dataset, "analytics") &&
			strings.EqualFold(o.Name, "events") {
			return true
		}
	}

	return false
}

func ensureExplorerEvents(s *ui.Shell) {
	var has bool

	onMain(func() { has = hasExplorerEvents(s) })

	if has {
		return
	}

	onMain(func() {
		if id, ok := s.Explorer.Model.Find(app.FakeProject, "", ""); ok {
			s.Explorer.Model.Expand(id)
		}
	})
	waitMain(loadTimeout, func() bool {
		_, ok := s.Explorer.Model.Find(app.FakeProject, "analytics", "")

		return ok
	})
	onMain(func() {
		if id, ok := s.Explorer.Model.Find(app.FakeProject, "analytics", ""); ok {
			s.Explorer.Model.Expand(id)
		}
	})
	waitMain(loadTimeout, func() bool { return hasExplorerEvents(s) })
}

func lastMCPCall(recordPath, tool string) (allowed bool, text string) {
	f, err := os.Open(recordPath)
	if err != nil {
		return false, ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 4<<20)

	for sc.Scan() {
		var row struct {
			MCPCall *struct {
				Tool    string `json:"tool"`
				Text    string `json:"text"`
				Allowed bool   `json:"allowed"`
			} `json:"mcpCall"`
		}
		if json.Unmarshal(sc.Bytes(), &row) == nil && row.MCPCall != nil && row.MCPCall.Tool == tool {
			allowed, text = row.MCPCall.Allowed, row.MCPCall.Text
		}
	}

	return allowed, text
}

func composeToolsChecks(rep *Report, m composeMore) {
	t := m.Tools
	rep.check("compose-mcp-tools", t.MCPAllowed && strings.Contains(t.MCPText, "bqui-demo.analytics.events"),
		"allowed=%v text=%q", t.MCPAllowed, t.MCPText)
	rep.check("compose-dryrun-reject", t.DryReject.Phase == "review" && strings.Contains(t.DryReject.DryRunError, "Access Denied"),
		"phase=%q pending=%v err=%q", t.DryReject.Phase, t.DryReject.DryRunPending, t.DryReject.DryRunError)
	rep.check("compose-dryrun-fix", t.DryFixed.Phase == "review" && !t.DryFixed.DryRunPending && t.DryFixed.DryRunError == "" &&
		strings.Contains(t.DryFixed.Text, "order_id > 5") && strings.Contains(t.FixPrompt, "Access Denied"),
		"phase=%q pending=%v err=%q text=%q fixPrompt=%v", t.DryFixed.Phase, t.DryFixed.DryRunPending,
		t.DryFixed.DryRunError, t.DryFixed.Text, strings.Contains(t.FixPrompt, "Access Denied"))
}
