//go:build live

package compose

import (
	"cmp"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
		Ref: "proj.analytics.events", Role: "read", Statement: 0, Meta: liveEventsMeta(),
	}}}, 0, nil)
}

// liveNamedTables is the block for a statement that does not parse: bqpls
// lists none of its tables, and the table comes back as an extra ref
// found in the query text.
func liveNamedTables() string {
	return RenderTables(lsp.DocumentTablesResult{Extra: []lsp.ExtraTableEntry{{
		Ref: "proj.analytics.events", Meta: liveEventsMeta(),
	}}}, 0, nil)
}

func liveEventsMeta() *lsp.TableMetaInfo {
	return &lsp.TableMetaInfo{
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
	}
}

type liveTask struct {
	name, doc, instruction string
	cursorAfter            string // the cursor goes after this text
	selection              string // or this text is selected
	scopes                 []Scope
	want                   []string // the result must contain these
	noTables               bool     // send no table block, as when schemas are not loaded
	named                  bool     // the table comes as a "named" extra, as for an unparsed statement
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
	{
		name: "empty query", doc: "", instruction: "count rows by event name",
		scopes: []Scope{ScopeInsert, ScopeDocument}, want: []string{"COUNT", "event_nm"},
	},
	{
		name: "new query below",
		doc: "SELECT user_id, COUNT(*) AS event_qty\n  FROM `proj.analytics.events`\n WHERE event_ts >= '2026-01-01'\n" +
			" GROUP BY user_id;\n",
		cursorAfter: " GROUP BY user_id;\n", instruction: "make a new query counting rows by event name",
		scopes: []Scope{ScopeInsert, ScopeDocument}, want: []string{"GROUP BY user_id;", "event_nm"},
	},
	{
		name: "complete CASE WHEN",
		doc: "SELECT user_id,\n       CASE WHEN revenue_amt > 100 THEN 'high'\n  FROM `proj.analytics.events`\n" +
			" WHERE event_ts >= '2026-01-01';\n",
		cursorAfter: "THEN 'high'", instruction: "complete the case",
		scopes: []Scope{ScopeInsert, ScopeStatement}, want: []string{"END"},
	},
	{
		name: "no tables: empty query", doc: "", instruction: "count rows by country",
		scopes: []Scope{ScopeInsert, ScopeDocument}, want: []string{"COUNT", "GROUP BY"}, noTables: true,
	},
	{
		name:        "no tables: new query below",
		doc:         "SELECT order_id, status\n  FROM `shop.sales.orders`\n WHERE order_dt = '2026-11-30';\n",
		cursorAfter: "'2026-11-30';\n", instruction: "make a new query counting rows by status",
		scopes: []Scope{ScopeInsert, ScopeDocument}, want: []string{"order_dt = '2026-11-30';", "status"}, noTables: true,
	},
	{
		name:        "no tables: complete CASE WHEN",
		doc:         "SELECT order_id,\n       CASE WHEN status = 'shipped'\n  FROM `shop.sales.orders`\n WHERE order_dt = '2026-11-30';\n",
		cursorAfter: "'shipped'", instruction: "complete this case when",
		scopes: []Scope{ScopeInsert, ScopeStatement}, want: []string{"THEN", "END"}, noTables: true,
	},
	{
		name:        "named table: complete CASE WHEN",
		doc:         "SELECT user_id,\n       CASE WHEN \n  FROM `proj.analytics.events`\n WHERE event_ts >= '2026-01-01';\n",
		cursorAfter: "CASE WHEN ", instruction: "complete the case to flag purchases",
		scopes: []Scope{ScopeInsert, ScopeStatement}, want: []string{"event_nm", "END"}, named: true,
	},
}

func TestLiveCompose(t *testing.T) {
	key := os.Getenv("BQUI_LIVE_AGENT")
	if key == "" {
		key = "agy"
	}

	set := DefaultSettings()
	set.Agent = key

	if m := os.Getenv("BQUI_LIVE_MODEL"); m != "" {
		set.Agents = map[string]AgentSettings{key: {Model: m}}
	}

	repeat := 1
	if n, err := strconv.Atoi(os.Getenv("BQUI_LIVE_REPEAT")); err == nil && n > 0 {
		repeat = n
	}

	only := os.Getenv("BQUI_LIVE_TASK")

	svc := NewService(ServiceOptions{Dir: filepath.Join(t.TempDir(), "compose"), Logger: slog.New(slog.DiscardHandler)})
	svc.Configure(set, "")
	t.Cleanup(svc.Stop)

	for _, task := range liveTasks {
		if only != "" && !strings.Contains(task.name, only) {
			continue
		}

		for range repeat {
			runLiveTask(t, svc, task)
		}
	}
}

