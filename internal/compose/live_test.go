//go:build live

package compose

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulourio/bqlang/lsp"
)

// The live Compose tests send real requests through the agent CLIs, with
// the brief, the markers and the table block, and check that the replies
// follow the contract: one scope tag, SQL that parses, template tags kept.
//
//	BQUI_LIVE_AGENT=agy go test -tags live -run TestLiveCompose -v ./internal/compose/
//
// Each task is one prompt on a fresh session; Kiro runs spend credits.

// liveTables is the table block for the tasks' table.
func liveTables() string {
	return RenderTables(lsp.DocumentTablesResult{Tables: []lsp.DocumentTableEntry{{
		Ref: "proj.analytics.events", Role: "read", Statement: 0,
		Meta: &lsp.TableMetaInfo{
			Type:                   "TABLE",
			Partitioning:           &lsp.TablePartitioningInfo{Kind: "time", Type: "DAY", Field: "event_ts"},
			RequirePartitionFilter: true,
			Columns: []lsp.TableColumnInfo{
				{Name: "user_id", Type: "STRING", Mode: "REQUIRED"},
				{Name: "session_id", Type: "STRING"},
				{Name: "event_ts", Type: "TIMESTAMP", Mode: "REQUIRED"},
				{Name: "event_nm", Type: "STRING", Description: "event name, such as page_view or purchase"},
				{Name: "revenue_amt", Type: "NUMERIC"},
			},
		},
	}}}, 0)
}

type liveTask struct {
	name, doc, instruction string
	cursorAfter            string // the cursor goes after this text
	selection              string // or this text is selected
	scopes                 []Scope
	want                   []string // the result must contain these
}

var liveTasks = []liveTask{
	{
		name: "having at cursor",
		doc: "SELECT user_id, COUNT(*) AS event_qty\n  FROM `proj.analytics.events`\n WHERE event_ts >= '2026-01-01'\n" +
			" GROUP BY user_id;\n",
		cursorAfter: " GROUP BY user_id", instruction: "keep users with more than 10 events",
		scopes: []Scope{ScopeInsert, ScopeStatement}, want: []string{"HAVING", "10"},
	},
	{
		name: "subquery to CTE",
		doc: "SELECT u.user_id, u.event_qty\n  FROM (SELECT user_id, COUNT(*) AS event_qty\n          FROM `proj.analytics.events`\n" +
			"         WHERE event_ts >= '2026-01-01'\n         GROUP BY user_id) AS u\n WHERE u.event_qty > 10;\n",
		cursorAfter: "SELECT u.user_id", instruction: "move the subquery into a CTE",
		scopes: []Scope{ScopeStatement, ScopeDocument}, want: []string{"WITH", "event_ts >= '2026-01-01'"},
	},
	{
		name: "selection",
		doc: "SELECT user_id, COUNT(*) AS event_qty\n  FROM `proj.analytics.events`\n WHERE event_ts >= '2026-01-01'\n" +
			" GROUP BY user_id;\n",
		selection: "COUNT(*) AS event_qty", instruction: "count distinct sessions instead",
		scopes: []Scope{ScopeSelection, ScopeStatement}, want: []string{"session_id"},
	},
	{
		name: "question",
		doc: "SELECT user_id, COUNT(*) AS event_qty\n  FROM `proj.analytics.events`\n WHERE event_ts >= '2026-01-01'\n" +
			" GROUP BY user_id;\n",
		cursorAfter: "SELECT", instruction: "what does this query count?",
		scopes: []Scope{ScopeAnswer},
	},
	{
		name:        "dbt template kept",
		doc:         "SELECT user_id\n  FROM {{ ref('events') }}\n WHERE event_ts >= '2026-01-01';\n",
		cursorAfter: "SELECT user_id", instruction: "also select session_id",
		scopes: []Scope{ScopeInsert, ScopeStatement}, want: []string{"{{ ref('events') }}", "session_id"},
	},
}

func TestLiveCompose(t *testing.T) {
	key := os.Getenv("BQUI_LIVE_AGENT")
	if key == "" {
		key = "agy"
	}

	set := DefaultSettings()
	set.Agent = key

	svc := NewService(ServiceOptions{Dir: filepath.Join(t.TempDir(), "compose"), Logger: slog.New(slog.DiscardHandler)})
	svc.Configure(set, "")
	t.Cleanup(svc.Stop)

	for _, task := range liveTasks {
		t.Run(task.name, func(t *testing.T) {
			box, err := svc.Open(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			defer box.Close()

			req := Request{Doc: task.doc, Instruction: task.instruction, Tables: liveTables()}

			end := strings.IndexByte(task.doc, ';')
			req.Statement = Span{0, end}

			if task.selection != "" {
				i := strings.Index(task.doc, task.selection)
				req.Selection = Span{i, i + len(task.selection)}
			} else {
				req.Cursor = strings.Index(task.doc, task.cursorAfter) + len(task.cursorAfter)
			}

			start := time.Now()

			a, err := box.Send(t.Context(), req, nil)

			t.Logf("%s · %s, %s (first text %s): %q", box.Profile().Name, box.Model(),
				time.Since(start).Round(time.Millisecond), a.Result.FirstText.Round(time.Millisecond), a.Result.Text)

			if err != nil {
				t.Fatalf("reply: %v", err)
			}

			if !slices.Contains(task.scopes, a.Reply.Scope) {
				t.Errorf("scope <%s>, want one of %v", a.Reply.Scope.Tag(), task.scopes)
			}

			if !a.HasEdit {
				if a.Reply.Body == "" {
					t.Error("empty answer")
				}

				return
			}

			c := Check(a.Prompt, a.Edit, a.Reply.Scope, nil, true)
			result := a.Prompt.Apply(c.Edit)

			t.Logf("result (formatted %v):\n%s", c.Formatted, result)

			if c.ParseError != "" {
				t.Errorf("result does not parse: %s", c.ParseError)
			}

			for _, w := range task.want {
				if !strings.Contains(result, w) {
					t.Errorf("result lacks %q", w)
				}
			}

			if strings.Contains(result, "```") || strings.Contains(result, "⟦") {
				t.Error("a fence or a marker reached the query")
			}
		})
	}
}
