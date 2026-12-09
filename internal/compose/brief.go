package compose

import (
	_ "embed"
	"strings"
)

// The briefs are bqui's instructions to the agent, edited in this
// repository; builds never fetch them. guide is the GoogleSQL practice
// both briefs share, curated by hand from the core rules of the
// bigquery-googlesql skill. composeContract is Compose's role and reply
// contract, completeContract ghost text's.
var (
	//go:embed brief/guide.md
	guide string
	//go:embed brief/compose.md
	composeContract string
	//go:embed brief/complete.md
	completeContract string

	// brief is Compose's brief without the user's rules.
	brief = composeContract + guide
	// completeBrief is ghost text's brief without the user's rules.
	completeBrief = completeContract + "\n" + guide
)

// MaxBriefBytes bounds each embedded brief: 4,000 tokens at a conservative
// three bytes per token. A unit test fails past it.
const MaxBriefBytes = 4000 * 3

// MaxRulesBytes bounds the user's rules file (the rules setting).
const MaxRulesBytes = 64 << 10

const (
	briefNoToolsLine = "You have no tools: do not read files, run commands or search. Answer from this conversation alone, in one reply."
	briefToolsLine   = "You have two read-only BigQuery catalog tools from bqui: `describe_table` (look up a table's schema when `<tables>` lacks it or marks it \"schema not loaded\") and `search_tables` (search cached table paths and columns by keywords). Use them only when needed; do not read files, run commands, or call any other tool."
)

// Brief returns the instructions sent once per session: the embedded brief
// and, when set, the user's own rules after it.
func Brief(rules string) string {
	return BriefWithTools(rules, false)
}

// BriefWithTools returns the session instructions, adjusting the tool guidance
// to match whether bqui's read-only catalog tools are enabled for the session.
func BriefWithTools(rules string, tools bool) string {
	base := brief
	if tools {
		base = strings.Replace(base, briefNoToolsLine, briefToolsLine, 1)
	}

	return withRules(base, rules)
}

// CompleteBrief returns the instructions of a ghost-text session: the
// shared GoogleSQL guide under the completion contract, and the user's
// own rules after it.
func CompleteBrief(rules string) string {
	return withRules(completeBrief, rules)
}

func withRules(base, rules string) string {
	rules = strings.TrimSpace(rules)
	if rules == "" {
		return base
	}

	return base + "\n# The user's own rules\n\nThese come from the user and take precedence over the practice above " +
		"where they differ. The reply rules still apply.\n\n" + rules + "\n"
}