func runLiveTask(t *testing.T, svc *Service, task liveTask) {
	t.Helper()
	t.Run(task.name, func(t *testing.T) {
		box, err := svc.Open(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		defer box.Close()

		req := Request{Doc: task.doc, Instruction: task.instruction}

		switch {
		case task.named:
			req.Tables = liveNamedTables()
		case !task.noTables:
			req.Tables = liveTables()
		}

		if end := strings.IndexByte(task.doc, ';'); end >= 0 {
			req.Statement = Span{0, end}
		}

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

// TestLiveModels logs the models the agent offers.
func TestLiveModels(t *testing.T) {
	key := os.Getenv("BQUI_LIVE_AGENT")
	if key == "" {
		key = "agy"
	}

	set := DefaultSettings()
	set.Agent = key

	svc := NewService(ServiceOptions{Dir: filepath.Join(t.TempDir(), "compose"), Logger: slog.New(slog.DiscardHandler)})
	svc.Configure(set, "")
	t.Cleanup(svc.Stop)

	box, err := svc.Open(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()

	for _, m := range box.sess.Models() {
		t.Logf("%s\t%s", m.ID, m.Name)
	}

	t.Logf("selected %q, warning %q", box.ModelID(), box.Warning)
}

// TestLiveProbe sends loosely specified requests, the kind users type, and
// logs each raw reply with its parse result. It fails on no outcome; read
// the log.
func TestLiveProbe(t *testing.T) {
	set := DefaultSettings()
	set.Agent = cmp.Or(os.Getenv("BQUI_LIVE_AGENT"), "agy")

	if m := os.Getenv("BQUI_LIVE_MODEL"); m != "" {
		set.Agents = map[string]AgentSettings{set.Agent: {Model: m}}
	}

	svc := NewService(ServiceOptions{Dir: filepath.Join(t.TempDir(), "compose"), Logger: slog.New(slog.DiscardHandler)})
	svc.Configure(set, "")
	t.Cleanup(svc.Stop)

	broken := "SELECT order_id,\n       CASE WHEN status = 'shipped'\n  FROM `shop.sales.orders`\n WHERE order_dt = '2026-11-30'"
	plain := "SELECT order_id, status\n  FROM `shop.sales.orders`\n WHERE order_dt = '2026-11-30';\n"
	probes := []struct{ doc, at, instr string }{
		{"SELECT\n  CASE WHEN amount > 100", "> 100", "complete"},
		{"SELECT\n  CASE WHEN amount > 100", "> 100", "complete the case when"},
		{broken, "'shipped'", "finish the case"},
		{broken, "'shipped'", "what is wrong here? fix it"},
		{plain, "status", "why is this slow? make it faster"},
		{plain, "", "explain this query and add a count by status"},
		{"", "", "new query counting rows by day from `shop.sales.orders`"},
		{"", "", "make a new query counting rows by something"},
		{plain, "';\n", "make a new query counting rows by something"},
		{plain, "status", "add a comment saying what each tag does: insert or replace"},
	}

	for range cmp.Or(atoiEnv("BQUI_LIVE_REPEAT"), 1) {
		for _, pr := range probes {
			box, err := svc.Open(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}

			req := Request{Doc: pr.doc, Instruction: pr.instr}
			if end := strings.IndexByte(pr.doc, ';'); end >= 0 {
				req.Statement = Span{0, end}
			} else if pr.doc != "" {
				req.Statement = Span{0, len(pr.doc)}
			}

			if i := strings.Index(pr.doc, pr.at); pr.at != "" && i >= 0 {
				req.Cursor = i + len(pr.at)
			}

			a, err := box.Send(t.Context(), req, nil)
			t.Logf("PROBE %q · err=%v\n%s\n", pr.instr, err, a.Result.Text)
			box.Close()
		}
	}
}

func atoiEnv(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))

	return n
}
