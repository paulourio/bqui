package compose

import (
	_ "embed"
	"strings"
)

// brief is bqui's instructions to the agent, curated by hand from the core
// rules of the bigquery-googlesql skill plus the reply contract. It is
// edited in this repository; builds never fetch it.
//
//go:embed brief/brief.md
var brief string

// MaxBriefBytes bounds the embedded brief: 4,000 tokens at a conservative
// three bytes per token. A unit test fails past it.
const MaxBriefBytes = 4000 * 3

// MaxRulesBytes bounds the user's rules file (the rules setting).
const MaxRulesBytes = 64 << 10

// Brief returns the instructions sent once per session: the embedded brief
// and, when set, the user's own rules after it.
func Brief(rules string) string {
	rules = strings.TrimSpace(rules)
	if rules == "" {
		return brief
	}

	return brief + "\n# The user's own rules\n\nThese come from the user and take precedence over the practice above " +
		"where they differ. The reply rules still apply.\n\n" + rules + "\n"
}
