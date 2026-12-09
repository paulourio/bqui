package compose

import (
	_ "embed"
	"strings"
)

// The brief is bqui's instructions to the agent, edited in this
// repository; builds never fetch it. guide is the GoogleSQL practice,
// curated by hand from the core rules of the bigquery-googlesql skill, and
// composeContract is Compose's role and reply contract.
var (
	//go:embed brief/guide.md
	guide string
	//go:embed brief/compose.md
	composeContract string

	// brief is Compose's brief without the user's rules.
	brief = composeContract + guide
)

// MaxBriefBytes bounds the embedded brief: 4,000 tokens at a conservative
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

func withRules(base, rules string) string {
	rules = strings.TrimSpace(rules)
	if rules == "" {
		return base
	}

	return base + "\n# The user's own rules\n\nThese come from the user and take precedence over the practice above " +
		"where they differ. The reply rules still apply.\n\n" + rules + "\n"
}
