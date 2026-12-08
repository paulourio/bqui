package compose

import (
	"context"
	"strings"
	"time"
)

// MaxDryRunErrorRunes bounds the BigQuery dry-run rejection message shown in
// the review and sent in the Fix follow-up turn.
const MaxDryRunErrorRunes = 1000

// dryRunTimeout bounds one BigQuery dry-run RPC during review validation.
const dryRunTimeout = 15 * time.Second

// StatementPair holds a statement's SQL text before and after a Compose edit,
// collected by Check for the optional BigQuery dry-run check.
type StatementPair struct {
	Before string
	After  string
}

// hasTemplateTag reports whether sql contains a Jinja2/dbt template delimiter
// ({{, {% or {#). Statements with template tags are skipped by dry-run checks.
func hasTemplateTag(sql string) bool {
	return strings.Contains(sql, "{{") || strings.Contains(sql, "{%") || strings.Contains(sql, "{#")
}

// CheckablePairs returns the edited statement pairs eligible for a BigQuery
// dry-run check: non-empty edited statements without Jinja2/dbt template tags.
func CheckablePairs(pairs []StatementPair) []StatementPair {
	var out []StatementPair

	for _, pr := range pairs {
		if strings.TrimSpace(pr.After) == "" || hasTemplateTag(pr.After) || hasTemplateTag(pr.Before) {
			continue
		}

		out = append(out, pr)
	}

	return out
}

// CheckDryRun validates edited statement pairs against BigQuery. A rejection
// counts only when After fails with a BigQuery error and Before did not fail
// (or Before was empty, as for a new query). When bqpls already holds a recent
// successful dry-run estimate for Before, the before dry-run is skipped.
// Transport errors and cancellations return "" so transient failures never
// show spurious SQL rejections.
func CheckDryRun(ctx context.Context, host Host, uri string, pairs []StatementPair) string {
	for _, pr := range CheckablePairs(pairs) {
		if ctx.Err() != nil {
			return ""
		}

		afterCtx, afterCancel := context.WithTimeout(ctx, dryRunTimeout)
		rej, err := host.DryRun(afterCtx, uri, pr.After)
		afterCancel()

		if ctx.Err() != nil || err != nil || rej == "" {
			continue
		}

		if strings.TrimSpace(pr.Before) == "" || host.HasDryRunOK(uri, pr.Before) {
			return cutRunes(oneLine(rej), MaxDryRunErrorRunes)
		}

		beforeCtx, beforeCancel := context.WithTimeout(ctx, dryRunTimeout)
		beforeRej, beforeErr := host.DryRun(beforeCtx, uri, pr.Before)
		beforeCancel()

		if ctx.Err() != nil {
			return ""
		}

		if beforeErr == nil && beforeRej == "" {
			return cutRunes(oneLine(rej), MaxDryRunErrorRunes)
		}
	}

	return ""
}
