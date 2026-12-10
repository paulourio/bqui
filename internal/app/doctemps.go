package app

import (
	"strconv"
	"strings"
	"sync"

	"github.com/paulourio/bqlang/lsp"

	"github.com/paulourio/bqui/internal/temptables"
)

// ResultTitle is the Temp Tables row of the query's result.
const ResultTitle = "<Result>"

// TempRef is a Temp Tables row: a temp table (Name) or the query's
// result (Name ""), with where the editor goes when it is clicked.
type TempRef struct {
	Name      string
	Statement int // 0-based: the first statement that creates it
	// Line and Column are the 1-based editor position of that CREATE
	// (of the last statement, for the result).
	Line, Column int
}

// Result reports the row of the query's result.
func (r TempRef) Result() bool { return r.Name == "" }

// DocTemps is what the Temp Tables group lists for the open document.
type DocTemps struct {
	// Tables are the temp tables in the order they are first created; a
	// name created by several statements is one entry. Names are
	// case-sensitive, as BigQuery's are: Stage and stage are two tables.
	Tables []DocTemp
	// Result is set when the last statement is a query (SELECT, or a
	// pipe query without a sink): the run's result.
	Result *TempRef
	// Unparsed counts statements that may create temp tables but do not
	// parse (or are over sqlorder.MaxSQLBytes): theirs are not listed.
	Unparsed int
}

// DocTemp is one temp table the open document creates.
type DocTemp struct {
	TempRef
	Statements []int // 0-based, ascending
}

// TempFinder lists the temp tables of a document's statements. It parses
// only DDL and script statements that mention TEMP, and remembers the
// answers for the statements of the last call, so an edit reparses only
// the statements it changed. Safe for concurrent use.
type TempFinder struct {
	mu   sync.Mutex
	memo map[string]tempMemo // statement text → answer, last call's only
}

type tempMemo struct {
	creates []temptables.Create
	failed  bool
}

// Temps finds the temp tables of stmts (bqpls/statements). It parses:
// call it off the main thread.
func (f *TempFinder) Temps(stmts []lsp.StatementInfo) DocTemps {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out DocTemps

	memo := make(map[string]tempMemo)
	index := map[string]int{}

	for i, st := range stmts {
		if !mayCreateTemp(st) {
			continue
		}

		m, ok := f.memo[st.Text]
		if !ok {
			creates, err := temptables.Find(st.Text)
			m = tempMemo{creates: creates, failed: err != nil}
		}

		memo[st.Text] = m

		if m.failed {
			out.Unparsed++

			continue
		}

		for _, c := range m.creates {
			if j, ok := index[c.Name]; ok {
				if t := &out.Tables[j]; t.Statements[len(t.Statements)-1] != i {
					t.Statements = append(t.Statements, i)
				}

				continue
			}

			line, col := positionIn(st, c.Offset)
			index[c.Name] = len(out.Tables)
			out.Tables = append(out.Tables, DocTemp{Name: c.Name, Statement: i, Line: line, Column: col, Statements: []int{i}})
		}
	}

	f.memo = memo

	if n := len(stmts); n > 0 {
		if last := stmts[n-1]; last.Kind == lsp.StatementKindQuery { //nolint:gosec // G602 false positive: n > 0 above
			line, col := positionIn(last, 0)
			out.Result = &TempRef{Statement: n - 1, Line: line, Column: col}
		}
	}

	return out
}

// mayCreateTemp reports a statement worth parsing: DDL or a script block
// that mentions TEMP (TEMP or TEMPORARY).
func mayCreateTemp(st lsp.StatementInfo) bool {
	if st.Kind != lsp.StatementKindDDL && st.Kind != lsp.StatementKindScript {
		return false
	}

	return strings.Contains(strings.ToUpper(st.Text), "TEMP")
}

// positionIn turns a byte offset in a statement's text into the 1-based
// editor line and column (UTF-16 units, as LSP and Monaco count).
func positionIn(st lsp.StatementInfo, offset int) (line, col int) {
	line, col = ByteDocPos(st.Text, RunOrigin{Line: st.Range.Start.Line, Character: st.Range.Start.Character}, offset)

	return line + 1, col + 1
}

// TempTableGroup builds the Temp Tables group: the temp tables in source
// order, then <Result>. filter works as in DocTableGroups.
func TempTableGroup(v DocTablesView, filter string) TableTreeNode {
	g := TableTreeNode{
		Key: roleKeys[RoleTemp], Kind: KindSection, Title: "Temp Tables",
		Detail: "Temp tables the open query creates, and its result",
	}

	note := func(id, text, tip string) TableTreeNode {
		return TableTreeNode{
			Key: TableKey(RoleTemp, "#"+id), Kind: KindPlaceholder, Title: text, Detail: tip, Secondary: true,
			Object: ObjectInfo{Kind: KindPlaceholder},
		}
	}

	var rows []TableTreeNode

	if v.Status == DocTablesReady {
		for _, t := range v.Temps.Tables {
			rows = append(rows, tempRow(t.TempRef, t.Name, t.Name+"\n"+tempDetail(t.Statements)))
		}

		if r := v.Temps.Result; r != nil {
			rows = append(rows, tempRow(*r, ResultTitle,
				"The result of statement "+strconv.Itoa(r.Statement+1)+"\nPreview reads it from the last run"))
		}
	}

	g.Children = filterTableTree(rows, filter)

	if len(g.Children) == 0 {
		var text string

		switch {
		case v.Status == DocTablesNone:
			text = "No query open"
		case v.Status == DocTablesWaiting:
			text = "Analyzing…"
		case v.Status == DocTablesFailed:
			text = "✕ Could not list the tables"
			if v.Err != nil {
				text = "✕ " + v.Err.Error()
			}
		case len(rows) > 0:
			text = "No matches"
		case v.Temps.Unparsed > 0:
			text = "No temp tables found"
		default:
			text = "This query creates no temp tables"
		}

		g.Children = append(g.Children, note("state", text, text))
	}

	if v.Status == DocTablesReady && v.Temps.Unparsed > 0 {
		text := strconv.Itoa(v.Temps.Unparsed) + " statements that mention TEMP do not parse"
		if v.Temps.Unparsed == 1 {
			text = "1 statement that mentions TEMP does not parse"
		}

		g.Children = append(g.Children, note("unparsed", text,
			"The temp tables of a statement with a syntax error, a template or over 1 MiB are not listed."))
	}

	return g
}

func tempRow(r TempRef, title, detail string) TableTreeNode {
	key := TableKey(RoleTemp, r.Name)
	if r.Result() {
		key = TableKey(RoleTemp, ResultTitle)
	}

	return TableTreeNode{
		Key: key, Kind: KindTable, Title: title, Detail: detail + "\nClick to go to the statement",
		Object: ObjectInfo{Kind: KindPlaceholder}, Temp: &r,
	}
}

// tempDetail says which statements create a temp table.
func tempDetail(sts []int) string {
	return "Temp table, created by " + statementList(sts) + "\nPreview reads it from the last run"
}
